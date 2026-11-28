package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/persistence"
)

func (c *TranslateToDBCommand) processOLAPModule(ctx context.Context, moduleName string, destDialect persistence.Dialect) (*persistence.GenerateOLAPDDLResult, core.Err) {
	if !persistence.IsOLAPEligibleSchema(moduleName) {
		return nil, nil
	}
	logger.Info(MODULE_NAME, "genddl.processing.module", ctx, moduleName)
	modelName, _ := dmodelcore.GetModelAndSchemaNames(moduleName)
	r, found, err := dmodelcore.GetDataModel(modelName)
	if !found {
		logger.Warning(MODULE_NAME, "genddl.module.nomodel", ctx, moduleName, modelName)
		fmt.Printf("⚠️  Warning: OLAP module [%s] does not have any physical model (%s) to generate DDL for; skipping.\n", moduleName, modelName)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	engine := persistence.NewRepositoryEngine(c.dialect)
	return engine.GenerateOLAPDDLForTarget(ctx, r, destDialect, c.drop)
}

func (c *TranslateToDBCommand) formatOLAPScript(dialectName, moduleName, targetLabel string, drops, creates []string) []byte {
	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("-- Auto-generated OLAP %s DDL for database [%s] for module: [%s]\n", targetLabel, dialectName, moduleName))
	builder.WriteString(fmt.Sprintf("-- at [%s]; command [%s]\n--\n", time.Now().Format(time.RFC3339), strings.Join(os.Args, " ")))

	if len(drops) > 0 {
		builder.WriteString("\n-- OLAP Drop Statements\n")
		for _, stmt := range drops {
			builder.WriteString(stmt)
			builder.WriteString("\n")
		}
		builder.WriteString("--\n")
	}

	for _, statement := range creates {
		builder.WriteString(statement)
		builder.WriteString("\n\n")
	}
	return []byte(builder.String())
}

func (c *TranslateToDBCommand) writeOLAPFile(outBase, suffix, fileName string, contents []byte) (string, core.Err) {
	outfile := strings.ToLower(fmt.Sprintf("%s/%s/%s", outBase, suffix, fileName))
	if err := os.MkdirAll(filepath.Dir(outfile), 0755); err != nil {
		return outfile, core.AsErr(core.ErrSystem, err)
	}
	if err := os.WriteFile(outfile, contents, 0644); err != nil {
		return outfile, core.AsErr(core.ErrSystem, err)
	}
	return outfile, nil
}

