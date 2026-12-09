package thesvcs

import "time"

const (
	authCookieName  = "auth_token"
	adminCookieName = "admin_token"
	selfCookieName  = "sc_token"

	headerSessionTTL     = "X-Session-TTL"
	headerExposeHeaders  = "Access-Control-Expose-Headers"
	headerLocale         = "X-Locale"
	headerAcceptLanguage = "Accept-Language"

	ginKeyClaims = "claims"
	ginKeyUserID = "userId"

	errCodePasswordExpired = "PASSWORD_EXPIRED"

	sessionTTL           = 15 * time.Minute
	sessionTTLSeconds    = 900
	sessionTTLSecondsStr = "900"
	sessionRenewWindow   = 5 * time.Minute
)
