package modhcpayer

import (
	"context"
	"valluvapp/modules"
	modbase "valluvapp/modules/base"
)

const MODULE_NAME = "hcpayer"

func (m *HCPayerModule) Execute(ctx context.Context, req *modules.Request) *modules.Response {
	return modbase.Process(ctx, m, req)
}
