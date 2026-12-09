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

func (c *TranslateToDBCommand) processOLAPModule(ctx context.Context, moduleName string, destDialect persistence.Dialect, useDelta bool, prevSnap, currSnap *persistence.PhysicalSnapshot) (*persistence.GenerateOLAPDDLResult, []string, core.Err) {
	if !persistence.IsOLAPCandidateSchema(moduleName) {
		return nil, nil, nil
	}
	logger.Info(MODULE_NAME, "genddl.processing.module", ctx, moduleName)
	modelName, _ := dmodelcore.GetModelAndSchemaNames(moduleName)
	r, found, err := dmodelcore.GetDataModel(modelName)
	if !found {
		logger.Warning(MODULE_NAME, "genddl.module.nomodel", ctx, moduleName, modelName)
		fmt.Printf("⚠️  Warning: OLAP module [%s] does not have any physical model (%s) to generate DDL for; skipping.\n", moduleName, modelName)
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	engine := persistence.NewRepositoryEngine(c.dialect)
	if currSnap != nil {
		if olapSnap, serr := engine.BuildOLAPSchemaSnapshot(ctx, r, destDialect); serr == nil && len(olapSnap) > 0 {
			sSnap := currSnap.Schemas[r.Name]
			if sSnap.ModelName == "" {
				sSnap.ModelName = r.ModelName
			}
			if sSnap.Tables == nil {
				sSnap.Tables = make(map[string]persistence.TableSnapshot)
			}
			sSnap.OLAP = olapSnap
			currSnap.Schemas[r.Name] = sSnap
		}
	}
	if useDelta {
		return engine.GenerateOLAPDeltaDDLForTarget(ctx, r, destDialect, prevSnap)
	}
	res, cerr := engine.GenerateOLAPDDLForTarget(ctx, r, destDialect, c.drop)
	return res, nil, cerr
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

func (c *TranslateToDBCommand) runOLAP(ctx core.SystemContext, config core.TenantConfig, outBase string, moduleNames []string, suffix string, useDelta bool, prevSnap, currSnap *persistence.PhysicalSnapshot) (int, core.Err) {
	oltpDBCS := config.GetOLTPConnectString()
	olapDBCS := config.GetOLAPConnectString()
	isSeparate := config.HasSeparateOLAPDatabase()

	olapDialectName, cerr := core.InferDialectFromDBCS(olapDBCS)
	if cerr != nil {
		return 0, cerr
	}
	olapDialect, dErr := persistence.NewDialectForName(olapDialectName)
	if dErr != nil {
		return 0, dErr
	}
	if currSnap != nil {
		currSnap.OLAPDialect = strings.ToLower(olapDialectName)
	}

	prefix := ""
	if useDelta {
		prefix = "delta_"
	}

	srcFiles := make([]string, 0, len(moduleNames))
	dstFiles := make([]string, 0, len(moduleNames))
	seenSchemas := make(map[string]bool)

	for _, moduleName := range moduleNames {
		if !persistence.IsOLAPCandidateSchema(moduleName) {
			continue
		}
		result, warnings, cerr := c.processOLAPModule(ctx, moduleName, olapDialect, useDelta, prevSnap, currSnap)
		for _, w := range warnings {
			fmt.Printf("⚠️  %s\n", w)
		}
		if cerr != nil {
			return 0, cerr
		}
		if result == nil || seenSchemas[result.OLAPSchemaName] {
			continue
		}
		seenSchemas[result.OLAPSchemaName] = true

		if !isSeparate {
			if len(result.DropStatements) == 0 && len(result.CreateStatements) == 0 {
				continue
			}
			payload := c.formatOLAPScript(c.dialect.Name(), moduleName, "Unified (Spool, Triggers & _o_)", result.DropStatements, result.CreateStatements)
			fName := fmt.Sprintf("%solap_%s_%s.sql", prefix, moduleName, c.database)
			ddlFile, cerr := c.writeOLAPFile(outBase, suffix, fName, payload)
			if cerr != nil {
				return 0, cerr
			}
			fmt.Printf("✅ OLAP Unified (Spool, Triggers & %s) DDL created for [%s] -> %s\n", result.OLAPSchemaName, moduleName, ddlFile)
			srcFiles = append(srcFiles, ddlFile)
			continue
		}

		if len(result.SourceDropStatements) > 0 || len(result.SourceCreateStatements) > 0 {
			srcPayload := c.formatOLAPScript(c.dialect.Name(), moduleName, "OLTP Spool (olap.*) & E+T Triggers", result.SourceDropStatements, result.SourceCreateStatements)
			srcName := fmt.Sprintf("%soltp_spool_%s_%s.sql", prefix, moduleName, c.database)
			srcFile, cerr := c.writeOLAPFile(outBase, suffix, srcName, srcPayload)
			if cerr != nil {
				return 0, cerr
			}
			fmt.Printf("✅ OLTP Spool & E+T Triggers DDL created for [%s] -> %s\n", moduleName, srcFile)
			srcFiles = append(srcFiles, srcFile)
		}

		if len(result.DestDropStatements) > 0 || len(result.DestCreateStatements) > 0 {
			dstPayload := c.formatOLAPScript(olapDialect.Name(), moduleName, "OLAP Target (<schema>_o_)", result.DestDropStatements, result.DestCreateStatements)
			dstName := fmt.Sprintf("%solap_%s_%s.sql", prefix, moduleName, olapDialectName)
			dstFile, cerr := c.writeOLAPFile(outBase, suffix, dstName, dstPayload)
			if cerr != nil {
				return 0, cerr
			}
			fmt.Printf("✅ OLAP Target (%s) DDL created for [%s] -> %s\n", result.OLAPSchemaName, moduleName, dstFile)
			dstFiles = append(dstFiles, dstFile)
		}
	}

	totalEmitted := len(srcFiles) + len(dstFiles)
	if !c.execute {
		return totalEmitted, nil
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
			return totalEmitted, cerr
		}
		for i, f := range srcFiles {
			_, cerr = c.executeDDL(oltpCtx.DB, f)
			if isSeparate {
				fmt.Printf("Spool/Trigger DDL File #%02d [OLTP:%s] %s executed. error? %v\n", i+1, c.database, f, cerr)
			} else {
				fmt.Printf("OLAP Unified DDL File #%02d [SHARED:%s] %s executed. error? %v\n", i+1, c.database, f, cerr)
			}
			if cerr != nil {
				return totalEmitted, cerr
			}
		}
	}

	if isSeparate && len(dstFiles) > 0 {
		maskedOLAP := core.MaskDBSpec(olapDBCS)
		fmt.Printf("🗄️  [3] Executing OLAP Target (<schema>_o_) DDLs on OLAP DB [%s] (%s)\n", olapDialectName, maskedOLAP)
		logger.Info(MODULE_NAME, "message.kv", ctx, "executing_olap_target_ddl", fmt.Sprintf("%s | %s", olapDialectName, maskedOLAP))

		olapCtx, cerr := persistence.CreateOLAPDatabaseContext()
		if cerr != nil {
			return totalEmitted, cerr
		}
		for i, f := range dstFiles {
			_, cerr = c.executeDDL(olapCtx.DB, f)
			fmt.Printf("OLAP Target DDL File #%02d [OLAP:%s] %s executed. error? %v\n", i+1, olapDialectName, f, cerr)
			if cerr != nil {
				return totalEmitted, cerr
			}
		}
	}

	return totalEmitted, nil
}
