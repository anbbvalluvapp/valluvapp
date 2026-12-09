package runner

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/logging"
	"valluvapp/persistence"
)

func (c *TranslateToDBCommand) processModule(ctx context.Context, moduleName string, useDelta bool, prevSnap *persistence.PhysicalSnapshot, currSnap *persistence.PhysicalSnapshot) (*persistence.GenerateDDLResult, []string, core.Err) {
	logger.Info(MODULE_NAME, "genddl.processing.module", ctx, moduleName)
	modelName, _ := dmodelcore.GetModelAndSchemaNames(moduleName)
	r, found, err := dmodelcore.GetDataModel(modelName)
	if !found {
		logger.Warning(MODULE_NAME, "genddl.module.nomodel", ctx, moduleName, modelName)
		fmt.Printf("⚠️  Warning: module [%s] does not have any physical model (%s) to generate DDL for; skipping.\n", moduleName, modelName)
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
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
	if currSnap != nil {
		recordCurrentSchemaSnapshots(c.dialect, r, currSnap)
	}
	engine := persistence.NewRepositoryEngine(c.dialect)
	if useDelta {
		return engine.GenerateDeltaDDL(ctx, r, prevSnap)
	}
	res, cerr := engine.GenerateDDL(ctx, r, c.drop)
	return res, nil, cerr
}

func recordCurrentSchemaSnapshots(d persistence.Dialect, rootSchema *dmodelcore.Schema, currSnap *persistence.PhysicalSnapshot) {
	if rootSchema == nil || currSnap == nil {
		return
	}
	seen := make(map[string]bool)
	for _, t := range rootSchema.GetTables() {
		if t == nil || t.SchemaName == "" || seen[t.SchemaName] {
			continue
		}
		seen[t.SchemaName] = true
		if _, already := currSnap.Schemas[t.SchemaName]; already {
			continue
		}
		mName, _ := dmodelcore.GetModelAndSchemaNames(t.SchemaName)
		if s, ok, err := dmodelcore.GetDataModel(mName); ok && err == nil && s != nil {
			currSnap.Schemas[t.SchemaName] = persistence.BuildSchemaSnapshot(d, s)
		}
	}
}

func (c *TranslateToDBCommand) writeCreateDDL(outBase, schema, moduleName, schemaCreate string, result persistence.GenerateDDLResult, suffix string, isDelta bool) (string, core.Err) {
	var builder strings.Builder
	kindLabel := "DDL"
	fileModule := moduleName
	if isDelta {
		kindLabel = "Delta DDL"
		fileModule = "delta-" + moduleName
	}
	builder.WriteString(fmt.Sprintf("-- Auto-generated %s for database [%s] for module: [%s]\n", kindLabel, c.dialect.Name(), moduleName))
	builder.WriteString(fmt.Sprintf("-- at [%s]; command [%s]\n--\n", time.Now().Format(time.RFC3339), strings.Join(os.Args, " ")))
	if strings.TrimSpace(schemaCreate) != "" {
		builder.WriteString(fmt.Sprintf("\n--\n%s\n--\n", strings.TrimSpace(schemaCreate)))
	}
	for _, statement := range result.TableStatements[schema] {
		builder.WriteString(statement)
		builder.WriteString("\n\n")
	}
	outfile, err := c.writeToFile(outBase, suffix, fileModule, schema, []byte(builder.String()))
	if err != nil {
		return outfile, core.AsErr(core.ErrSystem, err)
	}

	fmt.Printf("✅ %s successfully created for domain [%s.%s] -> %s\n", kindLabel, moduleName, schema, outfile)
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
