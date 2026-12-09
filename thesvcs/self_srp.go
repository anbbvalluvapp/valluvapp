package thesvcs

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"valluvapp/core"
	"valluvapp/dmodels/coremodel"
	"valluvapp/modules"
	modcore "valluvapp/modules/core"
	"valluvapp/persistence"
	"valluvapp/shared"

	"github.com/gin-gonic/gin"
)

func fetchAttachmentsForTarget(ctx context.Context, typeName, modName string, targetID uint64) []map[string]any {
	coreMod, cerr := modules.GetCoreModule()
	if cerr != nil || coreMod == nil {
		return nil
	}
	typeNames := []string{typeName, modName + "model." + typeName}
	dbCtx, derr := persistence.GetDatabase(ctx)
	if derr != nil || dbCtx == nil {
		return nil
	}
	tenant, tok := modules.ResolveTenant(ctx)
	if !tok || tenant.GetId() == 0 {
		return nil
	}
	spec := map[string]any{
		shared.QueryKeyRoot: map[string]any{
			shared.QueryKeyType:       "Attachment",
			shared.QueryKeyProjection: []string{core.ID_ATTR_NAME, "Name", "MimeType", "Size", "KindA", core.CREATED_AT_ATTR_NAME},
			shared.QueryKeyWhere: map[string]any{
				shared.QueryKeyAnd: []any{
					map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: tenant.GetId()},
					map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ACTIVE_ATTR_NAME, shared.QueryKeyValue: true},
					map[string]any{shared.QueryKeyOp: string(shared.OpIn), shared.QueryKeyField: "EntityTypeName", shared.QueryKeyValue: typeNames},
					map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: "EntityId", shared.QueryKeyValue: targetID},
				},
			},
		},
	}
	rows, _, _, qerr := queryScopedProjectionRows(ctx, dbCtx, coreMod.GetSchema(), spec, "-"+core.ID_ATTR_NAME, 1, 100)
	if qerr != nil {
		return nil
	}
	return rows
}

func fetchCustomerServiceRequests(ctx context.Context, graph *modules.SelfCareGraph) ([]*coremodel.ServiceRequest, error) {
	if graph == nil {
		return nil, nil
	}
	coreMod, cerr := modules.GetCoreModule()
	if cerr != nil || coreMod == nil {
		return nil, cerr
	}
	dbCtx, derr := persistence.GetDatabase(ctx)
	if derr != nil || dbCtx == nil || dbCtx.DB == nil || dbCtx.Engine == nil || coreMod.GetSchema() == nil {
		return nil, fmt.Errorf("failed fetching service requests")
	}

	// Collect all non-truncated owned Tier 1 EntityIds so large tenants with >200 SRs never clip customer tickets
	hasTruncated := false
	idSet := make(map[uint64]bool)
	for ent, ids := range graph.Tier1List {
		if graph.Tier1Truncated[ent] {
			hasTruncated = true
		}
		for _, id := range ids {
			if id > 0 {
				idSet[id] = true
			}
		}
	}
	if !hasTruncated && len(idSet) == 0 {
		return nil, nil
	}

	var matchedIDs []uint64
	if !hasTruncated && len(idSet) > 0 {
		allIDs := make([]uint64, 0, len(idSet))
		for id := range idSet {
			allIDs = append(allIDs, id)
		}
		sort.Slice(allIDs, func(i, j int) bool { return allIDs[i] < allIDs[j] })

		seenSR := make(map[uint64]bool)
		const chunk = 200
		for start := 0; start < len(allIDs); start += chunk {
			end := start + chunk
			if end > len(allIDs) {
				end = len(allIDs)
			}
			spec := map[string]any{
				shared.QueryKeyRoot: map[string]any{
					shared.QueryKeyType:       "ServiceRequest",
					shared.QueryKeyProjection: []string{core.ID_ATTR_NAME},
					shared.QueryKeyWhere: map[string]any{
						shared.QueryKeyAnd: []any{
							map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.TENANT_ID_ATTR_NAME, shared.QueryKeyValue: graph.TenantID},
							map[string]any{shared.QueryKeyOp: string(shared.OpEq), shared.QueryKeyField: core.ACTIVE_ATTR_NAME, shared.QueryKeyValue: true},
							map[string]any{shared.QueryKeyOp: string(shared.OpIn), shared.QueryKeyField: "EntityId", shared.QueryKeyValue: allIDs[start:end]},
						},
					},
				},
			}
			sqlStr, args, berr := dbCtx.Engine.BuildSearchWindowQuery(coreMod.GetSchema(), shared.QueryKeyRoot, spec, "-OpeningDate", 200, 0)
			if berr != nil {
				continue
			}
			rows, qerr := dbCtx.DB.QueryContext(ctx, sqlStr, args...)
			if qerr != nil {
				continue
			}
			for rows.Next() {
				var srID uint64
				if rows.Scan(&srID) == nil && srID > 0 && !seenSR[srID] {
					seenSR[srID] = true
					matchedIDs = append(matchedIDs, srID)
				}
			}
			rows.Close()
		}
		if len(matchedIDs) == 0 {
			return nil, nil
		}
	}

	var out []*coremodel.ServiceRequest
	if len(matchedIDs) > 0 {
		for _, srID := range matchedIDs {
			resp := coreMod.Execute(ctx, &modules.Request{
				Path:         fmt.Sprintf("/sr/%d", srID),
				Method:       http.MethodGet,
				Params:       map[string][]string{shared.ParamDepth: {"1"}},
				HydrateDepth: 1,
			})
			if resp != nil && resp.Error == nil && resp.Payload != nil {
				srs, _, _ := modules.Extract[coremodel.ServiceRequest](resp.Payload)
				for _, sr := range srs {
					if graph.CanAccessServiceRequest(ctx, sr) {
						out = append(out, sr)
					}
				}
			}
		}
		sort.Slice(out, func(i, j int) bool {
			return out[i].OpeningDate.After(out[j].OpeningDate)
		})
		return out, nil
	}

	resp := coreMod.Execute(ctx, &modules.Request{
		Path:         "/sr",
		Method:       http.MethodGet,
		Params:       map[string][]string{shared.ParamDepth: {"1"}, shared.ParamSort: {"-OpeningDate"}, shared.ParamPageSize: {"200"}},
		HydrateDepth: 1,
	})
	if resp == nil || resp.Error != nil || resp.Payload == nil {
		return nil, fmt.Errorf("failed fetching service requests")
	}
	srs, _, _ := modules.Extract[coremodel.ServiceRequest](resp.Payload)
	for _, sr := range srs {
		if graph.CanAccessServiceRequest(ctx, sr) {
			out = append(out, sr)
		}
	}
	return out, nil
}

