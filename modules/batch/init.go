package batch

import (
	"context"
	"embed"
	"reflect"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/batchmodel"
	"valluvapp/logging"
	"valluvapp/modules"
)

const MODULE_NAME = "batch"

//go:embed resources/*
var embeddedResources embed.FS

type BatchModule struct {
	modules.BaseModule
}

var (
	logger      *logging.Logger
	entitiesMap map[string]string
	metadata    = modules.ModuleInfo{
		Name:    MODULE_NAME,
		Version: "1.0.0",
		Status:  "active",
	}
)

func init() {
	logger = logging.NewLogger()
	logger.RegisterLoggerFS(MODULE_NAME, embeddedResources)
	entitiesMap = map[string]string{
		"br": core.GetUnderlyingType(reflect.TypeFor[batchmodel.BatchRun]()).Name(),
	}
	module := &BatchModule{
		BaseModule: modules.BaseModule{
			Description: "Standardized CSV-driven mass batch processing and execution tracking module.",
			EntitiesMap: entitiesMap,
			ModuleInfo:  metadata,
			Schema:      dmodelcore.GetSchema(batchmodel.MODULE_NAME),
		},
	}
	modules.RegisterModule(module)
	logger.Info("modules", "module.registered", context.Background(), module.GetModuleInfo())
}
