package runner

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/logging"
	"valluvapp/persistence"

	_ "github.com/go-sql-driver/mysql" // Registers mysql driver
	_ "github.com/jackc/pgx/v5/stdlib" // Registers pgx driver for database/sql
)

type TranslateToDBCommand struct {
	database      string
	outpath       string
	outsuffix     string
	drop          bool
	olap          bool
	fs            *flag.FlagSet
	requiredFlags []string
	dialect       persistence.Dialect
	execute       bool

	name        string
	description string
	dropsOnce   sync.Once
}

func (c *TranslateToDBCommand) VerifyArgs(ctx core.SystemContext, args []string) core.Err {
	return VerifyArguments(ctx, c, args)
}

func (c *TranslateToDBCommand) GetRequiredFlags() []string {
	return c.requiredFlags
}

func (c *TranslateToDBCommand) InitFlags() *flag.FlagSet {
	c.fs = flag.NewFlagSet(c.Name(), flag.ExitOnError)
	c.fs.StringVar(&c.outpath, "outpath", "./ddls", "Output folder for generated timestamped SQL")
	c.fs.StringVar(&c.outsuffix, "outsuffix", "20060102-150405", "Suffix for the output .sql file.  Should be a valid os appropriate time.Format string")
	c.fs.BoolVar(&c.drop, "drop", false, "Should schema drops be included as part of DDL exeuction?")
	c.fs.BoolVar(&c.olap, "olap", false, "Generate OLAP schema, spool tables, and extraction triggers")
	c.fs.BoolVar(&c.execute, "execute", false, "Execute the DDL")
	c.requiredFlags = []string{} //{"database"}
	c.fs.Usage = createUsageFunc(c.fs)
	return c.fs
}

func (c *TranslateToDBCommand) AreRequiredFlagsPresent() (bool, []string) {
	return anyMissingArguments(c)
}

func (c *TranslateToDBCommand) GetFlags() *flag.FlagSet {
	return c.fs
}

func (c *TranslateToDBCommand) Name() string {
	return c.name
}

func (c *TranslateToDBCommand) Description() string {
	return c.description
}

func (c *TranslateToDBCommand) processModule(ctx context.Context, moduleName string) (*persistence.GenerateDDLResult, core.Err) {
	logger.Info(MODULE_NAME, "genddl.processing.module", ctx, moduleName)
	modelName, _ := dmodelcore.GetModelAndSchemaNames(moduleName)
	r, found, err := dmodelcore.GetDataModel(modelName)
	if !found {
		logger.Warning(MODULE_NAME, "genddl.module.nomodel", ctx, moduleName, modelName)
		fmt.Printf("⚠️  Warning: module [%s] does not have any physical model (%s) to generate DDL for; skipping.\n", moduleName, modelName)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if logger.IsEnabled(MODULE_NAME, logging.LevelInfo) {
		logger.Info(MODULE_NAME, "genddl.module.tables", ctx, modelName, func() (tables []string) {
			for _, t := range r.GetTables() {
				tables = append(tables, t.FullTableName())
			}
			return
		}())
	}
	if logger.IsEnabled(MODULE_NAME, logging.LevelInfo) {
		logger.Info(MODULE_NAME, "genddl.using.dialect", ctx, modelName, c.dialect)
	}
	engine := persistence.NewRepositoryEngine(c.dialect)
	return engine.GenerateDDL(ctx, r, c.drop)
}

func (c *TranslateToDBCommand) writeCreateDDL(outBase, schema, moduleName, schemaCreate string, result persistence.GenerateDDLResult, suffix string) (string, core.Err) {
	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("-- Auto-generated DDL for database [%s] for module: [%s]\n", c.dialect.Name(), moduleName))
	builder.WriteString(fmt.Sprintf("-- at [%s]; command [%s]\n--\n", time.Now().Format(time.RFC3339), strings.Join(os.Args, " ")))
	if strings.TrimSpace(schemaCreate) != "" {
		builder.WriteString(fmt.Sprintf("\n--\n%s\n--\n", strings.TrimSpace(schemaCreate)))
	}
	for _, statement := range result.TableStatements[schema] {
		builder.WriteString(statement)
		builder.WriteString("\n\n")
	}
	outfile, err := c.writeToFile(outBase, suffix, moduleName, schema, []byte(builder.String()))
	if err != nil {
		return outfile, core.AsErr(core.ErrSystem, err)
	}

	fmt.Printf("✅ DDL successfully created for domain [%s.%s] -> %s\n", moduleName, schema, outfile)
	return outfile, nil
}

