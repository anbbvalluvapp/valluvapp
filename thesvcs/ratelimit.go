package thesvcs

import (
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// RateLimitTier identifies which quota class applies to a route group.
type RateLimitTier string

const (
	RateTierAPI         RateLimitTier = "api"
	RateTierLongRunning RateLimitTier = "lr"
	RateTierAuth        RateLimitTier = "auth"
)

// RateLimitPolicy defines a token-bucket rate limit (sustained RPS and burst capacity).
// Non-positive RPS or Burst disables enforcement for that policy.
type RateLimitPolicy struct {
	RPS   float64
	Burst int
}

// RateLimiter enforces in-memory per-key token-bucket rate limits.
type RateLimiter struct {
	mu        sync.Mutex
	buckets   map[string]*tokenBucket
	lastSweep time.Time
	nowFn     func() time.Time
}

// NewRateLimiter constructs a RateLimiter using time.Now.
func NewRateLimiter() *RateLimiter {
	return NewRateLimiterWithClock(nil)
}

// NewRateLimiterWithClock constructs a RateLimiter using a custom clock (useful in tests).
func NewRateLimiterWithClock(nowFn func() time.Time) *RateLimiter {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &RateLimiter{
		buckets: make(map[string]*tokenBucket),
		nowFn:   nowFn,
	}
}

// Allow attempts to consume one token for key under policy.
func (rl *RateLimiter) Allow(key string, policy RateLimitPolicy) (allowed bool, remaining int, retryAfter time.Duration) {
	return rl.allow(key, policy)
}

// Reset clears all tracked buckets (primarily for test isolation).
func (rl *RateLimiter) Reset() {
	rl.reset()
}

// SetDefaultRateLimiter swaps the package-level RateLimiter used by RateLimitMiddleware.
func SetDefaultRateLimiter(rl *RateLimiter) {
	defaultLimiterMu.Lock()
	defer defaultLimiterMu.Unlock()
	if rl == nil {
		defaultLimiter = NewRateLimiter()
		return
	}
	defaultLimiter = rl
}

// GetDefaultRateLimiter returns the active package-level RateLimiter.
func GetDefaultRateLimiter() *RateLimiter {
	defaultLimiterMu.RLock()
	defer defaultLimiterMu.RUnlock()
	return defaultLimiter
}

// RateLimitMiddleware returns a Gin middleware enforcing tenant/principal/auth quotas for tier.
// Exposed for centralized vapp_test verification.
func RateLimitMiddleware(tier RateLimitTier) gin.HandlerFunc {
	return rateLimitMiddleware(tier)
}
