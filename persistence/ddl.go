package persistence

import (
	"context"
	"fmt"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/logging"
)

type GenerateDDLResult struct {
	ModelName              string
	SchemaName             string
	SchemaOrder            []string
	SchemaDropStatements   []string
	SchemaCreateStatements []string
	TableStatements        map[string][]string
}

var MANY_TO_MANY_FULLNAME = dmodelcore.FullTableName(
	dmodelcore.ToSnakeCase(coremodel.SCHEMA_NAME),
	dmodelcore.ToSnakeCase(coremodel.MANY_TO_MANY_TYPE.Name()),
)

func (e *RepositoryEngine) buildSchemaDDL(result *GenerateDDLResult, drop bool) {
	for _, s := range result.SchemaOrder {
		auditSchema := s + "_a_"

		if drop {
			result.SchemaDropStatements = append(result.SchemaDropStatements,
				e.dialect.BuildSchemaDrop(s)+
					"\n"+
					e.dialect.BuildSchemaDrop(auditSchema))
		}
		result.SchemaCreateStatements = append(result.SchemaCreateStatements,
			e.dialect.BuildSchemaBootstrap(s)+
				"\n"+
				e.dialect.BuildSchemaBootstrap(auditSchema)+
				"\n")
	}
}

func (e *RepositoryEngine) GenerateDDL(ctx context.Context, schema *dmodelcore.Schema, drop bool) (*GenerateDDLResult, core.Err) {
	if schema == nil {
		return nil, core.AsErr(ErrSchemaNil, "Schema cannot be nil for GenerateDDL")
	}

	tables := schema.GetTables()
	if len(tables) == 0 {
		return nil, core.AsErr(ErrNoSchemaFound, fmt.Sprintf("No tables in Model %q, DefaultSchema %q", schema.ModelName, schema.Name), nil)
	}
	result := &GenerateDDLResult{
		ModelName:              schema.ModelName,
		SchemaName:             schema.Name,
		SchemaOrder:            make([]string, 0),
		SchemaDropStatements:   make([]string, 0),
		SchemaCreateStatements: make([]string, 0),
		TableStatements:        make(map[string][]string, 0),
	}
	result.SchemaOrder = establishSchemaOrder(tables)
	if logger.IsEnabled(common.MODULE_NAME, logging.LevelDetail) {
		logger.Detail(common.MODULE_NAME, "message.1", ctx, "%^%^%^%^", result.SchemaOrder)
	}
	e.buildSchemaDDL(result, drop)
	for _, thisSchemaName := range result.SchemaOrder {
		modelName, _ := dmodelcore.GetModelAndSchemaNames(thisSchemaName)
		thisSchema, found, cerr := dmodelcore.GetDataModel(modelName)
		if !found {
			return result, core.AsErr(core.ErrNotFound, modelName)
		}
		if cerr != nil {
			return result, cerr
		}
		statements, err := e.generateDDLForSchema(ctx, thisSchema)
		if err != nil {
			return result, err
		}
		result.TableStatements[thisSchemaName] = statements
	}
	return result, nil
}
