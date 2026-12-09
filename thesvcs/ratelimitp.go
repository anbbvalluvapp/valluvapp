package thesvcs

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"valluvapp/common"
	"valluvapp/core"

	"github.com/gin-gonic/gin"
)

const (
	defaultRateLimitEnabled = true

	defaultAPIRPS          = 100.0
	defaultAPIBurst        = 200
	defaultAPIUserRPS      = 30.0
	defaultAPIUserBurst    = 60
	defaultLRRPS           = 10.0
	defaultLRBurst         = 20
	defaultLRUserRPS       = 3.0
	defaultLRUserBurst     = 6
	defaultAuthRPS         = 1.0
	defaultAuthBurst       = 20
	defaultAuthTenantRPS   = 20.0
	defaultAuthTenantBurst = 40

	rateBucketSweepThreshold = 1024
	rateBucketSweepInterval  = 5 * time.Minute
	rateBucketIdleTTL        = 10 * time.Minute
)

type tokenBucket struct {
	tokens float64
	last   time.Time
}

type rateLimitCheck struct {
	key    string
	policy RateLimitPolicy
}

type resolvedRatePolicies struct {
	enabled         bool
	apiTenant       RateLimitPolicy
	apiUser         RateLimitPolicy
	lrTenant        RateLimitPolicy
	lrUser          RateLimitPolicy
	authClient      RateLimitPolicy
	authTenantLimit RateLimitPolicy
}

var (
	defaultLimiterMu sync.RWMutex
	defaultLimiter   = NewRateLimiter()
)

func (rl *RateLimiter) now() time.Time {
	if rl != nil && rl.nowFn != nil {
		return rl.nowFn()
	}
	return time.Now()
}

func (rl *RateLimiter) allow(key string, policy RateLimitPolicy) (bool, int, time.Duration) {
	if rl == nil || policy.RPS <= 0 || policy.Burst <= 0 {
		return true, 0, 0
	}

	now := rl.now()

	rl.mu.Lock()
	defer rl.mu.Unlock()

	if len(rl.buckets) > rateBucketSweepThreshold && (rl.lastSweep.IsZero() || now.Sub(rl.lastSweep) >= rateBucketSweepInterval) {
		for k, b := range rl.buckets {
			if now.Sub(b.last) > rateBucketIdleTTL {
				delete(rl.buckets, k)
			}
		}
		rl.lastSweep = now
	}

	b, exists := rl.buckets[key]
	if !exists {
		b = &tokenBucket{
			tokens: float64(policy.Burst),
			last:   now,
		}
		rl.buckets[key] = b
	} else {
		elapsed := now.Sub(b.last).Seconds()
		if elapsed > 0 {
			b.tokens = math.Min(float64(policy.Burst), b.tokens+elapsed*policy.RPS)
			b.last = now
		}
	}

	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		return true, int(math.Floor(b.tokens)), 0
	}

	deficit := 1.0 - b.tokens
	retrySeconds := deficit / policy.RPS
	retryAfter := time.Duration(math.Ceil(retrySeconds * float64(time.Second)))
	if retryAfter < time.Millisecond {
		retryAfter = time.Millisecond
	}
	return false, 0, retryAfter
}

func (rl *RateLimiter) reset() {
	if rl == nil {
		return
	}
	rl.mu.Lock()
	rl.buckets = make(map[string]*tokenBucket)
	rl.lastSweep = time.Time{}
	rl.mu.Unlock()
}

func envFloat(key string, fallback float64) float64 {
	raw := core.GetEnv(key, "")
	if raw == "" {
		return fallback
	}
	val, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fallback
	}
	return val
}

func envInt(key string, fallback int) int {
	raw := core.GetEnv(key, "")
	if raw == "" {
		return fallback
	}
	val, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return val
}