func handleSelfListSR(c *gin.Context) {
	renewSessionIfEligible(c)
	_, graph, ok := resolveSelfGraphFromContext(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	srs, err := fetchCustomerServiceRequests(ctx, graph)
	if err != nil {
		c.JSON(http.StatusInternalServerError, asErrorH(err.Error()))
		return
	}
	statusFilter := strings.ToUpper(strings.TrimSpace(c.Query("status")))
	items := make([]map[string]any, 0, len(srs))
	for _, sr := range srs {
		if statusFilter != "" && !strings.EqualFold(sr.Status, statusFilter) {
			continue
		}
		items = append(items, modules.SanitizeServiceRequestForCustomer(sr))
	}
	c.JSON(http.StatusOK, gin.H{
		"records":       items,
		"total_records": len(items),
	})
}

func handleSelfGetSR(c *gin.Context) {
	renewSessionIfEligible(c)
	_, graph, ok := resolveSelfGraphFromContext(c)
	if !ok {
		return
	}
	srID, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || srID == 0 {
		c.JSON(http.StatusBadRequest, asErrorH("Invalid service request ID"))
		return
	}
	ctx := c.Request.Context()
	coreMod, cerr := modules.GetCoreModule()
	if cerr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Core module unavailable"))
		return
	}
	resp := coreMod.Execute(ctx, &modules.Request{
		Path:         fmt.Sprintf("/sr/%d", srID),
		Method:       http.MethodGet,
		Params:       map[string][]string{shared.ParamDepth: {"2"}},
		HydrateDepth: 2,
	})
	if resp == nil || resp.StatusCode != http.StatusOK || resp.Payload == nil {
		c.JSON(http.StatusNotFound, asErrorH("Service request not found"))
		return
	}
	srs, _, _ := modules.Extract[coremodel.ServiceRequest](resp.Payload)
	if len(srs) == 0 || !graph.CanAccessServiceRequest(ctx, srs[0]) {
		c.JSON(http.StatusNotFound, asErrorH("Service request not found"))
		return
	}
	sr := srs[0]
	sanitized := modules.SanitizeServiceRequestForCustomer(sr)
	atts := fetchAttachmentsForTarget(ctx, "ServiceRequest", "core", sr.Id)
	sanitized["Attachments"] = atts
	c.JSON(http.StatusOK, sanitized)
}

