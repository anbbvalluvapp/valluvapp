package dmodelcore

import (
	"bytes"
	"encoding/gob"
	"valluvapp/core"
	"valluvapp/shared"
)

type SchemaBlueprint struct {
	ModelName string
	Tables    []TableBlueprint
}

type TableBlueprint = shared.TableBlueprint
type ColumnBlueprint = shared.ColumnBlueprint
type RelationBlueprint = shared.RelationBlueprint

// ToBlueprint converts a Schema into its serializable blueprint form.
func (s *Schema) ToBlueprint() *SchemaBlueprint {
	if s == nil {
		return nil
	}

	bp := &SchemaBlueprint{
		ModelName: s.ModelName,
		Tables:    make([]TableBlueprint, 0, len(s.GetTables())),
	}

	for _, t := range s.GetTables() {
		bp.Tables = append(bp.Tables, t.ToBlueprint())
	}

	return bp
}

// SerializeBlueprint converts a SchemaBlueprint into a binary dump using GOB.
func SerializeBlueprint(bp *SchemaBlueprint) ([]byte, core.Err) {
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	if err := enc.Encode(bp); err != nil {
		return nil, core.AsErr(ErrBlueprintEncodeFail, err)
	}
	return buf.Bytes(), nil
}

// DeserializeBlueprint restores a SchemaBlueprint from a binary dump.
func DeserializeBlueprint(data []byte) (*SchemaBlueprint, core.Err) {
	buf := bytes.NewBuffer(data)
	dec := gob.NewDecoder(buf)
	var bp SchemaBlueprint
	if err := dec.Decode(&bp); err != nil {
		return nil, core.AsErr(ErrBlueprintDecodeFail, err)
	}
	return &bp, nil
}
