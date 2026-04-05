package ratelimit_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sunh3997-eng/mcp-gateway/internal/auth"
	"github.com/sunh3997-eng/mcp-gateway/internal/config"
	"github.com/sunh3997-eng/mcp-gateway/internal/ratelimit"
)

// newInMemoryLimiter creates a Limiter that always uses the in-memory backend
// by pointing Redis at an address that will never be reachable.
func newInMemoryLimiter(limit int) *ratelimit.Limiter {
	return ratelimit.New(
		config.RedisConfig{Addr: "127.0.0.1:1"}, // unreachable → in-memory fallback
		config.RateLimitConfig{DefaultDailyLimit: limit},
	)
}

func TestLimiter_AllowsUpToLimit(t *testing.T) {
	const limit = 3
	l := newInMemoryLimiter(limit)

	for i := 0; i < limit; i++ {
		req := requestWithUser("user1")
		w := httptest.NewRecorder()
		called := false
		l.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		})).ServeHTTP(w, req)
		if !called {
			t.Fatalf("call %d/%d: handler should have been called", i+1, limit)
		}
		if w.Code != http.StatusOK {
			t.Fatalf("call %d/%d: expected 200, got %d", i+1, limit, w.Code)
		}
	}
}

func TestLimiter_BlocksAfterLimit(t *testing.T) {
	const limit = 2
	l := newInMemoryLimiter(limit)

	// Exhaust the quota.
	for i := 0; i < limit; i++ {
		w := httptest.NewRecorder()
		l.Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})).ServeHTTP(w, requestWithUser("user2"))
	}

	// Next call must be rejected.
	w := httptest.NewRecorder()
	called := false
	l.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	})).ServeHTTP(w, requestWithUser("user2"))

	if called {
		t.Error("handler must not be called after quota is exhausted")
	}
	if w.Code != http.StatusTooManyRequests {
		t.Errorf("expected 429, got %d", w.Code)
	}
}

func TestLimiter_DifferentUsersAreIsolated(t *testing.T) {
	const limit = 1
	l := newInMemoryLimiter(limit)

	// user3 exhausts their quota.
	w1 := httptest.NewRecorder()
	l.Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(w1, requestWithUser("user3"))

	if w1.Code != http.StatusOK {
		t.Fatalf("first call for user3 should succeed, got %d", w1.Code)
	}

	// user4 should still be allowed.
	w2 := httptest.NewRecorder()
	called := false
	l.Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(w2, requestWithUser("user4"))

	if !called {
		t.Error("user4 should not be blocked by user3's quota")
	}
}

// requestWithUser builds an http.Request whose context carries a user ID.
func requestWithUser(userID string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/mcp/test", nil)
	ctx := auth.WithUserID(req.Context(), userID)
	return req.WithContext(context.WithValue(ctx, struct{}{}, nil))
}
