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
	Mnemonic  string `json:"mnemonic"`
	UserId    string `json:"userId"`
	UserName  string `json:"userName"`
	SessionId string `json:"sid,omitempty"`
	jwt.RegisteredClaims
}

func GenerateToken(ctx context.Context, userId, userName string, duration time.Duration, sessionID ...string) (val string, cerr core.Err) {
	expirationTime := time.Now().Add(duration)
	mnemonic, mok := core.GetTenantMnemonic(ctx)
	cfg, cok := core.GetTenantConfig(ctx)
	if !mok || !cok {
		return val, core.AsErr(ErrAuthentication, "mnemonic or config")
	}
	sid := ""
	if len(sessionID) > 0 {
		sid = strings.TrimSpace(sessionID[0])
	}
	if sid == "" {
		sid = fmt.Sprintf("%s_%d", strings.TrimSpace(userId), time.Now().UTC().UnixNano())
	}
	claims := &Claims{
		Mnemonic:  mnemonic,
		UserId:    userId,
		UserName:  userName,
		SessionId: sid,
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
