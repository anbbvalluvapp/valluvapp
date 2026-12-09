package common

import (
	"context"
	"fmt"
	"strings"
	"time"
	"valluvapp/core"

	"github.com/golang-jwt/jwt/v5"
)

// GetJWTKey returns the secret key for JWT signing, preferring environment variables.
func GetJWTKey(cfg core.TenantConfig) []byte {
	return []byte(cfg.SignKey)
}

type Claims struct {
	Mnemonic     string `json:"mnemonic"`
	UserId       string `json:"userId"`
	UserName     string `json:"userName"`
	SessionId    string `json:"sid,omitempty"`
	AuthProvider string `json:"authProvider,omitempty"`
	Realm        string `json:"realm,omitempty"`
	SelfUserId   uint64 `json:"scUid,omitempty"`
	RootModule   string `json:"rootMod,omitempty"`
	RootEntity   string `json:"rootEnt,omitempty"`
	RootId       uint64 `json:"rootId,omitempty"`
	jwt.RegisteredClaims
}

func GenerateToken(ctx context.Context, userId, userName string, duration time.Duration, sessionID ...string) (val string, cerr core.Err) {
	sid := ""
	if len(sessionID) > 0 {
		sid = sessionID[0]
	}
	return GenerateTokenWithRealm(ctx, userId, userName, duration, sid, core.AUTH_MODE_LOCAL, core.REALM_APP)
}

func GenerateTokenWithProvider(ctx context.Context, userId, userName string, duration time.Duration, sessionID, authProvider string) (val string, cerr core.Err) {
	return GenerateTokenWithRealm(ctx, userId, userName, duration, sessionID, authProvider, core.REALM_APP)
}

func GenerateTokenWithRealm(ctx context.Context, userId, userName string, duration time.Duration, sessionID, authProvider, realm string) (val string, cerr core.Err) {
	expirationTime := time.Now().Add(duration)
	mnemonic, mok := core.GetTenantMnemonic(ctx)
	cfg, cok := core.GetTenantConfig(ctx)
	if !mok || !cok {
		return val, core.AsErr(ErrAuthentication, "mnemonic or config")
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = fmt.Sprintf("%s_%d", strings.TrimSpace(userId), time.Now().UTC().UnixNano())
	}
	provider := strings.TrimSpace(authProvider)
	if provider == "" {
		provider = core.AUTH_MODE_LOCAL
	}
	r := strings.TrimSpace(realm)
	if r == "" {
		r = core.REALM_APP
	}
	claims := &Claims{
		Mnemonic:     mnemonic,
		UserId:       userId,
		UserName:     userName,
		SessionId:    sid,
		AuthProvider: provider,
		Realm:        r,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(expirationTime),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	if v, err := token.SignedString(GetJWTKey(cfg)); err == nil {
		val = v
	} else {
		return val, core.AsErr(ErrAuthentication, err)
	}
	return val, nil
}

// GenerateSelfCareToken mints an HS256 JWT strictly scoped to core.REALM_SELF and a bound domain root entity.
func GenerateSelfCareToken(ctx context.Context, selfUserID uint64, loginID, displayName string, duration time.Duration, sessionID, rootModule, rootEntity string, rootID uint64) (val string, cerr core.Err) {
	expirationTime := time.Now().Add(duration)
	mnemonic, mok := core.GetTenantMnemonic(ctx)
	cfg, cok := core.GetTenantConfig(ctx)
	if !mok || !cok {
		return val, core.AsErr(ErrAuthentication, "mnemonic or config")
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = fmt.Sprintf("sc_%s_%d", strings.TrimSpace(loginID), time.Now().UTC().UnixNano())
	}
	claims := &Claims{
		Mnemonic:     mnemonic,
		UserId:       strings.TrimSpace(loginID),
		UserName:     strings.TrimSpace(displayName),
		SessionId:    sid,
		AuthProvider: core.AUTH_MODE_LOCAL,
		Realm:        core.REALM_SELF,
		SelfUserId:   selfUserID,
		RootModule:   strings.TrimSpace(rootModule),
		RootEntity:   strings.TrimSpace(rootEntity),
		RootId:       rootID,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(expirationTime),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	if v, err := token.SignedString(GetJWTKey(cfg)); err == nil {
		val = v
	} else {
		return val, core.AsErr(ErrAuthentication, err)
	}
	return val, nil
}

func ValidateToken(ctx context.Context, tokenStr string) (*Claims, core.Err) {
	claims := &Claims{}

	tkn, err := jwt.ParseWithClaims(tokenStr, claims, func(token *jwt.Token) (interface{}, error) {
		if cfg, ok := core.GetTenantConfig(ctx); ok {
			return GetJWTKey(cfg), nil
		} else {
			return nil, core.AsErr(ErrInvalidTenant)
		}
	}, jwt.WithValidMethods([]string{"HS256"}))

	if err != nil {
		return nil, core.AsErr(core.ErrUser, err)
	}

	if !tkn.Valid {
		return nil, core.AsErr(ErrAuthentication)
	}

	return claims, nil
}
