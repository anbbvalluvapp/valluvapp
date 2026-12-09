package thesvcs

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodels/coremodel"

	"github.com/gin-gonic/gin"
)

func createPlaneEngine(
	ctx context.Context,
	ginConfig common.GinConfig,
	entryName string,
	builder func(common.GinConfig) (*gin.Engine, string),
) (context.Context, *gin.Engine, string) {
	ctx = core.WithLocale(ctx, ginConfig.DefaultLocale)
	logger.Info(common.MODULE_NAME, "entry.log", ctx, entryName)

	ginEngine, port := builder(ginConfig)
	displayRoutes(ctx, ginEngine)
	return ctx, ginEngine, port
}

func runPlaneEngine(
	ctx context.Context,
	ginConfig common.GinConfig,
	entryName string,
	listenLabel string,
	builder func(common.GinConfig) (*gin.Engine, string),
) error {
	ctx, ginEngine, port := createPlaneEngine(ctx, ginConfig, entryName, builder)
	logger.Info(common.MODULE_NAME, "print.message", ctx, fmt.Sprintf("%s listening on :%s...", listenLabel, port))
	return runServerGracefully(ctx, ginEngine, port)
}

func issueSessionCookie(c *gin.Context, cookieName, cookiePath, token string) {
	setScopedCookie(c, cookieName, token, sessionTTLSeconds, cookiePath)
	c.Header(headerSessionTTL, sessionTTLSecondsStr)
	c.Header(headerExposeHeaders, headerSessionTTL)
}

func writePasswordExpired(c *gin.Context) {
	c.JSON(http.StatusForbidden, gin.H{
		"error": "Password has expired. Please change your password.",
		"code":  errCodePasswordExpired,
	})
}

func writeCoreErr(c *gin.Context, cerr core.Err, defaultStatus int) {
	if defaultStatus == 0 {
		defaultStatus = http.StatusBadRequest
	}
	status, msg := cerr.ForHttp()
	if status == 0 {
		status = defaultStatus
	}
	if strings.TrimSpace(msg) == "" {
		msg = cerr.Error()
	}
	c.JSON(status, asErrorH(msg))
}

func rejectDisallowedCRUDMethod(c *gin.Context) bool {
	if c.Request.Method == http.MethodPatch || c.Request.Method == http.MethodPut {
		c.AbortWithStatus(http.StatusMethodNotAllowed)
		return true
	}
	return false
}

func writeAttachmentDownload(c *gin.Context, att *coremodel.Attachment, contents []byte, forceDownload bool) {
	disposition := "inline"
	if forceDownload || c.Query("download") == "true" {
		disposition = "attachment"
	}
	c.Header("Content-Disposition", fmt.Sprintf("%s; filename=%q", disposition, att.Name))
	c.Header("Content-Type", att.MimeType)
	c.Header("Content-Length", strconv.Itoa(len(contents)))
	c.Header("Cache-Control", "private, max-age=86400")
	c.Data(http.StatusOK, att.MimeType, contents)
}

func mergePreferenceUpdates(existing map[string]any, updates map[string]*string) map[string]any {
	prefs := make(map[string]any, len(existing)+len(updates))
	for k, v := range existing {
		prefs[k] = v
	}
	for k, ptr := range updates {
		if ptr == nil {
			continue
		}
		if v := strings.TrimSpace(*ptr); v != "" {
			prefs[k] = v
		}
	}
	return prefs
}

type realmPasswordChangeOpts struct {
	useLoginID  bool
	preCheck    func(c *gin.Context, mnemonic, accountID string) bool
	changeFn    func(ctx context.Context, mnemonic, accountID, currentPassword, newPassword string) (time.Time, core.Err)
	clearCookie func(c *gin.Context, mnemonic string)
}

func handleRealmPasswordChange(c *gin.Context, opts realmPasswordChangeOpts) {
	mnemonic := c.Param(core.MNEMONIC)
	var req struct {
		Mnemonic        string `json:"mnemonic"`
		UserId          string `json:"userId"`
		LoginId         string `json:"loginId"`
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := c.BindJSON(&req); err != nil {
		c.JSON(http.StatusUnprocessableEntity, asErrorH(err.Error()))
		return
	}
	if req.Mnemonic != "" && !strings.EqualFold(req.Mnemonic, mnemonic) {
		c.JSON(http.StatusBadRequest, asErrorH(core.MNEMONIC))
		return
	}

	accountField := "userId"
	accountID := strings.TrimSpace(req.UserId)
	if opts.useLoginID {
		accountField = "loginId"
		accountID = strings.TrimSpace(req.LoginId)
	}

	if opts.preCheck != nil && !opts.preCheck(c, mnemonic, accountID) {
		return
	}
	if accountID == "" || req.CurrentPassword == "" || req.NewPassword == "" {
		c.JSON(http.StatusBadRequest, asErrorH(fmt.Sprintf("%s, currentPassword, and newPassword are required", accountField)))
		return
	}
	if len(req.NewPassword) < common.MinPasswordLength {
		c.JSON(http.StatusBadRequest, asErrorH(fmt.Sprintf("New password must be at least %d characters long", common.MinPasswordLength)))
		return
	}
	if req.NewPassword == req.CurrentPassword {
		c.JSON(http.StatusBadRequest, asErrorH("New password cannot be the same as the current password"))
		return
	}

	validTill, cerr := opts.changeFn(c.Request.Context(), mnemonic, accountID, req.CurrentPassword, req.NewPassword)
	if cerr != nil {
		writeCoreErr(c, cerr, http.StatusBadRequest)
		return
	}

	if opts.clearCookie != nil {
		opts.clearCookie(c, mnemonic)
	}
	c.JSON(http.StatusOK, gin.H{
		"status":    "ok",
		"validTill": validTill.Format(time.DateOnly),
	})
}
