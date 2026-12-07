// Package config loads server configuration from the environment.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime settings for the server.
type Config struct {
	// Addr is the TCP address the HTTP server listens on.
	Addr string
	// ShutdownTimeout bounds how long a graceful shutdown may take.
	ShutdownTimeout time.Duration
	// DatabaseURL is the PostgreSQL connection string.
	DatabaseURL string
	// MaxClockDrift is how far ahead of the server's clock a pushed HLC may
	// be before the push is rejected.
	MaxClockDrift time.Duration
	// TokenKey signs device access tokens. Serving requires it; admin
	// commands do not.
	TokenKey []byte
	// TokenTTL is how long an access token is valid.
	TokenTTL time.Duration
	// TracingEnabled turns on OpenTelemetry tracing over OTLP/HTTP.
	TracingEnabled bool
	// AuthRatePerMinute limits enrollment and token requests per client
	// address and minute; 0 turns the limit off.
	AuthRatePerMinute int
	// TrustedProxies are the reverse proxies whose X-Forwarded-For header
	// gives the client address.
	TrustedProxies []netip.Prefix
}

// MinTokenKeyLen is the minimum length of the decoded token key, in bytes.
const MinTokenKeyLen = 32

// ErrNoTokenKey means FIELDSYNC_TOKEN_KEY is not set.
var ErrNoTokenKey = errors.New("FIELDSYNC_TOKEN_KEY must be set to a base64 key of at least 32 bytes, for example the output of `openssl rand -base64 32`")

const (
	defaultAddr            = ":8080"
	defaultShutdownTimeout = 10 * time.Second
	defaultMaxClockDrift   = 5 * time.Minute
	defaultTokenTTL        = 15 * time.Minute
	defaultAuthRate        = 60
)

// FromEnv reads configuration from environment variables and applies defaults
// for anything that is unset.
//
//   - FIELDSYNC_ADDR: listen address (default ":8080")
//   - FIELDSYNC_SHUTDOWN_TIMEOUT: Go duration, e.g. "15s" (default "10s")
//   - FIELDSYNC_DATABASE_URL: PostgreSQL connection string (required)
//   - FIELDSYNC_MAX_CLOCK_DRIFT: Go duration (default "5m")
//   - FIELDSYNC_TOKEN_KEY: base64 key of at least 32 bytes that signs access
//     tokens (required to serve; see ErrNoTokenKey)
//   - FIELDSYNC_TOKEN_TTL: Go duration (default "15m")
//   - FIELDSYNC_OTEL_ENABLED: "true" to export traces over OTLP/HTTP
//     (default "false"); the standard OTEL_* variables configure the exporter
//   - FIELDSYNC_AUTH_RATE: enrollment and token requests allowed per client
//     address and minute (default 60; 0 turns the limit off)
//   - FIELDSYNC_TRUSTED_PROXIES: comma-separated addresses or CIDR prefixes
//     of reverse proxies whose X-Forwarded-For header is believed (default
//     none)
func FromEnv() (Config, error) {
	cfg := Config{
		Addr:              defaultAddr,
		ShutdownTimeout:   defaultShutdownTimeout,
		DatabaseURL:       os.Getenv("FIELDSYNC_DATABASE_URL"),
		MaxClockDrift:     defaultMaxClockDrift,
		TokenTTL:          defaultTokenTTL,
		AuthRatePerMinute: defaultAuthRate,
	}

	if v := os.Getenv("FIELDSYNC_ADDR"); v != "" {
		cfg.Addr = v
	}
	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("FIELDSYNC_DATABASE_URL must be set")
	}

	var err error
	if cfg.ShutdownTimeout, err = positiveDuration("FIELDSYNC_SHUTDOWN_TIMEOUT", cfg.ShutdownTimeout); err != nil {
		return Config{}, err
	}
	if cfg.MaxClockDrift, err = positiveDuration("FIELDSYNC_MAX_CLOCK_DRIFT", cfg.MaxClockDrift); err != nil {
		return Config{}, err
	}
	if cfg.TokenTTL, err = positiveDuration("FIELDSYNC_TOKEN_TTL", cfg.TokenTTL); err != nil {
		return Config{}, err
	}
	if v := os.Getenv("FIELDSYNC_OTEL_ENABLED"); v != "" {
		if cfg.TracingEnabled, err = strconv.ParseBool(v); err != nil {
			return Config{}, fmt.Errorf("FIELDSYNC_OTEL_ENABLED must be true or false, got %q", v)
		}
	}
	if v := os.Getenv("FIELDSYNC_AUTH_RATE"); v != "" {
		rate, err := strconv.Atoi(v)
		if err != nil || rate < 0 {
			return Config{}, fmt.Errorf("FIELDSYNC_AUTH_RATE must be a whole number of requests per minute, 0 or more, got %q", v)
		}
		cfg.AuthRatePerMinute = rate
	}
	if cfg.TrustedProxies, err = prefixes("FIELDSYNC_TRUSTED_PROXIES"); err != nil {
		return Config{}, err
	}
	if v := os.Getenv("FIELDSYNC_TOKEN_KEY"); v != "" {
		key, err := base64.StdEncoding.DecodeString(v)
		if err != nil {
			return Config{}, fmt.Errorf("FIELDSYNC_TOKEN_KEY is not valid base64: %w", err)
		}
		if len(key) < MinTokenKeyLen {
			return Config{}, fmt.Errorf("FIELDSYNC_TOKEN_KEY must decode to at least %d bytes, got %d", MinTokenKeyLen, len(key))
		}
		cfg.TokenKey = key
	}
	return cfg, nil
}

// positiveDuration reads a positive Go duration from the environment, or
// returns def if the variable is unset.
func positiveDuration(name string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(name)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", name, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s must be positive, got %s", name, d)
	}
	return d, nil
}

// prefixes reads comma-separated IP addresses and CIDR prefixes from the
// environment. A bare address stands for itself (/32 or /128).
func prefixes(name string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, item := range strings.Split(os.Getenv(name), ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(item); err == nil {
			out = append(out, prefix.Masked())
			continue
		}
		addr, err := netip.ParseAddr(item)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not an IP address or CIDR prefix", name, item)
		}
		out = append(out, netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen()))
	}
	return out, nil
}
