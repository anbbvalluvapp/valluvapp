package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules/agent"
)

const defaultLocalesDir = "theui/theapp/src/locales"

var i18nAcronyms = map[string]string{
	"id":   "ID",
	"dob":  "DOB",
	"npi":  "NPI",
	"tin":  "TIN",
	"ssn":  "SSN",
	"url":  "URL",
	"api":  "API",
	"sql":  "SQL",
	"utc":  "UTC",
	"olap": "OLAP",
	"oltp": "OLTP",
	"rbac": "RBAC",
	"abac": "ABAC",
	"jwt":  "JWT",
	"oidc": "OIDC",
	"icd":  "ICD",
	"cpt":  "CPT",
	"drg":  "DRG",
	"eob":  "EOB",
	"sr":   "SR",
}

var customerAllowedCoreTables = map[string]bool{
	"Address":            true,
	"Attachment":         true,
	"Category":           true,
	"ReferenceData":      true,
	"ServiceRequest":     true,
	"ServiceRequestNote": true,
	"SubCategory":        true,
}

var customerExcludedFieldNames = map[string]bool{
	"TenantId":      true,
	"CreatedBy":     true,
	"LastUpdatedBy": true,
	"TypeName":      true,
	"TypeVersion":   true,
	"Version":       true,
	"Active":        true,
	"DeactivatedOn": true,
	"PasswordHash":  true,
	"RawResponse":   true,
}

func isCustomerAllowedTable(schemaName, typeName string) bool {
	s := strings.ToLower(strings.TrimSpace(schemaName))
	if s == "agent" || s == "batch" {
		return false
	}
	if s == "core" {
		return customerAllowedCoreTables[strings.TrimSpace(typeName)]
	}
	return true
}

func collectCanonicalGridI18nKeys(extraOLAPDirs []string, customerOnly bool) (map[string]string, error) {
	dmodelcore.EnsureModelSchemasRegistered()
	defaults := make(map[string]string)
	addKey := func(k, leaf string) {
		if k == "" || leaf == "" {
			return
		}
		if customerOnly && customerExcludedFieldNames[leaf] {
			return
		}
		if _, exists := defaults[k]; !exists {
			defaults[k] = HumanizeI18nLeaf(leaf)
		}
	}

	// 1. Common trait and person fields.
	addKey("common.Id", "Id")
	for _, list := range [][]string{
		dmodelcore.GetCreatableFields(),
		dmodelcore.GetUpdatableFields(),
		dmodelcore.GetDeletableFields(),
		dmodelcore.GetEffectiveFields(),
		dmodelcore.GetTenantFields(),
	} {
		for _, f := range list {
			if f != "" && !strings.HasPrefix(f, "_") {
				addKey("common."+f, f)
			}
		}
	}
	var collectStructFields func(t reflect.Type)
	collectStructFields = func(t reflect.Type) {
		if t == nil {
			return
		}
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return
		}
		for i := 0; i < t.NumField(); i++ {
			sf := t.Field(i)
			if !sf.IsExported() {
				continue
			}
			if sf.Anonymous {
				collectStructFields(sf.Type)
				continue
			}
			if !strings.HasPrefix(sf.Name, "_") {
				addKey("common."+sf.Name, sf.Name)
			}
		}
	}
	collectStructFields(reflect.TypeFor[coremodel.Person]())

	// 2. Registered OLTP schemas.
	for _, schema := range dmodelcore.GetSchemas() {
		if schema == nil || strings.TrimSpace(schema.Name) == "" {
			continue
		}
		for _, tbl := range schema.GetTables() {
			if tbl == nil || strings.TrimSpace(tbl.TypeName) == "" {
				continue
			}
			if customerOnly && !isCustomerAllowedTable(schema.Name, tbl.TypeName) {
				continue
			}
			prefix := schema.Name + "." + tbl.TypeName
			addKey(prefix+"._label", tbl.TypeName)
			for _, col := range tbl.Columns {
				if col.FieldName == "" || strings.HasPrefix(col.FieldName, "_") {
					continue
				}
				addKey(prefix+"."+col.FieldName, col.FieldName)
			}
			for _, vf := range tbl.VirtualFields {
				if vf.RelationName != "" && vf.SourceField != "" {
					addKey(prefix+"."+vf.RelationName+"."+vf.SourceField, vf.SourceField)
				}
			}
			for _, sp := range tbl.SearchParams {
				if sp != "" {
					leaf := sp
					if dot := strings.LastIndexByte(sp, '.'); dot >= 0 && dot+1 < len(sp) {
						leaf = sp[dot+1:]
					}
					addKey(prefix+"."+sp, leaf)
				}
			}
		}
	}

	// 3. Embedded & optional custom OLAP catalog cubes & SQL tool output columns (excluded for customer self-care).
	if !customerOnly {
		specs, err := agent.ListEmbeddedOLAPCatalogSpecs()
		if err != nil {
			return nil, err
		}
		for _, dir := range extraOLAPDirs {
			extraSpecs, eerr := agent.ListOLAPCatalogSpecsFromDir(dir)
			if eerr != nil {
				return nil, eerr
			}
			specs = append(specs, extraSpecs...)
		}
		for _, spec := range specs {
			toolName := strings.ToLower(strings.TrimSpace(spec.Name))
			if toolName == "" {
				continue
			}
			if spec.Cube != nil {
				for dimKey, dim := range spec.Cube.Dimensions {
					col := strings.TrimSpace(dim.Label)
					if col == "" {
						col = strings.TrimSpace(dimKey)
					}
					if col != "" {
						addKey("olap."+toolName+"."+col, col)
					}
				}
				for mKey := range spec.Cube.Measures {
					if mKey != "" {
						addKey("olap."+toolName+"."+mKey, mKey)
					}
				}
			}
			if strings.TrimSpace(spec.SQL) != "" {
				for _, alias := range agent.ExtractSQLOutputAliases(spec.SQL) {
					addKey("olap."+toolName+"."+alias, alias)
				}
			}
			for _, sqlText := range spec.SQLByDialect {
				for _, alias := range agent.ExtractSQLOutputAliases(sqlText) {
					addKey("olap."+toolName+"."+alias, alias)
				}
			}
		}
	}

	return defaults, nil
}

func readGridLocaleJSON(path string) (map[string]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return map[string]string{}, nil
	}
	var out map[string]string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]string{}
	}
	return out, nil
}

func writeGridLocaleJSON(path string, data map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(path, raw, 0o644)
}

var genI18nCommand Command

func init() {
	genI18nCommand = &GenI18nCommand{
		name:        "geni18n",
		description: "Offline schema/OLAP i18n extractor syncing UI locales/<lang>/grid.json",
	}
	genI18nCommand.InitFlags()
	RegisterCommand(genI18nCommand.Name(), genI18nCommand)
}
