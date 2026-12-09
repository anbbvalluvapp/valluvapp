package modules

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/dmodels/coremodel"
)

func fetchSelfCareUserByPath(ctx context.Context, path string) (*coremodel.SelfCareUser, core.Err) {
	if coreModule == nil {
		return nil, core.AsErr(core.ErrSystem, "core module unavailable")
	}
	resp := coreModule.Execute(core.WithAuthChannel(ctx, core.ChannelInternal), &Request{
		Path:   path,
		Method: http.MethodGet,
	})
	if resp == nil || resp.Error != nil || resp.StatusCode != http.StatusOK || resp.Payload == nil {
		return nil, core.AsErr(common.ErrAuthentication, "self-care user not found")
	}
	users, _, uerr := Extract[coremodel.SelfCareUser](resp.Payload)
	if uerr != nil || len(users) == 0 || users[0] == nil {
		return nil, core.AsErr(common.ErrAuthentication, "self-care user not found")
	}
	u := users[0]
	today := core.ToDate(time.Now().UTC())
	if !u.IsActive() || !u.IsBetween(today) {
		return nil, core.AsErr(common.ErrAuthentication, "self-care user is inactive or expired")
	}
	return u, nil
}

func fetchSelfCareUserByLoginID(ctx context.Context, loginID string) (*coremodel.SelfCareUser, core.Err) {
	loginID = strings.TrimSpace(loginID)
	if loginID == "" {
		return nil, core.AsErr(common.ErrInvalidData, "loginId is required")
	}
	return fetchSelfCareUserByPath(ctx, "scu/LoginId="+loginID)
}

func fetchSelfCareUserByID(ctx context.Context, id uint64) (*coremodel.SelfCareUser, core.Err) {
	if id == 0 {
		return nil, core.AsErr(common.ErrInvalidData, "invalid self-care user id")
	}
	return fetchSelfCareUserByPath(ctx, fmt.Sprintf("scu/%d", id))
}

func validateSelfCareCredentials(ctx context.Context, mnemonic, loginId, password string) (*coremodel.SelfCareUser, core.Err) {
	latest, cerr := fetchLatestAccountPasswordRecord(ctx, selfCarePasswordSpec, mnemonic, loginId)
	if cerr != nil {
		return nil, cerr
	}

	ok, needsUpgrade := common.VerifyPassword(latest.PasswordHash, password)
	if !strings.EqualFold(latest.Mnemonic, mnemonic) || !ok {
		return nil, core.AsErr(common.ErrAuthentication, fmt.Errorf("invalid credentials"))
	}

	today := core.ToDate(time.Now().UTC())
	if latest.Till != nil && today.After(core.ToDate(latest.Till.UTC())) {
		return nil, core.AsErr(common.ErrPasswordExpired, "Password has expired. Please change your password.")
	}

	if needsUpgrade && latest.Id > 0 {
		upgradeAccountPasswordHashInPlace(ctx, selfCarePasswordSpec, latest.Id, password)
	}

	return fetchSelfCareUserByID(ctx, latest.OwnerPK)
}
