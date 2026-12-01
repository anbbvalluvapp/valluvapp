package modcore

import (
	"context"
	"net/http"
	"strings"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	modbase "valluvapp/modules/base"
)

const MODULE_NAME = "core"

func (m *CoreModule) Execute(ctx context.Context, req *modules.Request) *modules.Response {
	if req != nil && req.Method == http.MethodPost {
		cleanPath := strings.ToLower(strings.Trim(req.Path, "/"))
		if cleanPath == "sr/transfer" || cleanPath == "servicerequest/transfer" || cleanPath == "service_request/transfer" {
			return m.handleSRTransfer(ctx, req)
		}
		if cleanPath == "up" || cleanPath == "user_password" || cleanPath == "userpassword" {
			return m.handleSetUserPassword(ctx, req)
		}
	}
	return modbase.Process(ctx, m, req)
}

func (m *CoreModule) IsTenant(path string) bool {
	// A direct operation on Tenant itself is at most "entity" or
	// "entity/selector". Anything with a further segment (e.g. "t/5/u")
	// targets a *child* of a tenant, not the tenant record.
	parts := strings.Split(path, "/")
	if len(parts) == 0 || len(parts) > 2 {
		return false
	}
	token := parts[0]
	return strings.EqualFold(tenantTypeName, token) || strings.EqualFold(tenantTypeName, entitiesMap[token])
}

// GetAttachmentContent fetches the attachment metadata and its raw binary payload for the current tenant.
func (m *CoreModule) GetAttachmentContent(ctx context.Context, id uint64) (*coremodel.Attachment, []byte, error) {
	att, err := m.getAttachment(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	attc, err := m.getAttachmentContent(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	return att, []byte(attc.Contents), nil
}

// SaveAttachmentContent upserts the raw binary payload for an attachment and updates its size.
func (m *CoreModule) SaveAttachmentContent(ctx context.Context, id uint64, contents []byte) (int64, error) {
	return m.saveAttachmentContent(ctx, id, contents)
}
