// Package config loads server configuration from the environment.
package config

import (
	"errors"
	"fmt"
	"os"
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
}

const (
	defaultAddr            = ":8080"
	defaultShutdownTimeout = 10 * time.Second
	defaultMaxClockDrift   = 5 * time.Minute
)

// FromEnv reads configuration from environment variables and applies defaults
// for anything that is unset.
//
//   - FIELDSYNC_ADDR: listen address (default ":8080")
//   - FIELDSYNC_SHUTDOWN_TIMEOUT: Go duration, e.g. "15s" (default "10s")
//   - FIELDSYNC_DATABASE_URL: PostgreSQL connection string (required)
//   - FIELDSYNC_MAX_CLOCK_DRIFT: Go duration (default "5m")
func FromEnv() (Config, error) {
	cfg := Config{
		Addr:            defaultAddr,
		ShutdownTimeout: defaultShutdownTimeout,
		DatabaseURL:     os.Getenv("FIELDSYNC_DATABASE_URL"),
		MaxClockDrift:   defaultMaxClockDrift,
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
