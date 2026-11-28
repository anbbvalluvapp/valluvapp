package thesvcs

import (
	"io"
	"net/http"
	"strings"
	"valluvapp/core"
	"valluvapp/modules"

	"github.com/gin-gonic/gin"
)

// ==========================================
// METHOD 1: Single-Request Multipart Upload
// ==========================================
func handleSingleRequestMultipart(c *gin.Context, localMod modules.DomainModule, _ core.TenantConfig, userId string, tenantId string) {
	var err error
	var savedFilePaths []string

	defer func() {
		if err != nil && len(savedFilePaths) > 0 {
			// Rollback/cleanup files if needed
		}
	}()

	req := modules.Request{
		Path:   c.Param("path"),
		Method: c.Request.Method,
	}

	if strings.HasPrefix(c.GetHeader("Content-Type"), "multipart/form-data") {
		if err = c.Request.ParseMultipartForm(32 << 20); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to parse multipart form"})
			return
		}

		req.Params = make(map[string][]string)
		for k, v := range c.Request.PostForm {
			req.Params[k] = v
		}

		if c.Request.MultipartForm != nil && c.Request.MultipartForm.File != nil {
			req.Files = c.Request.MultipartForm.File
		}

		if deleteKeys := c.PostForm("delete_files"); deleteKeys != "" {
			req.Params["delete_files"] = []string{deleteKeys}
		}
	} else {
		if c.Request.Body != nil {
			req.Body, err = io.ReadAll(c.Request.Body)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
				return
			}
		}
		req.Params = make(map[string][]string)
		for k, v := range c.Request.URL.Query() {
			req.Params[k] = v
		}
	}

	ctx := core.WithTenantMnemonic(c.Request.Context(), tenantId)
	ctx = core.WithUserId(ctx, userId)

	// ctx, err = persistence.WithDatabase(ctx)

	resp := localMod.Execute(ctx, &req)
	if resp.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": resp.Error.Error()})
		return
	}

	for k, v := range resp.Headers {
		c.Header(k, v)
	}
	c.JSON(resp.StatusCode, resp.Payload)
}

// ==========================================
// METHOD 2: Staged Upload Pattern (Chat Agent Style)
// ==========================================
func handleStagedUploadPattern(c *gin.Context, localMod modules.DomainModule, cfg core.TenantConfig, userId string, tenantId string) {
	var err error
	path := c.Param("path")
	req := modules.Request{
		Path:   path,
		Method: c.Request.Method,
	}

	if strings.HasSuffix(path, "/files/upload") && c.Request.Method == http.MethodPost {
		if err = c.Request.ParseMultipartForm(32 << 20); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to parse upload form"})
			return
		}
		if c.Request.MultipartForm != nil {
			req.Files = c.Request.MultipartForm.File
		}
	} else if strings.HasSuffix(path, "/files/delete") && (c.Request.Method == http.MethodDelete || c.Request.Method == http.MethodPost) {
		if c.Request.Body != nil {
			req.Body, err = io.ReadAll(c.Request.Body)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid delete payload"})
				return
			}
		}
	} else {
		if c.Request.Body != nil {
			req.Body, err = io.ReadAll(c.Request.Body)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
				return
			}
		}
	}

	req.Params = make(map[string][]string)
	for k, v := range c.Request.URL.Query() {
		req.Params[k] = v
	}

	ctx := core.WithTenantMnemonic(c.Request.Context(), tenantId)
	ctx = core.WithUserId(ctx, userId)

	// dbctx, err := persistence.SetupDatabaseContext(cfg)
	// if err != nil {
	// 	c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
	// 	return
	// }
	// ctx, _ = persistence.WithDatabase(ctx)

	resp := localMod.Execute(ctx, &req)
	if resp.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": resp.Error.Error()})
		return
	}

	for k, v := range resp.Headers {
		c.Header(k, v)
	}
	c.JSON(resp.StatusCode, resp.Payload)
}