func (c *TranslateToDBCommand) writeToFile(outBase string, suffix string, moduleName string, schema string, contents []byte) (string, core.Err) {
	outfile := fmt.Sprintf("%s/%s/%s-%s-%s.sql", outBase, suffix, moduleName, schema, c.database)
	outfile = strings.ToLower(outfile)
	if err := os.MkdirAll(filepath.Dir(outfile), 0755); err != nil {
		return outfile, core.AsErr(core.ErrSystem, err)
	}
	if err := os.WriteFile(outfile, contents, 0644); err != nil {
		return outfile, core.AsErr(core.ErrSystem, err)
	}
	return outfile, nil
}

type Statement struct {
	start    int
	end      int
	sbuilder strings.Builder
}

func (c *TranslateToDBCommand) executeStatement(statement *Statement, db *sql.DB, filePath string) core.Err {
	stmt := strings.TrimSpace(statement.sbuilder.String())
	stmt = strings.TrimSuffix(stmt, persistence.STATEMENT_TERMINATOR)
	stmt = strings.ReplaceAll(stmt, "_sc_", ";") // Restore embedded semicolons in triggers/functions
	stmt = strings.TrimSpace(stmt)

	if stmt != "" {
		if _, err := db.Exec(stmt); err != nil {
			var lineStr string
			if statement.start == statement.end {
				lineStr = fmt.Sprintf("line %d", statement.start)
			} else {
				lineStr = fmt.Sprintf("lines %d-%d", statement.start, statement.end)
			}
			return core.AsErr(ErrExecutionFail, fmt.Sprintf("%s|%s|%s", filePath, lineStr, stmt), err)
		}
	}
	return nil
}

// executeDDL executes a SQL file against MySQL or PostgreSQL using database/sql and returns its status and error.
// Driver imports required: _ "github.com/go-sql-driver/mysql" or _ "github.com/jackc/pgx/v5/stdlib"
func (c *TranslateToDBCommand) executeDDL(db *sql.DB, filePath string) (bool, core.Err) {
	bytes, err := os.ReadFile(filePath)
	if err != nil {
		return false, core.AsErr(ErrReadFileFail, fmt.Sprintf("Read file error: %v", err))
	}

	lines := strings.Split(string(bytes), "\n")
	var currentStmt = Statement{}
	totalLinesCount := len(lines)

	for i := 0; i < totalLinesCount; i++ {
		line := lines[i]
		parts := strings.SplitN(line, "--", 2)
		trimmed := strings.TrimSpace(parts[0])
		if trimmed == "" {
			continue
		}

		if currentStmt.sbuilder.Len() == 0 {
			currentStmt.start = i + 1
		}
		currentStmt.end = i + 1

		currentStmt.sbuilder.WriteString(trimmed)

		// Check if logical statement ends with persistence.STATEMENT_TERMINATOR
		if strings.HasSuffix(trimmed, persistence.STATEMENT_TERMINATOR) {
			if cerr := c.executeStatement(&currentStmt, db, filePath); cerr != nil {
				return false, cerr
			}
			currentStmt = Statement{}
		} else {
			currentStmt.sbuilder.WriteString("\n")
		}
	}

	// Flush trailing statement if EOF is reached without explicit STATEMENT_TERMINATOR
	if currentStmt.sbuilder.Len() > 0 {
		if cerr := c.executeStatement(&currentStmt, db, filePath); cerr != nil {
			return false, cerr
		}
	}

	return true, nil
}

func (c *TranslateToDBCommand) asUniqueDrops(dropStatements []string) []string {
	uniqueDrops := make([]string, 0)
	for i := len(dropStatements) - 1; i >= 0; i-- {
		if !slices.Contains(uniqueDrops, dropStatements[i]) {
			uniqueDrops = slices.Insert(uniqueDrops, 0, dropStatements[i])
		}
	}
	uniqueDrops = slices.Compact(uniqueDrops)
	return uniqueDrops
}

