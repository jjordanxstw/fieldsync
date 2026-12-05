package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/jjordanxstw/fieldsync/server/internal/domain"
	"github.com/jjordanxstw/fieldsync/server/internal/store"
	"github.com/jjordanxstw/fieldsync/server/internal/store/storetest"
)

// columnTypes maps domain field types to PostgreSQL types as reported by
// information_schema.columns.data_type.
var columnTypes = map[domain.FieldType]string{
	domain.TypeString:    "text",
	domain.TypeEnum:      "text",
	domain.TypeInteger:   "integer",
	domain.TypeDecimal:   "double precision",
	domain.TypeDate:      "date",
	domain.TypeTimestamp: "timestamp with time zone",
	domain.TypeStringSet: "ARRAY",
	domain.TypeRef:       "uuid",
}

type column struct {
	dataType string
	nullable bool
}

func TestSchemaMatchesDomain(t *testing.T) {
	_, pool := storetest.NewWithPool(t)
	ctx := t.Context()

	for _, e := range domain.Entities() {
		rows, err := pool.Query(ctx, `
			SELECT column_name, data_type, is_nullable = 'YES'
			FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = $1`, e.Table)
		if err != nil {
			t.Fatalf("query columns of %s: %v", e.Table, err)
		}
		columns := map[string]column{}
		for rows.Next() {
			var name string
			var c column
			if err := rows.Scan(&name, &c.dataType, &c.nullable); err != nil {
				t.Fatal(err)
			}
			columns[name] = c
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}

		want := map[string]column{
			"id":         {dataType: "uuid"},
			"field_hlcs": {dataType: "jsonb"},
			"item_tags":  {dataType: "jsonb"},
			"clinic_id":  {dataType: "uuid"},
		}
		for _, f := range e.Fields {
			// add_wins sets are never null: an empty set has no items.
			want[f.Name] = column{dataType: columnTypes[f.Type], nullable: !f.Required && f.Policy != domain.PolicyAddWins}
		}
		if len(columns) != len(want) {
			t.Errorf("table %s has %d columns, want %d: %v", e.Table, len(columns), len(want), columns)
		}
		for name, w := range want {
			if got, ok := columns[name]; !ok || got != w {
				t.Errorf("%s.%s = %+v (present %v), want %+v", e.Table, name, got, ok, w)
			}
		}
	}
}

func TestMigrateIsIdempotent(t *testing.T) {
	s := storetest.New(t)
	ctx := t.Context()
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate() error = %v", err)
	}
	version, err := s.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion() error = %v", err)
	}
	if version != 5 {
		t.Errorf("SchemaVersion() = %d, want 5", version)
	}
	if err := s.Ping(ctx); err != nil {
		t.Errorf("Ping() error = %v", err)
	}
}

func TestOpenRejectsBadConfiguration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := store.Open(ctx, "postgres://%zz"); err == nil {
		t.Error("Open() with a malformed URL succeeded")
	}
	// Port 1 on localhost refuses connections immediately.
	if _, err := store.Open(ctx, "postgres://user:pass@127.0.0.1:1/db?connect_timeout=2"); err == nil {
		t.Error("Open() of an unreachable server succeeded")
	}
}
