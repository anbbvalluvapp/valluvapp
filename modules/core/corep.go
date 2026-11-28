package modcore

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"valluvapp/core"
	"valluvapp/dmodelcore"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	"valluvapp/persistence"
)

// getAttachment retrieves an attachment by ID reusing the framework's fetchByID via m.Execute.
func (m *CoreModule) getAttachment(ctx context.Context, id uint64) (*coremodel.Attachment, error) {
	req := &modules.Request{
		Path:   fmt.Sprintf("att/%d", id),
		Method: http.MethodGet,
	}
	resp := m.Execute(ctx, req)
	if resp == nil || resp.StatusCode != http.StatusOK || resp.Payload == nil {
		return nil, fmt.Errorf("attachment %d not found", id)
	}

	atts, _, err := modules.Extract[coremodel.Attachment](resp.Payload)
	if err != nil || len(atts) == 0 {
		return nil, fmt.Errorf("attachment %d not found", id)
	}
	return atts[0], nil
}

// getAttachmentContent retrieves the attachment content record reusing fetchByCriteria via m.Execute.
func (m *CoreModule) getAttachmentContent(ctx context.Context, id uint64) (*coremodel.AttachmentContent, error) {
	req := &modules.Request{
		Path:   fmt.Sprintf("attc/AttachmentId=%d", id),
		Method: http.MethodGet,
	}
	resp := m.Execute(ctx, req)
	if resp == nil || resp.StatusCode != http.StatusOK || resp.Payload == nil {
		return nil, fmt.Errorf("attachment content for %d not found", id)
	}

	payload := resp.Payload
	if paged, ok := resp.Payload.(*modules.PagedResult); ok && paged != nil {
		payload = paged.Records
	}

	contents, _, err := modules.Extract[coremodel.AttachmentContent](payload)
	if err != nil || len(contents) == 0 {
		return nil, fmt.Errorf("attachment content for %d not found", id)
	}
	return contents[0], nil
}

