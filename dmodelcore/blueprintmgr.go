package dmodelcore

import (
	"fmt"
	"os"
	"path/filepath"
	"valluvapp/core"
)

// DumpAllBlueprints iterates over registered models and writes their binary blueprints to the specified directory.
func DumpAllBlueprints(outputDir string, modelNames []string) core.Err {
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return core.AsErr(ErrBlueprintWriteFail, err)
	}

	for _, name := range modelNames {
		schema, found, cerr := GetDataModel(name)
		if !found {
			fmt.Printf("Warning: Model %s not found\n", name)
			continue
		}
		if cerr != nil {
			fmt.Printf("Warning: Model %s not found, err: %v\n", name, cerr)
		}

		blueprint := schema.ToBlueprint()
		data, err := SerializeBlueprint(blueprint)
		if err != nil {
			return core.AsErr(ErrBlueprintEncodeFail, err)
		}

		filename := fmt.Sprintf("%s.bin", name)
		path := filepath.Join(outputDir, filename)
		if err := os.WriteFile(path, data, 0644); err != nil {
			return core.AsErr(ErrBlueprintWriteFail, err)
		}
		fmt.Printf("Dumped blueprint for %s to %s\n", name, path)
	}

	return nil
}
