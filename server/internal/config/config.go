// Package config loads server configuration from the environment.
package config

import (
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
}

const (
	defaultAddr            = ":8080"
	defaultShutdownTimeout = 10 * time.Second
)

// FromEnv reads configuration from environment variables and applies defaults
// for anything that is unset.
//
//   - FIELDSYNC_ADDR: listen address (default ":8080")
//   - FIELDSYNC_SHUTDOWN_TIMEOUT: Go duration, e.g. "15s" (default "10s")
func FromEnv() (Config, error) {
	cfg := Config{
		Addr:            defaultAddr,
		ShutdownTimeout: defaultShutdownTimeout,
	}

	if v := os.Getenv("FIELDSYNC_ADDR"); v != "" {
		cfg.Addr = v
	}

	if v := os.Getenv("FIELDSYNC_SHUTDOWN_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("parse FIELDSYNC_SHUTDOWN_TIMEOUT: %w", err)
		}
		if d <= 0 {
			return Config{}, fmt.Errorf("FIELDSYNC_SHUTDOWN_TIMEOUT must be positive, got %s", d)
		}
		cfg.ShutdownTimeout = d
	}

	return cfg, nil
}
