package modcore

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"valluvapp/core"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	modbase "valluvapp/modules/base"
)

const MODULE_NAME = "core"

const ErrAuthorization = core.ErrAuthorization

func (m *CoreModule) Execute(ctx context.Context, req *modules.Request) *modules.Response {
	if req != nil && req.Method == http.MethodPost {
		cleanPath := strings.ToLower(strings.Trim(req.Path, "/"))
		parts := strings.Split(cleanPath, "/")
		if len(parts) > 0 && parts[0] != "" {
			if tbl := m.ResolveEntityTable(parts[0]); tbl != nil {
				switch {
				case len(parts) == 2 && parts[1] == "transfer" && tbl.TypeName == "ServiceRequest":
					if aerr := modules.Authorize(ctx, MODULE_NAME, "ServiceRequest", modules.ActionUpdate); aerr != nil {
						return modules.CreateResponse(http.StatusForbidden, aerr)
					}
					return m.handleSRTransfer(ctx, req)
				case len(parts) == 1 && tbl.TypeName == "UserPassword":
					if aerr := modules.Authorize(ctx, MODULE_NAME, "UserPassword", modules.ActionCreate); aerr != nil {
						return modules.CreateResponse(http.StatusForbidden, aerr)
					}
					return m.handleSetAccountPassword(ctx, req, false)
				case len(parts) == 1 && tbl.TypeName == "SelfCarePassword":
					if aerr := modules.Authorize(ctx, MODULE_NAME, "SelfCarePassword", modules.ActionCreate); aerr != nil {
						return modules.CreateResponse(http.StatusForbidden, aerr)
					}
					return m.handleSetAccountPassword(ctx, req, true)
				}
			}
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
	if att == nil {
		return nil, nil, fmt.Errorf("attachment %d not found", id)
	}
	attc, err := m.getAttachmentContent(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if attc == nil {
		return nil, nil, fmt.Errorf("attachment content for %d not found", id)
	}
	return att, []byte(attc.Contents), nil
}

// SaveAttachmentContent upserts the raw binary payload for an attachment and updates its size.
func (m *CoreModule) SaveAttachmentContent(ctx context.Context, id uint64, contents []byte) (int64, error) {
	return m.saveAttachmentContent(ctx, id, contents)
}