// saveAttachmentContent persists the binary payload and updates the parent attachment size using database dialects.
func (m *CoreModule) saveAttachmentContent(ctx context.Context, id uint64, contents []byte) (int64, error) {
	// 1. Verify parent attachment exists (reuses fetchByID via getAttachment)
	att, err := m.getAttachment(ctx, id)
	if err != nil {
		return 0, fmt.Errorf("attachment not found: %w", err)
	}

	tenant, tok := core.GetValue(ctx, coremodel.TenantKey)
	if !tok || tenant.GetId() == 0 {
		return 0, fmt.Errorf("tenant context missing")
	}

	dbctx, cerr := persistence.GetDatabase(ctx)
	if cerr != nil {
		return 0, cerr
	}

	table := m.GetEntityDefinition("AttachmentContent")
	if table == nil {
		return 0, fmt.Errorf("AttachmentContent table definition not found")
	}

	// 2. Check if content record exists (reuses fetchByCriteria via getAttachmentContent)
	existing, _ := m.getAttachmentContent(ctx, id)

	tx, err := dbctx.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	if existing != nil {
		existing.Contents = dmodelcore.Blob(contents)
		contentCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase("Contents"))
		idCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase("Id"))
		tenantCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.GetTenantColName())

		verCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase("Version"))
		sets := []string{
			fmt.Sprintf("%s = %s", contentCol, dbctx.Dialect.Placeholder(1)),
			fmt.Sprintf("%s = %s + 1", verCol, verCol),
		}
		whereClause := fmt.Sprintf(
			"%s = %s AND %s = %s",
			idCol, dbctx.Dialect.Placeholder(2),
			tenantCol, dbctx.Dialect.Placeholder(3),
		)
		updateContentQuery := dbctx.Dialect.BuildUpdate(table.FullTableName(), sets, whereClause)
		op := persistence.SQLOperation{
			TableName: table.FullTableName(),
			Query:     updateContentQuery,
			Args:      []any{contents, existing.Id, tenant.GetId()},
			Model:     existing,
		}
		if err := dbctx.Dialect.ExecuteOperation(ctx, tx, op, m.GetSchema()); err != nil {
			return 0, fmt.Errorf("failed to update content: %w", err)
		}
	} else {
		actor, aok := core.GetUserId(ctx)
		if !aok || strings.TrimSpace(actor) == "" {
			return 0, core.AsErr(core.ErrNotFound, "user")
		}
		contentModel, cerr := dmodelcore.New(actor, func(ac *coremodel.AttachmentContent) core.Err {
			ac.Contents = dmodelcore.Blob(contents)
			ac.Attachment = att
			return nil
		})
		if cerr != nil {
			return 0, cerr
		}
		if contentModel.Version == 0 {
			contentModel.Version = 1
		}
		cols := []string{
			dmodelcore.GetTenantColName(),
			dmodelcore.ToSnakeCase("TypeName"),
			dmodelcore.ToSnakeCase("TypeVersion"),
			dmodelcore.ToSnakeCase("CreatedAt"),
			dmodelcore.ToSnakeCase("CreatedBy"),
			dmodelcore.ToSnakeCase("Version"),
			dmodelcore.ToSnakeCase("AttachmentId"),
			dmodelcore.ToSnakeCase("Contents"),
		}
		placeholders := make([]string, len(cols))
		for i := range cols {
			placeholders[i] = dbctx.Dialect.Placeholder(i + 1)
		}
		insertQuery := dbctx.Dialect.BuildInsert(table.FullTableName(), cols, placeholders)
		insertQuery = dbctx.Dialect.EnhanceInsert(insertQuery)
		args := []any{
			tenant.GetId(),
			contentModel.TypeName,
			contentModel.TypeVersion,
			contentModel.CreatedAt,
			contentModel.CreatedBy,
			contentModel.Version,
			id,
			contents,
		}
		op := persistence.SQLOperation{
			TableName: table.FullTableName(),
			Query:     insertQuery,
			Args:      args,
			Model:     contentModel,
		}
		if err := dbctx.Dialect.ExecuteOperation(ctx, tx, op, m.GetSchema()); err != nil {
			return 0, fmt.Errorf("failed to insert content: %w", err)
		}
	}

	// 3. Update attachment size metadata and ensure MimeType is accurate
	attTable := m.GetEntityDefinition("Attachment")
	if attTable != nil {
		att.Size = int64(len(contents))
		if att.MimeType == "" || att.MimeType == "application/octet-stream" {
			if ext := filepath.Ext(att.Name); ext != "" {
				if m := mime.TypeByExtension(ext); m != "" {
					att.MimeType = m
				}
			}
			if (att.MimeType == "" || att.MimeType == "application/octet-stream") && len(contents) > 0 {
				att.MimeType = http.DetectContentType(contents)
			}
		}

		sizeCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase("Size"))
		mimeCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase("MimeType"))
		idCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.ToSnakeCase("Id"))
		tenantCol := dbctx.Dialect.QuoteIdentifier(dmodelcore.GetTenantColName())

		sets := []string{
			fmt.Sprintf("%s = %s", sizeCol, dbctx.Dialect.Placeholder(1)),
			fmt.Sprintf("%s = %s", mimeCol, dbctx.Dialect.Placeholder(2)),
		}
		whereClause := fmt.Sprintf(
			"%s = %s AND %s = %s",
			idCol, dbctx.Dialect.Placeholder(3),
			tenantCol, dbctx.Dialect.Placeholder(4),
		)
		updateQuery := dbctx.Dialect.BuildUpdate(attTable.FullTableName(), sets, whereClause)
		op := persistence.SQLOperation{
			TableName: attTable.FullTableName(),
			Query:     updateQuery,
			Args:      []any{att.Size, att.MimeType, id, tenant.GetId()},
			Model:     att,
		}
		if err := dbctx.Dialect.ExecuteOperation(ctx, tx, op, m.GetSchema()); err != nil {
			return 0, fmt.Errorf("failed to update attachment size and mime type: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}

	return int64(len(contents)), nil
}
