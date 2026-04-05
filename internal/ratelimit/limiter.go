// Package ratelimit provides a per-user token-bucket rate limiter backed by
// Redis with an automatic in-memory fallback.
package ratelimit

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/sunh3997-eng/mcp-gateway/internal/auth"
	"github.com/sunh3997-eng/mcp-gateway/internal/config"
)

// Limiter enforces per-user daily call quotas.
type Limiter struct {
	cfg      config.RateLimitConfig
	rdb      *redis.Client
	useRedis bool
	mem      *memStore
}

// New creates a Limiter.  It probes Redis; on failure it falls back to
// in-memory state (suitable for single-instance deployments).
func New(redisCfg config.RedisConfig, rateCfg config.RateLimitConfig) *Limiter {
	l := &Limiter{
		cfg: rateCfg,
		mem: newMemStore(),
	}

	rdb := redis.NewClient(&redis.Options{
		Addr:     redisCfg.Addr,
		Password: redisCfg.Password,
		DB:       redisCfg.DB,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := rdb.Ping(ctx).Err(); err != nil {
		slog.Warn("ratelimit: Redis unavailable, using in-memory fallback", "error", err)
		l.useRedis = false
	} else {
		slog.Info("ratelimit: Redis connected", "addr", redisCfg.Addr)
		l.rdb = rdb
		l.useRedis = true
	}
	return l
}

// Handler is chi-compatible middleware that enforces the rate limit.
func (l *Limiter) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID, ok := auth.UserIDFromContext(r.Context())
		if !ok || userID == "" {
			userID = r.RemoteAddr
		}

		tier := auth.TierFromContext(r.Context())
		limit := l.limitForTier(tier)

		allowed, remaining, err := l.allow(r.Context(), userID, limit)
		if err != nil {
			slog.Error("ratelimit: check failed, failing open", "error", err)
			next.ServeHTTP(w, r)
			return
		}

		w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
		w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))

		if !allowed {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", secondsUntilMidnightUTC())
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprintf(w, `{"jsonrpc":"2.0","error":{"code":-32029,"message":"daily rate limit exceeded"}}`)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (l *Limiter) limitForTier(tier string) int {
	if tier != "" {
		if v, ok := l.cfg.Tiers[tier]; ok {
			return v
		}
	}
	return l.cfg.DefaultDailyLimit
}

// allow returns (permitted, remaining, error).
func (l *Limiter) allow(ctx context.Context, userID string, limit int) (bool, int, error) {
	if l.useRedis {
		return l.allowRedis(ctx, userID, limit)
	}
	return l.mem.allow(userID, limit)
}

// allowRedis uses a fixed-window daily counter in Redis.
func (l *Limiter) allowRedis(ctx context.Context, userID string, limit int) (bool, int, error) {
	key := fmt.Sprintf("rl:%s:%s", userID, today())
	ttl := secondsUntilMidnight()

	// Lua script: increment counter, set TTL on first write, return new count.
	const luaScript = `
		local count = redis.call('INCR', KEYS[1])
		if count == 1 then
			redis.call('EXPIRE', KEYS[1], ARGV[1])
		end
		return count
	`
	res, err := l.rdb.Eval(ctx, luaScript, []string{key}, ttl).Int()
	if err != nil {
		return false, 0, fmt.Errorf("redis eval: %w", err)
	}

	remaining := limit - res
	if remaining < 0 {
		remaining = 0
	}
	return res <= limit, remaining, nil
}

// today returns the UTC date string used as part of the Redis key.
func today() string {
	return time.Now().UTC().Format("2006-01-02")
}

// secondsUntilMidnight returns the number of seconds until 00:00 UTC.
func secondsUntilMidnight() int {
	now := time.Now().UTC()
	midnight := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
	return int(time.Until(midnight).Seconds())
}

func secondsUntilMidnightUTC() string {
	return strconv.Itoa(secondsUntilMidnight())
}

// ---------------------------------------------------------------------------
// In-memory fallback
// ---------------------------------------------------------------------------

type bucket struct {
	mu        sync.Mutex
	count     int
	resetTime time.Time
}

type memStore struct {
	mu      sync.RWMutex
	buckets map[string]*bucket
}

func newMemStore() *memStore {
	return &memStore{buckets: make(map[string]*bucket)}
}

func (s *memStore) allow(userID string, limit int) (bool, int, error) {
	s.mu.Lock()
	b, ok := s.buckets[userID]
	if !ok {
		b = &bucket{}
		s.buckets[userID] = b
	}
	s.mu.Unlock()

	b.mu.Lock()
	defer b.mu.Unlock()

	now := time.Now().UTC()
	midnight := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)

	if now.After(b.resetTime) {
		b.count = 0
		b.resetTime = midnight
	}

	b.count++
	remaining := limit - b.count
	if remaining < 0 {
		remaining = 0
	}
	return b.count <= limit, remaining, nil
}
