package config

import (
	"net/netip"
	"slices"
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

func TestFromEnvTokenSettings(t *testing.T) {
	t.Setenv("FIELDSYNC_DATABASE_URL", "postgres://localhost/fieldsync")
	t.Setenv("FIELDSYNC_TOKEN_KEY", "")
	t.Setenv("FIELDSYNC_TOKEN_TTL", "")
	cfg, err := FromEnv()
	if err != nil || cfg.TokenKey != nil || cfg.TokenTTL != defaultTokenTTL {
		t.Fatalf("defaults: %+v, %v", cfg, err)
	}

	key := "a2tra2tra2tra2tra2tra2tra2tra2tra2tra2tra2s=" // 32 bytes of "k"
	t.Setenv("FIELDSYNC_TOKEN_KEY", key)
	t.Setenv("FIELDSYNC_TOKEN_TTL", "5m")
	cfg, err = FromEnv()
	if err != nil || len(cfg.TokenKey) != 32 || cfg.TokenTTL != 5*time.Minute {
		t.Fatalf("overrides: %+v, %v", cfg, err)
	}

	for name, value := range map[string]string{"not base64": "%%%", "too short": "c2hvcnQ="} {
		t.Setenv("FIELDSYNC_TOKEN_KEY", value)
		if _, err := FromEnv(); err == nil {
			t.Errorf("%s key accepted", name)
		}
	}
}

func TestFromEnvTracingSetting(t *testing.T) {
	t.Setenv("FIELDSYNC_DATABASE_URL", "postgres://localhost/fieldsync")
	for value, want := range map[string]bool{"": false, "false": false, "true": true, "1": true} {
		t.Setenv("FIELDSYNC_OTEL_ENABLED", value)
		cfg, err := FromEnv()
		if err != nil || cfg.TracingEnabled != want {
			t.Errorf("FIELDSYNC_OTEL_ENABLED=%q: %v, %v; want %v", value, cfg.TracingEnabled, err, want)
		}
	}
	t.Setenv("FIELDSYNC_OTEL_ENABLED", "yes please")
	if _, err := FromEnv(); err == nil {
		t.Error("an invalid FIELDSYNC_OTEL_ENABLED was accepted")
	}
}

func TestFromEnvAuthRate(t *testing.T) {
	t.Setenv("FIELDSYNC_DATABASE_URL", "postgres://localhost/fieldsync")
	for value, want := range map[string]int{"": defaultAuthRate, "0": 0, "120": 120} {
		t.Setenv("FIELDSYNC_AUTH_RATE", value)
		cfg, err := FromEnv()
		if err != nil || cfg.AuthRatePerMinute != want {
			t.Errorf("FIELDSYNC_AUTH_RATE=%q: %d, %v; want %d", value, cfg.AuthRatePerMinute, err, want)
		}
	}
	for _, value := range []string{"-1", "ten", "1.5"} {
		t.Setenv("FIELDSYNC_AUTH_RATE", value)
		if _, err := FromEnv(); err == nil {
			t.Errorf("FIELDSYNC_AUTH_RATE=%q was accepted", value)
		}
	}
}

func TestFromEnvTrustedProxies(t *testing.T) {
	t.Setenv("FIELDSYNC_DATABASE_URL", "postgres://localhost/fieldsync")
	t.Setenv("FIELDSYNC_TRUSTED_PROXIES", "")
	cfg, err := FromEnv()
	if err != nil || cfg.TrustedProxies != nil {
		t.Fatalf("default: %v, %v", cfg.TrustedProxies, err)
	}

	t.Setenv("FIELDSYNC_TRUSTED_PROXIES", " 172.30.240.0/24, 10.1.2.3 ,fd00::/8,,::ffff:192.0.2.1,10.9.9.9/16")
	cfg, err = FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Prefix{
		netip.MustParsePrefix("172.30.240.0/24"),
		netip.MustParsePrefix("10.1.2.3/32"),
		netip.MustParsePrefix("fd00::/8"),
		netip.MustParsePrefix("192.0.2.1/32"),
		netip.MustParsePrefix("10.9.0.0/16"),
	}
	if !slices.Equal(cfg.TrustedProxies, want) {
		t.Errorf("TrustedProxies = %v, want %v", cfg.TrustedProxies, want)
	}

	t.Setenv("FIELDSYNC_TRUSTED_PROXIES", "10.0.0.0/8,proxy.local")
	if _, err := FromEnv(); err == nil {
		t.Error("a host name was accepted as a trusted proxy")
	}
}
