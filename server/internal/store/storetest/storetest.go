// Package storetest gives integration tests an isolated, migrated store.
//
// Tests need a PostgreSQL server: set FIELDSYNC_TEST_DATABASE_URL to its
// connection string. Without it, tests that call New are skipped. Each call
// creates a fresh schema, so tests can run in parallel against one database.
package storetest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jjordanxstw/fieldsync/server/internal/store"
)

// EnvDatabaseURL names the environment variable with the test database URL.
const EnvDatabaseURL = "FIELDSYNC_TEST_DATABASE_URL"

// Clinic is a clinic that every test store has, for tests that need one.
const Clinic = "01a23933-6800-7000-8000-0000000000c0"

// New returns a migrated store in a new, empty schema that is dropped when
// the test ends. It skips the test if no test database is configured.
func New(t testing.TB) *store.Store {
	t.Helper()
	s, _ := NewWithPool(t)
	return s
}

// NewWithPool is like New, and also returns a connection pool on the same
// schema, so tests can inspect tables directly.
func NewWithPool(t testing.TB) (*store.Store, *pgxpool.Pool) {
	t.Helper()
	url := os.Getenv(EnvDatabaseURL)
	if url == "" {
		t.Skipf("set %s to run integration tests against PostgreSQL", EnvDatabaseURL)
	}
	ctx := context.Background()

	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	schema := "test_" + randomSuffix(t)
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("drop schema: %v", err)
		}
		_ = admin.Close(ctx)
	})

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	s, err := store.OpenConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := s.CreateClinic(ctx, Clinic, "Test clinic"); err != nil {
		t.Fatalf("create the test clinic: %v", err)
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("open inspection pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return s, pool
}

func randomSuffix(t testing.TB) string {
	t.Helper()
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("random schema name: %v", err)
	}
	return hex.EncodeToString(b)
}
