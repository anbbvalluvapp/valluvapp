package batch

import (
	"context"
	"valluvapp/modules"
	modbase "valluvapp/modules/base"
)

// BatchRequest configures an offline batch directory run for the active tenant.
type BatchRequest struct {
	TargetModule string `json:"target_module,omitempty"`
	TargetEntity string `json:"target_entity,omitempty"`
	BatchDir     string `json:"-"` // Optional CLI/test override; defaults to VAPP_TENANT_DIR/<mnemonic>/batch.
	Workers      int    `json:"workers,omitempty"`
	ChunkSize    int    `json:"chunk_size,omitempty"`
	Force        bool   `json:"force,omitempty"`
}

func (m *BatchModule) Execute(ctx context.Context, req *modules.Request) *modules.Response {
	return modbase.Process(ctx, m, req)
}
