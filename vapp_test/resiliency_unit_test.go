package vapp_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
	"valluvapp/common"
	"valluvapp/core"
	"valluvapp/shared"
	"valluvapp/thesvcs"

	"github.com/gin-gonic/gin"
)

func TestRateLimiter_TokenBucketAndIsolation(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	rl := thesvcs.NewRateLimiterWithClock(func() time.Time { return now })

	apiUserPolicy := thesvcs.RateLimitPolicy{RPS: 2, Burst: 3}
	for i := 0; i < 3; i++ {
		allowed, rem, retryAfter := rl.Allow("u:demo:app:alice", apiUserPolicy)
		if !allowed || rem != 2-i || retryAfter != 0 {
			t.Fatalf("call %d for alice: got allowed=%v rem=%d retry=%v, want true/%d/0", i, allowed, rem, retryAfter, 2-i)
		}
	}

	// Exhausted alice must be rejected while bob in the same tenant remains unaffected.
	if allowed, _, retryAfter := rl.Allow("u:demo:app:alice", apiUserPolicy); allowed || retryAfter <= 0 {
		t.Fatalf("expected alice 4th request to be rejected with retryAfter > 0, got allowed=%v retry=%v", allowed, retryAfter)
	}
	if allowed, rem, _ := rl.Allow("u:demo:app:bob", apiUserPolicy); !allowed || rem != 2 {
		t.Fatalf("expected bob in same tenant to remain isolated, got allowed=%v rem=%d", allowed, rem)
	}

	// Advance clock 1 second at 2 RPS -> 2 tokens refilled for alice.
	now = now.Add(1 * time.Second)
	for i := 0; i < 2; i++ {
		if allowed, _, _ := rl.Allow("u:demo:app:alice", apiUserPolicy); !allowed {
			t.Fatalf("expected refilled token %d for alice to succeed", i)
		}
	}
	if allowed, _, _ := rl.Allow("u:demo:app:alice", apiUserPolicy); allowed {
		t.Fatal("expected alice to be rate limited again after consuming refilled tokens")
	}

	// LR tier and Auth tier key isolation + disabled policy check.
	lrPolicy := thesvcs.RateLimitPolicy{RPS: 1, Burst: 1}
	if allowed, _, _ := rl.Allow("lr:t:demo", lrPolicy); !allowed {
		t.Fatal("expected first LR token to pass")
	}
	if allowed, _, _ := rl.Allow("lr:t:demo", lrPolicy); allowed {
		t.Fatal("expected second LR burst to fail")
	}
	if allowed, _, _ := rl.Allow("auth:ip:demo:10.0.0.1", lrPolicy); !allowed {
		t.Fatal("expected auth bucket for 10.0.0.1 to pass")
	}
	if allowed, _, _ := rl.Allow("auth:ip:demo:10.0.0.2", lrPolicy); !allowed {
		t.Fatal("expected auth bucket for 10.0.0.2 to remain isolated")
	}
	if allowed, _, _ := rl.Allow("u:demo:app:alice", thesvcs.RateLimitPolicy{RPS: 0, Burst: 0}); !allowed {
		t.Fatal("expected non-positive policy to disable enforcement")
	}
}

