package auth_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/sunh3997-eng/mcp-gateway/internal/auth"
	"github.com/sunh3997-eng/mcp-gateway/internal/config"
)

const testSecret = "test-secret-key-that-is-long-enough"

func makeToken(t *testing.T, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString([]byte(testSecret))
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return signed
}

func TestAuth_ValidToken_PassesThrough(t *testing.T) {
	mw := auth.New(config.AuthConfig{JWTSecret: testSecret})

	token := makeToken(t, jwt.MapClaims{
		"sub": "alice",
		"exp": time.Now().Add(time.Hour).Unix(),
	})

	var capturedUserID string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid, ok := auth.UserIDFromContext(r.Context())
		if !ok {
			t.Error("expected user_id in context")
		}
		capturedUserID = uid
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPost, "/mcp/test", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()

	mw.Handler(next).ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
	if capturedUserID != "alice" {
		t.Errorf("expected user_id=alice, got %q", capturedUserID)
	}
}

func TestAuth_ExpiredToken_Returns401(t *testing.T) {
	mw := auth.New(config.AuthConfig{JWTSecret: testSecret})

	token := makeToken(t, jwt.MapClaims{
		"sub": "bob",
		"exp": time.Now().Add(-time.Hour).Unix(), // already expired
	})

	req := httptest.NewRequest(http.MethodPost, "/mcp/test", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()

	called := false
	mw.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	})).ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
	if called {
		t.Error("next handler must not be called on expired token")
	}
}

func TestAuth_MissingHeader_Returns401(t *testing.T) {
	mw := auth.New(config.AuthConfig{JWTSecret: testSecret})

	req := httptest.NewRequest(http.MethodPost, "/mcp/test", nil)
	w := httptest.NewRecorder()

	mw.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("next handler must not be called with no Authorization header")
	})).ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

func TestAuth_TierClaim_PresentInContext(t *testing.T) {
	mw := auth.New(config.AuthConfig{JWTSecret: testSecret})

	token := makeToken(t, jwt.MapClaims{
		"sub":  "carol",
		"tier": "pro",
		"exp":  time.Now().Add(time.Hour).Unix(),
	})

	var tier string
	req := httptest.NewRequest(http.MethodPost, "/mcp/test", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()

	mw.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tier = auth.TierFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(w, req)

	if tier != "pro" {
		t.Errorf("expected tier=pro, got %q", tier)
	}
}

func TestAuth_SkipAuth_SetsAnonymous(t *testing.T) {
	mw := auth.New(config.AuthConfig{SkipAuth: true})

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	w := httptest.NewRecorder()

	var uid string
	mw.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid, _ = auth.UserIDFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(w, req)

	if uid != "anonymous" {
		t.Errorf("expected anonymous, got %q", uid)
	}
}
