package modfinrbank

import (
	"context"
	"valluvapp/modules"
	modbase "valluvapp/modules/base"
)

const MODULE_NAME = "finrbank"

func (m *FINRetailBankModule) Execute(ctx context.Context, req *modules.Request) *modules.Response {
	return modbase.Process(ctx, m, req)
}