func generateSRNumber() string {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	seq := int64(100000)
	if err == nil {
		seq += n.Int64()
	}
	return fmt.Sprintf("SC-%s-%06d", time.Now().UTC().Format("20060102"), seq)
}

func handleSelfCreateSR(c *gin.Context) {
	renewSessionIfEligible(c)
	scope, graph, ok := resolveSelfGraphFromContext(c)
	if !ok {
		return
	}
	var req struct {
		Title            string `json:"title"`
		Description      string `json:"description"`
		Kind             string `json:"kind"`
		Severity         string `json:"severity"`
		Priority         string `json:"priority"`
		CategoryId       uint64 `json:"categoryId"`
		SubCategoryId    uint64 `json:"subCategoryId"`
		LinkedEntityType string `json:"linkedEntityType"`
		LinkedEntityId   uint64 `json:"linkedEntityId"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(http.StatusUnprocessableEntity, asErrorH("Invalid service request payload"))
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		c.JSON(http.StatusBadRequest, asErrorH("Title is required"))
		return
	}

	ctx := c.Request.Context()
	targetType := strings.TrimSpace(req.LinkedEntityType)
	targetID := req.LinkedEntityId

	// Default general SRs automatically to the customer's bound root record
	if targetType == "" || targetID == 0 {
		targetType = scope.RootEntity
		targetID = scope.RootID
	} else {
		if !graph.ContainsOwnedPolymorphicTarget(ctx, targetType, targetID) {
			c.JSON(http.StatusForbidden, asErrorH("Cannot link service request to an unowned record"))
			return
		}
	}

	_, tbl, okTbl := graph.ResolveAllowedTable(scope.RootModule, targetType)
	qualifiedType := targetType
	if okTbl && tbl != nil && tbl.Type != nil {
		if _, _, qn := core.GetQualifiedName(tbl.Type); qn != "" {
			qualifiedType = qn
		}
	}

	kind := strings.ToUpper(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = "REQUEST"
	}
	severity := strings.ToUpper(strings.TrimSpace(req.Severity))
	if severity == "" {
		severity = "MEDIUM"
	}
	priority := strings.ToUpper(strings.TrimSpace(req.Priority))
	if priority == "" {
		priority = "P3"
	}

	srPayload := map[string]any{
		"RequestNumber":     generateSRNumber(),
		"OpeningDate":       time.Now().UTC().Format(time.RFC3339),
		"Kind":              kind,
		"Status":            "OPEN",
		"Severity":          severity,
		"Priority":          priority,
		"Title":             title,
		"Description":       strings.TrimSpace(req.Description),
		"EntityTypeName":    qualifiedType,
		"EntityTypeVersion": 1,
		"EntityId":          targetID,
	}
	if req.CategoryId > 0 {
		srPayload["Category"] = map[string]any{core.ID_ATTR_NAME: req.CategoryId}
	}
	if req.SubCategoryId > 0 {
		srPayload["SubCategory"] = map[string]any{core.ID_ATTR_NAME: req.SubCategoryId}
	}

	coreMod, cerr := modules.GetCoreModule()
	if cerr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Core module unavailable"))
		return
	}
	bodyBytes, _ := json.Marshal(srPayload)
	resp := coreMod.Execute(ctx, &modules.Request{
		Path:   "/sr",
		Method: http.MethodPost,
		Body:   bodyBytes,
	})
	if resp == nil || resp.Error != nil {
		status := http.StatusBadRequest
		msg := "Failed to create service request"
		if resp != nil && resp.Error != nil {
			if resp.StatusCode > 0 {
				status = resp.StatusCode
			}
			msg = resp.Error.Error()
		}
		c.JSON(status, asErrorH(msg))
		return
	}
	srs, _, _ := modules.Extract[coremodel.ServiceRequest](resp.Payload)
	if len(srs) > 0 && srs[0] != nil {
		c.JSON(http.StatusCreated, modules.SanitizeServiceRequestForCustomer(srs[0]))
		return
	}
	c.JSON(http.StatusCreated, resp.Payload)
}

func handleSelfCreateSRNote(c *gin.Context) {
	renewSessionIfEligible(c)
	_, graph, ok := resolveSelfGraphFromContext(c)
	if !ok {
		return
	}
	srID, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || srID == 0 {
		c.JSON(http.StatusBadRequest, asErrorH("Invalid service request ID"))
		return
	}
	var req struct {
		NoteText string `json:"noteText"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(http.StatusUnprocessableEntity, asErrorH("Invalid note payload"))
		return
	}
	noteText := strings.TrimSpace(req.NoteText)
	if noteText == "" {
		c.JSON(http.StatusBadRequest, asErrorH("noteText is required"))
		return
	}

	ctx := c.Request.Context()
	coreMod, cerr := modules.GetCoreModule()
	if cerr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Core module unavailable"))
		return
	}
	srResp := coreMod.Execute(ctx, &modules.Request{
		Path: fmt.Sprintf("/sr/%d", srID), Method: http.MethodGet,
	})
	if srResp == nil || srResp.StatusCode != http.StatusOK || srResp.Payload == nil {
		c.JSON(http.StatusNotFound, asErrorH("Service request not found"))
		return
	}
	srs, _, _ := modules.Extract[coremodel.ServiceRequest](srResp.Payload)
	if len(srs) == 0 || !graph.CanAccessServiceRequest(ctx, srs[0]) {
		c.JSON(http.StatusNotFound, asErrorH("Service request not found"))
		return
	}
	st := strings.ToUpper(strings.TrimSpace(srs[0].Status))
	if st == "CLOSED" || st == "CANCELLED" {
		c.JSON(http.StatusBadRequest, asErrorH("Cannot add notes to a closed or cancelled service request"))
		return
	}

	notePayload, _ := json.Marshal(map[string]any{
		"ServiceRequest": map[string]any{core.ID_ATTR_NAME: srID},
		"NoteText":       noteText,
	})
	noteResp := coreMod.Execute(ctx, &modules.Request{
		Path:   fmt.Sprintf("/sr/%d/notes", srID),
		Method: http.MethodPost,
		Body:   notePayload,
	})
	if noteResp == nil || noteResp.Error != nil {
		c.JSON(http.StatusBadRequest, asErrorH("Failed to add note"))
		return
	}
	c.JSON(http.StatusCreated, noteResp.Payload)
}

