package config

import (
	"testing"
	"time"
)

func TestFromEnvDefaults(t *testing.T) {
	t.Setenv("FIELDSYNC_DATABASE_URL", "postgres://localhost/fieldsync")
	t.Setenv("FIELDSYNC_ADDR", "")
	t.Setenv("FIELDSYNC_SHUTDOWN_TIMEOUT", "")

	cfg, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv() error = %v", err)
	}
	if cfg.Addr != defaultAddr {
		t.Errorf("Addr = %q, want %q", cfg.Addr, defaultAddr)
	}
	if cfg.ShutdownTimeout != defaultShutdownTimeout {
		t.Errorf("ShutdownTimeout = %s, want %s", cfg.ShutdownTimeout, defaultShutdownTimeout)
	}
}

func TestFromEnvOverrides(t *testing.T) {
	t.Setenv("FIELDSYNC_DATABASE_URL", "postgres://localhost/fieldsync")
	t.Setenv("FIELDSYNC_ADDR", "127.0.0.1:9000")
	t.Setenv("FIELDSYNC_SHUTDOWN_TIMEOUT", "3s")

	cfg, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv() error = %v", err)
	}
	if cfg.Addr != "127.0.0.1:9000" {
		t.Errorf("Addr = %q, want %q", cfg.Addr, "127.0.0.1:9000")
	}
	if cfg.ShutdownTimeout != 3*time.Second {
		t.Errorf("ShutdownTimeout = %s, want 3s", cfg.ShutdownTimeout)
	}
}

func TestFromEnvRejectsInvalidShutdownTimeout(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{name: "not a duration", value: "soon"},
		{name: "zero", value: "0s"},
		{name: "negative", value: "-1s"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("FIELDSYNC_DATABASE_URL", "postgres://localhost/fieldsync")
			t.Setenv("FIELDSYNC_SHUTDOWN_TIMEOUT", tt.value)

			if _, err := FromEnv(); err == nil {
				t.Fatalf("FromEnv() with %q: expected an error", tt.value)
			}
		})
	}
}

func TestFromEnvRequiresDatabaseURL(t *testing.T) {
	t.Setenv("FIELDSYNC_DATABASE_URL", "")
	if _, err := FromEnv(); err == nil {
		t.Fatal("FromEnv() without FIELDSYNC_DATABASE_URL: expected an error")
	}
}

func TestFromEnvDatabaseAndDrift(t *testing.T) {
	t.Setenv("FIELDSYNC_DATABASE_URL", "postgres://db.internal/fieldsync")
	t.Setenv("FIELDSYNC_MAX_CLOCK_DRIFT", "")

	cfg, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv() error = %v", err)
	}
	if cfg.DatabaseURL != "postgres://db.internal/fieldsync" {
		t.Errorf("DatabaseURL = %q", cfg.DatabaseURL)
	}
	if cfg.MaxClockDrift != defaultMaxClockDrift {
		t.Errorf("MaxClockDrift = %s, want %s", cfg.MaxClockDrift, defaultMaxClockDrift)
	}

	t.Setenv("FIELDSYNC_MAX_CLOCK_DRIFT", "90s")
	if cfg, err = FromEnv(); err != nil || cfg.MaxClockDrift != 90*time.Second {
		t.Errorf("FromEnv() = %s, %v; want 90s", cfg.MaxClockDrift, err)
	}

	for _, bad := range []string{"later", "0s", "-1m"} {
		t.Setenv("FIELDSYNC_MAX_CLOCK_DRIFT", bad)
		if _, err := FromEnv(); err == nil {
			t.Errorf("FIELDSYNC_MAX_CLOCK_DRIFT=%q: expected an error", bad)
		}
	}
}
