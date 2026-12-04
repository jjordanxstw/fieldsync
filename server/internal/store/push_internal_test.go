package store

import (
	"os"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/jjordanxstw/fieldsync/server/internal/domain"
)

// TestReviewValuesUsesProtocolFormats covers field types that no
// review_required field uses today, so a future one is read back in its
// protocol form.
func TestReviewValuesUsesProtocolFormats(t *testing.T) {
	e := &domain.Entity{Name: "probe", Table: "probe", Fields: []domain.Field{
		{Name: "noted_at", Type: domain.TypeTimestamp, Policy: domain.PolicyReviewRequired},
		{Name: "dose", Type: domain.TypeDecimal, Policy: domain.PolicyReviewRequired},
		{Name: "label", Type: domain.TypeString, Policy: domain.PolicyLWW},
	}}
	expr := reviewValues(e)
	want := `jsonb_build_object('noted_at', to_jsonb(to_char("noted_at" AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"')), 'dose', to_jsonb("dose"))`
	if expr != want {
		t.Errorf("reviewValues() = %s\nwant %s", expr, want)
	}
	if got := reviewValues(&domain.Entity{Fields: e.Fields[2:]}); got != "'{}'::jsonb" {
		t.Errorf("reviewValues() without review fields = %s", got)
	}

	url := os.Getenv("FIELDSYNC_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set FIELDSYNC_TEST_DATABASE_URL to run the expression against PostgreSQL")
	}
	conn, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(t.Context()) }()
	if _, err := conn.Exec(t.Context(), "SET TIME ZONE 'Asia/Bangkok'"); err != nil {
		t.Fatal(err)
	}
	var values map[string]any
	if err := conn.QueryRow(t.Context(), "SELECT "+expr+` FROM (SELECT
		'2026-12-04T08:35:00.123Z'::timestamptz AS noted_at, 2.5::double precision AS dose) AS probe`).Scan(&values); err != nil {
		t.Fatal(err)
	}
	if values["noted_at"] != "2026-12-04T08:35:00.123Z" || values["dose"] != 2.5 {
		t.Errorf("values = %v", values)
	}
}