func handleSelfUploadSRAttachment(c *gin.Context) {
	renewSessionIfEligible(c)
	_, graph, ok := resolveSelfGraphFromContext(c)
	if !ok {
		return
	}
	srID, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || srID == 0 {
		c.JSON(http.StatusBadRequest, asErrorH("Invalid service request ID"))
		return
	}

	ctx := c.Request.Context()
	coreModAny, cerr := modules.GetCoreModule()
	if cerr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Core module unavailable"))
		return
	}
	coreMod, okMod := coreModAny.(*modcore.CoreModule)
	if !okMod {
		c.JSON(http.StatusInternalServerError, asErrorH("Core module type mismatch"))
		return
	}

	srResp := coreMod.Execute(ctx, &modules.Request{
		Path: fmt.Sprintf("/sr/%d", srID), Method: http.MethodGet,
	})
	if srResp == nil || srResp.StatusCode != http.StatusOK || srResp.Payload == nil {
		c.JSON(http.StatusNotFound, asErrorH("Service request not found"))
		return
	}
	srs, _, _ := modules.Extract[coremodel.ServiceRequest](srResp.Payload)
	if len(srs) == 0 || !graph.CanAccessServiceRequest(ctx, srs[0]) {
		c.JSON(http.StatusNotFound, asErrorH("Service request not found"))
		return
	}

	var fileName, mimeType string
	var contents []byte
	ct := strings.ToLower(c.GetHeader("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxAttachmentBodyBytes)
		fh, ferr := c.FormFile("file")
		if ferr != nil || fh == nil {
			c.JSON(http.StatusBadRequest, asErrorH("Multipart form field 'file' is required"))
			return
		}
		f, oerr := fh.Open()
		if oerr != nil {
			c.JSON(http.StatusBadRequest, asErrorH("Failed reading uploaded file"))
			return
		}
		defer f.Close()
		var rerr error
		contents, rerr = io.ReadAll(io.LimitReader(f, maxAttachmentBodyBytes+1))
		if rerr != nil || int64(len(contents)) > maxAttachmentBodyBytes {
			c.JSON(http.StatusRequestEntityTooLarge, asErrorH("Attachment exceeds maximum allowed size"))
			return
		}
		fileName = filepath.Base(fh.Filename)
		mimeType = fh.Header.Get("Content-Type")
	} else {
		var status int
		var msg string
		contents, status, msg = readBoundedBody(c, maxAttachmentBodyBytes)
		if msg != "" {
			c.JSON(status, asErrorH(msg))
			return
		}
		fileName = filepath.Base(strings.TrimSpace(c.GetHeader("X-Filename")))
		mimeType = strings.TrimSpace(c.GetHeader("Content-Type"))
	}

	if fileName == "" || fileName == "." {
		fileName = fmt.Sprintf("attachment-%d.bin", time.Now().UTC().Unix())
	}
	if len(fileName) > 128 {
		fileName = fileName[len(fileName)-128:]
	}
	if mimeType == "" {
		mimeType = http.DetectContentType(contents)
	}
	if len(mimeType) > 64 {
		mimeType = mimeType[:64]
	}

	attBody, _ := json.Marshal(map[string]any{
		"Name":              fileName,
		"MimeType":          mimeType,
		"Size":              int64(len(contents)),
		"EntityTypeName":    "coremodel.ServiceRequest",
		"EntityTypeVersion": 1,
		"EntityId":          srID,
	})
	attResp := coreMod.Execute(ctx, &modules.Request{
		Path:   "/att",
		Method: http.MethodPost,
		Body:   attBody,
	})
	if attResp == nil || attResp.Error != nil || attResp.Payload == nil {
		c.JSON(http.StatusBadRequest, asErrorH("Failed to create attachment metadata"))
		return
	}
	atts, _, _ := modules.Extract[coremodel.Attachment](attResp.Payload)
	if len(atts) == 0 || atts[0] == nil || atts[0].Id == 0 {
		c.JSON(http.StatusInternalServerError, asErrorH("Attachment ID missing"))
		return
	}
	attID := atts[0].Id
	size, serr := coreMod.SaveAttachmentContent(ctx, attID, contents)
	if serr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH(serr.Error()))
		return
	}
	c.JSON(http.StatusCreated, gin.H{
		"Id":       attID,
		"Name":     fileName,
		"MimeType": mimeType,
		"Size":     size,
	})
}

