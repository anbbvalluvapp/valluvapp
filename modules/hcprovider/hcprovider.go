package modhcprovider

import (
	"context"
	"valluvapp/modules"
	modbase "valluvapp/modules/base"
)

const MODULE_NAME = "hcprovider"

func (m *HCProviderModule) Execute(ctx context.Context, req *modules.Request) *modules.Response {
	return modbase.Process(ctx, m, req)
}