func (c *TranslateToDBCommand) writeDropDDL(outBase string, dropStatements []string, moduleNames []string, suffix string) (string, core.Err) {
	var builder strings.Builder
	uniqueDrops := c.asUniqueDrops(dropStatements)
	var err error
	_, err = builder.WriteString(fmt.Sprintf("-- Auto-generated DDL for database [%s] for module: [%s]\n", c.dialect.Name(), strings.Join(moduleNames, ",")))
	_, err = builder.WriteString(fmt.Sprintf("-- at [%s]; command [%s]\n--\n", time.Now().Format(time.RFC3339), strings.Join(os.Args, " ")))
	_, err = builder.WriteString(fmt.Sprintf("-- Number of drop statement pairs: %02d\n", len(uniqueDrops)))
	for _, stmt := range uniqueDrops {
		_, err = builder.WriteString(stmt)
		_, err = builder.WriteString("\n")
	}
	if err != nil {
		return "", core.AsErr(core.ErrSystem, err)
	}
	return c.writeToFile(outBase, suffix, "drops", "drops", []byte(builder.String()))
}

var translateToDBCommand Command

func init() {
	translateToDBCommand = &TranslateToDBCommand{
		name:        "translatetodb",
		description: "Translate domain models into SQL DDL scripts and optionally execute on OLTP/OLAP databases",
	}
	translateToDBCommand.InitFlags()
	RegisterCommand(translateToDBCommand.Name(), translateToDBCommand)
}

func (c *TranslateToDBCommand) Run(ctx core.SystemContext, config core.TenantConfig, args []string) core.Err {

	schemas := make([]string, 0)
	ddlFiles := make([]string, 0)
	dropStatements := make([]string, 0)
	moduleNames := core.GetDefaultAllowedModules()
	for _, m := range config.Modules {
		if m.Name != "" && !slices.Contains(moduleNames, strings.ToLower(m.Name)) {
			moduleNames = append(moduleNames, m.Name)
		}
	}

	if c.outsuffix == "" {
		return core.AsErr(core.ErrInvalidValue, "outsuffix")
	}
	suffix := time.Now().Format(c.outsuffix)
	oltpDBCS := config.GetOLTPConnectString()
	_, _, dialect, cerr := core.ValidateDBSpec(oltpDBCS)
	if cerr != nil {
		return cerr
	}
	c.database = dialect
	oltpDialect, cerr := persistence.NewDialectForName(c.database)
	if cerr != nil {
		return core.AsErr(ErrUnsupportedDialect, c.database, cerr)
	}
	c.dialect = oltpDialect
	outBase := filepath.Join(c.outpath, config.Mnemonic)
	for _, moduleName := range moduleNames {
		result, cerr := c.processModule(ctx, moduleName)
		if cerr != nil {
			return cerr
		}
		if result == nil {
			continue
		}
		slices.Reverse(result.SchemaDropStatements)
		dropStatements = append(dropStatements, result.SchemaDropStatements...)
		for i, schema := range result.SchemaOrder {
			var ddlFile string
			if slices.Contains(schemas, schema) {
				continue
			}
			schemas = append(schemas, schema)
			ddlFile, cerr = c.writeCreateDDL(outBase, schema, moduleName, result.SchemaCreateStatements[i], *result, suffix)
			if cerr != nil {
				return cerr
			}
			ddlFiles = append(ddlFiles, ddlFile)
		}

	}
	dropFile, cerr := c.writeDropDDL(outBase, dropStatements, moduleNames, suffix)
	if cerr != nil {
		return cerr
	}
	if c.execute {
		maskedOLTP := core.MaskDBSpec(oltpDBCS)
		fmt.Printf("🗄️  [1] Executing OLTP Domain/Audit DDLs on OLTP DB [%s] (%s)\n", c.database, maskedOLTP)
		logger.Info(MODULE_NAME, "message.kv", ctx, "executing_oltp_ddl", fmt.Sprintf("%s | %s", c.database, maskedOLTP))

		dbctx, cerr := persistence.CreateDatabaseContext()
		if cerr != nil {
			return cerr
		}
		defer dbctx.DB.Close()
		fileCount := 0
		if c.drop && dropFile != "" {
			fileCount++
			_, cerr = c.executeDDL(dbctx.DB, dropFile)
			fmt.Printf("DDL File #%02d [OLTP:%s] %s executed. error? %v\n", fileCount, c.database, dropFile, cerr)
			if cerr != nil {
				return cerr
			}
		}
		fileCount++
		for i, f := range ddlFiles {
			_, cerr = c.executeDDL(dbctx.DB, f)
			fmt.Printf("DDL File #%02d [OLTP:%s] %s executed. error? %v\n", i+fileCount, c.database, f, cerr)
			if cerr != nil {
				return cerr
			}
		}
	}
	if c.olap {
		return c.runOLAP(ctx, config, outBase, moduleNames, suffix)
	}

	return nil
}