func handleSelfDownloadAttachment(c *gin.Context) {
	renewSessionIfEligible(c)
	_, graph, ok := resolveSelfGraphFromContext(c)
	if !ok {
		return
	}
	attID, err := strconv.ParseUint(strings.TrimSpace(c.Param("attId")), 10, 64)
	if err != nil || attID == 0 {
		c.JSON(http.StatusBadRequest, asErrorH("Invalid attachment ID"))
		return
	}

	ctx := c.Request.Context()
	coreModAny, cerr := modules.GetCoreModule()
	if cerr != nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Core module unavailable"))
		return
	}
	coreMod, okMod := coreModAny.(*modcore.CoreModule)
	if !okMod {
		c.JSON(http.StatusInternalServerError, asErrorH("Core module type mismatch"))
		return
	}

	att, contents, gerr := coreMod.GetAttachmentContent(ctx, attID)
	if gerr != nil || att == nil || !graph.CanAccessAttachment(ctx, att) {
		c.JSON(http.StatusNotFound, asErrorH("Attachment not found"))
		return
	}
	writeAttachmentDownload(c, att, contents, false)
}

func handleSelfChat(c *gin.Context) {
	scope, _, ok := resolveSelfGraphFromContext(c)
	if !ok {
		return
	}
	if !scope.Config.IsChatEnabled() {
		c.JSON(http.StatusForbidden, asErrorH("Assistant chat is disabled for self-care"))
		return
	}
	agentMod, cerr := modules.GetAgentModule()
	if cerr != nil || agentMod == nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Agent module unavailable"))
		return
	}
	processCRUD("/da", c, agentMod)
}

func handleSelfConversations(c *gin.Context) {
	scope, _, ok := resolveSelfGraphFromContext(c)
	if !ok {
		return
	}
	if !scope.Config.IsChatEnabled() {
		c.JSON(http.StatusForbidden, asErrorH("Assistant chat is disabled for self-care"))
		return
	}
	agentMod, cerr := modules.GetAgentModule()
	if cerr != nil || agentMod == nil {
		c.JSON(http.StatusInternalServerError, asErrorH("Agent module unavailable"))
		return
	}
	convID := strings.TrimSpace(c.Param("id"))
	path := "/conversations"
	if convID != "" {
		path = "/conversations/" + convID
	}
	processCRUD(path, c, agentMod)
}
