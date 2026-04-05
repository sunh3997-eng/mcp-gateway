// Package auth provides OAuth2/JWT authentication middleware.
package auth

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	"github.com/sunh3997-eng/mcp-gateway/internal/config"
)

type contextKey string

const (
	contextKeyUserID contextKey = "user_id"
	contextKeyTier   contextKey = "tier"
)

// WithUserID returns a new context with userID attached.
func WithUserID(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, contextKeyUserID, userID)
}

// UserIDFromContext extracts the user ID set by the auth middleware.
func UserIDFromContext(ctx context.Context) (string, bool) {
	v, ok := ctx.Value(contextKeyUserID).(string)
	return v, ok
}

// TierFromContext extracts the rate-limit tier set by the auth middleware.
func TierFromContext(ctx context.Context) string {
	v, _ := ctx.Value(contextKeyTier).(string)
	return v
}

// Middleware is the configured auth middleware.
type Middleware struct {
	cfg config.AuthConfig
}

// New creates a Middleware from the given config.
func New(cfg config.AuthConfig) *Middleware {
	return &Middleware{cfg: cfg}
}

// Handler wraps next, rejecting unauthenticated requests.
func (m *Middleware) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.cfg.SkipAuth {
			ctx := context.WithValue(r.Context(), contextKeyUserID, "anonymous")
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		token, err := extractBearer(r)
		if err != nil {
			writeUnauthorized(w, err.Error())
			return
		}

		userID, tier, err := m.validateToken(token)
		if err != nil {
			slog.Debug("auth: token validation failed", "error", err)
			writeUnauthorized(w, "invalid token")
			return
		}

		ctx := r.Context()
		ctx = context.WithValue(ctx, contextKeyUserID, userID)
		ctx = context.WithValue(ctx, contextKeyTier, tier)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// validateToken validates a JWT using HS256 (jwt_secret) and returns (subject, tier, error).
func (m *Middleware) validateToken(tokenStr string) (string, string, error) {
	if m.cfg.JWTSecret == "" {
		return "", "", fmt.Errorf("no jwt_secret configured")
	}

	keyFunc := func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return []byte(m.cfg.JWTSecret), nil
	}

	opts := []jwt.ParserOption{jwt.WithExpirationRequired()}
	if m.cfg.Issuer != "" {
		opts = append(opts, jwt.WithIssuer(m.cfg.Issuer))
	}
	if m.cfg.Audience != "" {
		opts = append(opts, jwt.WithAudience(m.cfg.Audience))
	}

	t, err := jwt.Parse(tokenStr, keyFunc, opts...)
	if err != nil {
		return "", "", err
	}

	claims, ok := t.Claims.(jwt.MapClaims)
	if !ok {
		return "", "", fmt.Errorf("invalid claims type")
	}

	sub, err := claims.GetSubject()
	if err != nil || sub == "" {
		return "", "", fmt.Errorf("missing sub claim")
	}

	tier, _ := claims["tier"].(string)
	return sub, tier, nil
}

func extractBearer(r *http.Request) (string, error) {
	hdr := r.Header.Get("Authorization")
	if hdr == "" {
		return "", fmt.Errorf("missing Authorization header")
	}
	parts := strings.SplitN(hdr, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") {
		return "", fmt.Errorf("Authorization header must be: Bearer <token>")
	}
	return strings.TrimSpace(parts[1]), nil
}

func writeUnauthorized(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	fmt.Fprintf(w, `{"jsonrpc":"2.0","error":{"code":-32001,"message":%q}}`, msg)
}