func (c *TranslateToDBCommand) runOLAP(ctx core.SystemContext, config core.TenantConfig, outBase string, moduleNames []string, suffix string) core.Err {
	oltpDBCS := config.GetOLTPConnectString()
	olapDBCS := config.GetOLAPConnectString()
	isSeparate := config.HasSeparateOLAPDatabase()

	olapDialectName, cerr := core.InferDialectFromDBCS(olapDBCS)
	if cerr != nil {
		return cerr
	}
	olapDialect, dErr := persistence.NewDialectForName(olapDialectName)
	if dErr != nil {
		return dErr
	}

	srcFiles := make([]string, 0, len(moduleNames))
	dstFiles := make([]string, 0, len(moduleNames))
	seenSchemas := make(map[string]bool)

	for _, moduleName := range moduleNames {
		if !persistence.IsOLAPEligibleSchema(moduleName) {
			continue
		}
		result, cerr := c.processOLAPModule(ctx, moduleName, olapDialect)
		if cerr != nil {
			return cerr
		}
		if result == nil || seenSchemas[result.OLAPSchemaName] {
			continue
		}
		seenSchemas[result.OLAPSchemaName] = true

		if !isSeparate {
			payload := c.formatOLAPScript(c.dialect.Name(), moduleName, "Unified (Spool, Triggers & _o_)", result.DropStatements, result.CreateStatements)
			fName := fmt.Sprintf("olap_%s_%s.sql", moduleName, c.database)
			ddlFile, cerr := c.writeOLAPFile(outBase, suffix, fName, payload)
			if cerr != nil {
				return cerr
			}
			fmt.Printf("✅ OLAP Unified (Spool, Triggers & %s) DDL created for [%s] -> %s\n", result.OLAPSchemaName, moduleName, ddlFile)
			srcFiles = append(srcFiles, ddlFile)
			continue
		}

		srcPayload := c.formatOLAPScript(c.dialect.Name(), moduleName, "OLTP Spool (olap.*) & E+T Triggers", result.SourceDropStatements, result.SourceCreateStatements)
		srcName := fmt.Sprintf("oltp_spool_%s_%s.sql", moduleName, c.database)
		srcFile, cerr := c.writeOLAPFile(outBase, suffix, srcName, srcPayload)
		if cerr != nil {
			return cerr
		}
		fmt.Printf("✅ OLTP Spool & E+T Triggers DDL created for [%s] -> %s\n", moduleName, srcFile)
		srcFiles = append(srcFiles, srcFile)

		dstPayload := c.formatOLAPScript(olapDialect.Name(), moduleName, "OLAP Target (<schema>_o_)", result.DestDropStatements, result.DestCreateStatements)
		dstName := fmt.Sprintf("olap_%s_%s.sql", moduleName, olapDialectName)
		dstFile, cerr := c.writeOLAPFile(outBase, suffix, dstName, dstPayload)
		if cerr != nil {
			return cerr
		}
		fmt.Printf("✅ OLAP Target (%s) DDL created for [%s] -> %s\n", result.OLAPSchemaName, moduleName, dstFile)
		dstFiles = append(dstFiles, dstFile)
	}

	if !c.execute {
		return nil
	}

	if len(srcFiles) > 0 {
		maskedOLTP := core.MaskDBSpec(oltpDBCS)
		if isSeparate {
			fmt.Printf("🗄️  [2] Executing OLTP Spool & E+T Trigger DDLs on OLTP DB [%s] (%s)\n", c.database, maskedOLTP)
			logger.Info(MODULE_NAME, "message.kv", ctx, "executing_oltp_spool_ddl", fmt.Sprintf("%s | %s", c.database, maskedOLTP))
		} else {
			fmt.Printf("🗄️  [2] Executing OLAP Unified (Spool, Triggers & _o_) DDLs on Shared DB [%s] (%s)\n", c.database, maskedOLTP)
			logger.Info(MODULE_NAME, "message.kv", ctx, "executing_olap_unified_ddl", fmt.Sprintf("%s | %s", c.database, maskedOLTP))
		}

		oltpCtx, cerr := persistence.CreateDatabaseContext()
		if cerr != nil {
			return cerr
		}
		for i, f := range srcFiles {
			_, cerr = c.executeDDL(oltpCtx.DB, f)
			if isSeparate {
				fmt.Printf("Spool/Trigger DDL File #%02d [OLTP:%s] %s executed. error? %v\n", i+1, c.database, f, cerr)
			} else {
				fmt.Printf("OLAP Unified DDL File #%02d [SHARED:%s] %s executed. error? %v\n", i+1, c.database, f, cerr)
			}
			if cerr != nil {
				return cerr
			}
		}
	}

	if isSeparate && len(dstFiles) > 0 {
		maskedOLAP := core.MaskDBSpec(olapDBCS)
		fmt.Printf("🗄️  [3] Executing OLAP Target (<schema>_o_) DDLs on OLAP DB [%s] (%s)\n", olapDialectName, maskedOLAP)
		logger.Info(MODULE_NAME, "message.kv", ctx, "executing_olap_target_ddl", fmt.Sprintf("%s | %s", olapDialectName, maskedOLAP))

		olapCtx, cerr := persistence.CreateOLAPDatabaseContext()
		if cerr != nil {
			return cerr
		}
		for i, f := range dstFiles {
			_, cerr = c.executeDDL(olapCtx.DB, f)
			fmt.Printf("OLAP Target DDL File #%02d [OLAP:%s] %s executed. error? %v\n", i+1, olapDialectName, f, cerr)
			if cerr != nil {
				return cerr
			}
		}
	}

	return nil
}