func resolveRatePoliciesForRequest(c *gin.Context) resolvedRatePolicies {
	p := resolvedRatePolicies{
		enabled: core.GetEnvAsBool("VAPP_RATE_LIMIT_ENABLED", defaultRateLimitEnabled),
		apiTenant: RateLimitPolicy{
			RPS:   envFloat("VAPP_RATE_LIMIT_RPS", defaultAPIRPS),
			Burst: envInt("VAPP_RATE_LIMIT_BURST", defaultAPIBurst),
		},
		apiUser: RateLimitPolicy{
			RPS:   envFloat("VAPP_RATE_LIMIT_USER_RPS", defaultAPIUserRPS),
			Burst: envInt("VAPP_RATE_LIMIT_USER_BURST", defaultAPIUserBurst),
		},
		lrTenant: RateLimitPolicy{
			RPS:   envFloat("VAPP_RATE_LIMIT_LR_RPS", defaultLRRPS),
			Burst: envInt("VAPP_RATE_LIMIT_LR_BURST", defaultLRBurst),
		},
		lrUser: RateLimitPolicy{
			RPS:   envFloat("VAPP_RATE_LIMIT_LR_USER_RPS", defaultLRUserRPS),
			Burst: envInt("VAPP_RATE_LIMIT_LR_USER_BURST", defaultLRUserBurst),
		},
		authClient: RateLimitPolicy{
			RPS:   envFloat("VAPP_RATE_LIMIT_AUTH_RPS", defaultAuthRPS),
			Burst: envInt("VAPP_RATE_LIMIT_AUTH_BURST", defaultAuthBurst),
		},
		authTenantLimit: RateLimitPolicy{
			RPS:   envFloat("VAPP_RATE_LIMIT_AUTH_TENANT_RPS", defaultAuthTenantRPS),
			Burst: envInt("VAPP_RATE_LIMIT_AUTH_TENANT_BURST", defaultAuthTenantBurst),
		},
	}

	if cfg, ok := core.GetTenantConfig(c.Request.Context()); ok && cfg.RateLimit != nil {
		tc := cfg.RateLimit
		if tc.Enabled != nil {
			p.enabled = *tc.Enabled
		}
		if tc.RequestsPerSecond > 0 {
			p.apiTenant.RPS = tc.RequestsPerSecond
		}
		if tc.Burst > 0 {
			p.apiTenant.Burst = tc.Burst
		}
		if tc.UserRequestsPerSecond > 0 {
			p.apiUser.RPS = tc.UserRequestsPerSecond
		}
		if tc.UserBurst > 0 {
			p.apiUser.Burst = tc.UserBurst
		}
		if tc.LongRunningRPS > 0 {
			p.lrTenant.RPS = tc.LongRunningRPS
		}
		if tc.LongRunningBurst > 0 {
			p.lrTenant.Burst = tc.LongRunningBurst
		}
		if tc.LongRunningUserRPS > 0 {
			p.lrUser.RPS = tc.LongRunningUserRPS
		}
		if tc.LongRunningUserBurst > 0 {
			p.lrUser.Burst = tc.LongRunningUserBurst
		}
		if tc.AuthRPS > 0 {
			p.authClient.RPS = tc.AuthRPS
		}
		if tc.AuthBurst > 0 {
			p.authClient.Burst = tc.AuthBurst
		}
		if tc.AuthTenantRPS > 0 {
			p.authTenantLimit.RPS = tc.AuthTenantRPS
		}
		if tc.AuthTenantBurst > 0 {
			p.authTenantLimit.Burst = tc.AuthTenantBurst
		}
	}

	return p
}

func resolvePrincipalRateKey(c *gin.Context) string {
	if claimsVal, exists := c.Get(ginKeyClaims); exists {
		if claims, ok := claimsVal.(*common.Claims); ok && claims != nil {
			realm := strings.ToLower(strings.TrimSpace(claims.Realm))
			if realm == "" {
				realm = core.REALM_APP
			}
			uid := strings.ToLower(strings.TrimSpace(claims.UserId))
			if uid != "" {
				return realm + ":" + uid
			}
		}
	}
	if uid, ok := core.GetUserId(c.Request.Context()); ok {
		if cleanUID := strings.ToLower(strings.TrimSpace(uid)); cleanUID != "" {
			channel := string(core.ChannelApp)
			if ch, chOk := core.GetAuthChannel(c.Request.Context()); chOk {
				channel = string(ch)
			}
			return strings.ToLower(channel) + ":" + cleanUID
		}
	}
	return "anon:" + c.ClientIP()
}

func buildRateChecks(c *gin.Context, tier RateLimitTier, p resolvedRatePolicies) []rateLimitCheck {
	mnemonic := strings.ToLower(strings.TrimSpace(c.Param(core.MNEMONIC)))
	if mnemonic == "" {
		mnemonic = "_global"
	}

	switch tier {
	case RateTierAuth:
		return []rateLimitCheck{
			{key: "auth:t:" + mnemonic, policy: p.authTenantLimit},
			{key: "auth:ip:" + mnemonic + ":" + c.ClientIP(), policy: p.authClient},
		}
	case RateTierLongRunning:
		principal := resolvePrincipalRateKey(c)
		return []rateLimitCheck{
			{key: "lr:t:" + mnemonic, policy: p.lrTenant},
			{key: "lr:u:" + mnemonic + ":" + principal, policy: p.lrUser},
		}
	default:
		principal := resolvePrincipalRateKey(c)
		return []rateLimitCheck{
			{key: "t:" + mnemonic, policy: p.apiTenant},
			{key: "u:" + mnemonic + ":" + principal, policy: p.apiUser},
		}
	}
}

func rateLimitMiddleware(tier RateLimitTier) gin.HandlerFunc {
	return func(c *gin.Context) {
		policies := resolveRatePoliciesForRequest(c)
		if !policies.enabled {
			c.Next()
			return
		}

		rl := GetDefaultRateLimiter()
		if rl == nil {
			c.Next()
			return
		}

		checks := buildRateChecks(c, tier, policies)
		hasHeader := false
		minLimit := 0
		minRemaining := 0

		for _, chk := range checks {
			if chk.policy.RPS <= 0 || chk.policy.Burst <= 0 {
				continue
			}
			allowed, remaining, retryAfter := rl.allow(chk.key, chk.policy)
			if !allowed {
				retrySec := int(math.Ceil(retryAfter.Seconds()))
				if retrySec < 1 {
					retrySec = 1
				}
				c.Header("Retry-After", strconv.Itoa(retrySec))
				c.Header("X-RateLimit-Limit", strconv.Itoa(chk.policy.Burst))
				c.Header("X-RateLimit-Remaining", "0")
				c.JSON(http.StatusTooManyRequests, asErrorH("Rate limit exceeded; please retry shortly"))
				c.Abort()
				return
			}
			if !hasHeader || remaining < minRemaining {
				hasHeader = true
				minLimit = chk.policy.Burst
				minRemaining = remaining
			}
		}

		if hasHeader {
			c.Header("X-RateLimit-Limit", strconv.Itoa(minLimit))
			c.Header("X-RateLimit-Remaining", strconv.Itoa(minRemaining))
		}
		c.Next()
	}
}
