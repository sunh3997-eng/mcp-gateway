package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Config is the top-level gateway configuration.
type Config struct {
	Server    ServerConfig     `yaml:"server"`
	Auth      AuthConfig       `yaml:"auth"`
	Redis     RedisConfig      `yaml:"redis"`
	SQLite    SQLiteConfig     `yaml:"sqlite"`
	Upstreams []UpstreamConfig `yaml:"upstreams"`
	RateLimit RateLimitConfig  `yaml:"rate_limit"`
}

// ServerConfig controls the HTTP server behaviour.
type ServerConfig struct {
	Port         int `yaml:"port"`
	ReadTimeout  int `yaml:"read_timeout_seconds"`
	WriteTimeout int `yaml:"write_timeout_seconds"`
}

// AuthConfig configures JWT / OIDC validation.
type AuthConfig struct {
	// JWTSecret is the HMAC-SHA256 signing key (HS256).
	JWTSecret string `yaml:"jwt_secret"`
	// JWKSEndpoint is the OIDC JWKS URL for RS256 validation.
	JWKSEndpoint string `yaml:"jwks_endpoint"`
	Issuer       string `yaml:"issuer"`
	Audience     string `yaml:"audience"`
	// SkipAuth disables authentication – for local development only.
	SkipAuth bool `yaml:"skip_auth"`
}

// RedisConfig holds Redis connection settings.
type RedisConfig struct {
	Addr     string `yaml:"addr"`
	Password string `yaml:"password"`
	DB       int    `yaml:"db"`
}

// SQLiteConfig holds the path to the SQLite database file.
type SQLiteConfig struct {
	Path string `yaml:"path"`
}

// UpstreamConfig describes a single upstream MCP server.
type UpstreamConfig struct {
	Name        string `yaml:"name"`
	URL         string `yaml:"url"`
	PathPrefix  string `yaml:"path_prefix"`
	StripPrefix bool   `yaml:"strip_prefix"`
	TimeoutSecs int    `yaml:"timeout_seconds"`
}

// RateLimitConfig defines per-user rate limits.
type RateLimitConfig struct {
	// DefaultDailyLimit is the daily call quota when no tier is matched.
	DefaultDailyLimit int `yaml:"default_daily_limit"`
	// Tiers maps a tier name (stored in the JWT "tier" claim) to its daily quota.
	Tiers map[string]int `yaml:"tiers"`
}

// Load reads and parses the YAML config at path, applying defaults.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	cfg.applyDefaults()
	return &cfg, nil
}

func (c *Config) applyDefaults() {
	if c.Server.Port == 0 {
		c.Server.Port = 8080
	}
	if c.Server.ReadTimeout == 0 {
		c.Server.ReadTimeout = 30
	}
	if c.Server.WriteTimeout == 0 {
		c.Server.WriteTimeout = 30
	}
	if c.SQLite.Path == "" {
		c.SQLite.Path = "data/gateway.db"
	}
	if c.Redis.Addr == "" {
		c.Redis.Addr = "localhost:6379"
	}
	if c.RateLimit.DefaultDailyLimit == 0 {
		c.RateLimit.DefaultDailyLimit = 500
	}
	for i := range c.Upstreams {
		if c.Upstreams[i].TimeoutSecs == 0 {
			c.Upstreams[i].TimeoutSecs = 30
		}
	}
}