func TestRateLimiter_MiddlewareHTTP429AndHealthExempt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevRL := thesvcs.GetDefaultRateLimiter()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	testRL := thesvcs.NewRateLimiterWithClock(func() time.Time { return now })
	thesvcs.SetDefaultRateLimiter(testRL)
	defer thesvcs.SetDefaultRateLimiter(prevRL)

	// 1. Authenticated API tier keys on user identity, NOT client IP.
	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := core.WithTenantConfig(c.Request.Context(), core.TenantConfig{
			Mnemonic: "demo",
			RateLimit: &core.RateLimitConfig{
				RequestsPerSecond:     100,
				Burst:                 100,
				UserRequestsPerSecond: 1,
				UserBurst:             2,
				AuthRPS:               1,
				AuthBurst:             2,
				AuthTenantRPS:         50,
				AuthTenantBurst:       50,
			},
		})
		if uid := c.GetHeader("X-Test-User"); uid != "" {
			ctx = core.WithUserId(ctx, uid)
			ctx = core.WithAuthChannel(ctx, core.ChannelApp)
		}
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	r.GET("/api/:mnemonic/s/test", thesvcs.RateLimitMiddleware(thesvcs.RateTierAPI), func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})
	r.POST("/api/:mnemonic/creds", thesvcs.RateLimitMiddleware(thesvcs.RateTierAuth), func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	// Alice makes 2 requests from different IPs -> both consume the SAME identity bucket; 3rd is 429 even from a new IP.
	for i, ip := range []string{"198.51.100.10:1234", "198.51.100.11:1234", "198.51.100.12:1234"} {
		req := httptest.NewRequest(http.MethodGet, "/api/demo/s/test", nil)
		req.Header.Set("X-Test-User", "alice")
		req.RemoteAddr = ip
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if i < 2 {
			if rec.Code != http.StatusOK {
				t.Fatalf("alice request %d expected 200, got %d", i+1, rec.Code)
			}
		} else {
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("alice request 3 (different IP) expected 429, got %d", rec.Code)
			}
			if rec.Header().Get("Retry-After") == "" || rec.Header().Get("X-RateLimit-Remaining") != "0" {
				t.Fatalf("expected Retry-After and X-RateLimit-Remaining=0 headers, got Retry-After=%q Rem=%q",
					rec.Header().Get("Retry-After"), rec.Header().Get("X-RateLimit-Remaining"))
			}
		}
	}

	// Bob sharing the exact same IP as Alice's blocked request still succeeds because API tier keys on user identity.
	bobReq := httptest.NewRequest(http.MethodGet, "/api/demo/s/test", nil)
	bobReq.Header.Set("X-Test-User", "bob")
	bobReq.RemoteAddr = "198.51.100.12:1234"
	bobRec := httptest.NewRecorder()
	r.ServeHTTP(bobRec, bobReq)
	if bobRec.Code != http.StatusOK {
		t.Fatalf("bob on shared IP expected 200, got %d", bobRec.Code)
	}

	// 2. Auth tier keys on (mnemonic, ClientIP).
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/demo/creds", nil)
		req.RemoteAddr = "203.0.113.5:5555"
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if i < 2 && rec.Code != http.StatusOK {
			t.Fatalf("auth request %d expected 200, got %d", i+1, rec.Code)
		}
		if i == 2 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("auth request 3 expected 429, got %d", rec.Code)
		}
	}
	otherIPAuth := httptest.NewRequest(http.MethodPost, "/api/demo/creds", nil)
	otherIPAuth.RemoteAddr = "203.0.113.6:5555"
	otherIPRec := httptest.NewRecorder()
	r.ServeHTTP(otherIPRec, otherIPAuth)
	if otherIPRec.Code != http.StatusOK {
		t.Fatalf("auth from distinct IP expected 200, got %d", otherIPRec.Code)
	}

	// 3. /health must never be throttled across CreateServicesEngine, CreateAdminEngine, CreateSelfEngine.
	cfg := common.GinConfig{Port: "0", Mode: gin.TestMode, Recover: false, DefaultLocale: "en-US"}
	ten := core.TenantConfig{Mnemonic: "demo"}
	_, svcEng, _ := thesvcs.CreateEngine(t.Context(), cfg, ten)
	_, admEng, _ := thesvcs.CreateAdminEngine(t.Context(), cfg, ten)
	_, slfEng, _ := thesvcs.CreateSelfEngine(t.Context(), cfg, ten)

	for _, eng := range []*gin.Engine{svcEng, admEng, slfEng} {
		for i := 0; i < 25; i++ {
			rec := httptest.NewRecorder()
			eng.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("expected /health to stay unthrottled (200), got %d on iteration %d", rec.Code, i)
			}
		}
	}
}

func TestHookCircuitBreaker_StateTransitions(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	cb := shared.NewHookCircuitBreakerWithClock(3, 15*time.Second, func() time.Time { return now })

	// 2 failures stay closed.
	for i := 0; i < 2; i++ {
		if ok, _ := cb.Allow(); !ok {
			t.Fatalf("expected circuit closed before threshold (step %d)", i)
		}
		cb.RecordFailure()
	}
	if ok, _ := cb.Allow(); !ok {
		t.Fatal("expected circuit still closed on 3rd attempt before 3rd failure")
	}

	// 3rd failure opens circuit for 15s.
	cb.RecordFailure()
	if ok, retryIn := cb.Allow(); ok || retryIn != 15*time.Second {
		t.Fatalf("expected circuit open for 15s, got ok=%v retryIn=%v", ok, retryIn)
	}

	// Halfway through cooldown: still open.
	now = now.Add(10 * time.Second)
	if ok, retryIn := cb.Allow(); ok || retryIn != 5*time.Second {
		t.Fatalf("expected circuit open with 5s left, got ok=%v retryIn=%v", ok, retryIn)
	}

	// After cooldown: exactly one half-open probe allowed; concurrent caller fast-fails.
	now = now.Add(5 * time.Second)
	if ok, _ := cb.Allow(); !ok {
		t.Fatal("expected half-open probe to be allowed after cooldown")
	}
	if ok, _ := cb.Allow(); ok {
		t.Fatal("expected concurrent caller during half-open probe to fast-fail")
	}

	// Failed probe immediately re-opens circuit for another 15s.
	cb.RecordFailure()
	if ok, retryIn := cb.Allow(); ok || retryIn != 15*time.Second {
		t.Fatalf("expected failed half-open probe to re-open for 15s, got ok=%v retryIn=%v", ok, retryIn)
	}

	// After cooldown again, successful probe closes circuit and resets failure counter.
	now = now.Add(15 * time.Second)
	if ok, _ := cb.Allow(); !ok {
		t.Fatal("expected second half-open probe to be allowed")
	}
	cb.RecordSuccess()
	for i := 0; i < 2; i++ {
		if ok, _ := cb.Allow(); !ok {
			t.Fatalf("expected circuit closed after recovery (step %d)", i)
		}
		cb.RecordFailure()
	}
	if ok, _ := cb.Allow(); !ok {
		t.Fatal("expected failure counter reset so 2 new failures do not open threshold=3")
	}

	// Trip again and verify Reset() clears open state immediately (hot-reload recovery).
	cb.RecordFailure()
	if ok, _ := cb.Allow(); ok {
		t.Fatal("expected circuit open before Reset")
	}
	cb.Reset()
	if ok, _ := cb.Allow(); !ok {
		t.Fatal("expected Reset() to close circuit immediately")
	}
}
