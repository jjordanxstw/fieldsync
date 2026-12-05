package store_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jjordanxstw/fieldsync/server/internal/store/storetest"
)

const deviceC = "01a23933-6800-7000-8000-0000000000c3"

// withBase adds a base member to a raw mutation.
func withBase(t testing.TB, raw json.RawMessage, base map[string][]string) json.RawMessage {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["base"] = base
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func mutationID(t testing.TB, raw json.RawMessage) string {
	t.Helper()
	var m struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m.ID
}

type conflictRow struct {
	Field      string
	Candidates []map[string]any
	OpenedBy   string
	ResolvedBy *string
	Resolved   bool
}

func conflictRows(t testing.TB, pool *pgxpool.Pool) []conflictRow {
	t.Helper()
	rows, err := pool.Query(t.Context(), `
		SELECT field, candidates, opened_by::text, resolved_by::text, resolved_at IS NOT NULL
		FROM conflicts ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []conflictRow
	for rows.Next() {
		var c conflictRow
		if err := rows.Scan(&c.Field, &c.Candidates, &c.OpenedBy, &c.ResolvedBy, &c.Resolved); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func candidateHLCs(candidates []map[string]any) []string {
	out := make([]string, len(candidates))
	for i, c := range candidates {
		out[i], _ = c["hlc"].(string)
	}
	return out
}

func readAllergies(t testing.TB, pool *pgxpool.Pool) []string {
	t.Helper()
	var allergies []string
	if err := pool.QueryRow(t.Context(), "SELECT allergies FROM patients WHERE id = $1", patientID).Scan(&allergies); err != nil {
		t.Fatal(err)
	}
	return allergies
}

// changeExtras reads the base and conflicts members of every change.
func changeExtras(t testing.TB, pool *pgxpool.Pool) (bases, conflicts []map[string]any) {
	t.Helper()
	rows, err := pool.Query(t.Context(), "SELECT base, conflicts FROM changes ORDER BY seq")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var base, conflict map[string]any
		if err := rows.Scan(&base, &conflict); err != nil {
			t.Fatal(err)
		}
		bases = append(bases, base)
		conflicts = append(conflicts, conflict)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return bases, conflicts
}

// TestPushOpensAndResolvesConflicts follows the example in
// docs/sync-protocol.md#review-required-fields.
func TestPushOpensAndResolvesConflicts(t *testing.T) {
	s, pool := storetest.NewWithPool(t)
	var b builder
	h0 := hlcAt(baseWall, 0, deviceA)
	push(t, s, deviceA, createPatient(t, &b, h0))

	hA := hlcAt(baseWall+60_000, 0, deviceA)
	addLatex := withBase(t, b.mutation(t, "patient", patientID, "update", hA,
		map[string]any{"allergies": []string{"penicillin", "latex"}}), map[string][]string{"allergies": {h0}})
	hB := hlcAt(baseWall+90_000, 0, deviceB)
	clearAll := withBase(t, b.mutation(t, "patient", patientID, "update", hB,
		map[string]any{"allergies": []string{}}), map[string][]string{"allergies": {h0}})

	if got := statuses(push(t, s, deviceA, addLatex)); !slices.Equal(got, []string{"applied"}) {
		t.Fatalf("A: %v", got)
	}
	if rows := conflictRows(t, pool); len(rows) != 0 {
		t.Fatalf("an edit that saw the current value opened a conflict: %+v", rows)
	}
	if got := statuses(push(t, s, deviceB, clearAll)); !slices.Equal(got, []string{"applied"}) {
		t.Fatalf("B: %v", got)
	}

	rows := conflictRows(t, pool)
	if len(rows) != 1 || rows[0].Field != "allergies" || rows[0].Resolved || rows[0].OpenedBy != mutationID(t, clearAll) {
		t.Fatalf("conflicts = %+v", rows)
	}
	if got := candidateHLCs(rows[0].Candidates); !slices.Equal(got, []string{hA, hB}) {
		t.Errorf("candidates = %v, want %v", got, []string{hA, hB})
	}
	if got := readAllergies(t, pool); len(got) != 0 {
		t.Errorf("allergies = %v, want the newest value []", got)
	}

	hR := hlcAt(baseWall+120_000, 0, deviceC)
	resolve := withBase(t, b.mutation(t, "patient", patientID, "update", hR,
		map[string]any{"allergies": []string{"penicillin", "latex"}}), map[string][]string{"allergies": {hA, hB}})
	if got := statuses(push(t, s, deviceC, resolve)); !slices.Equal(got, []string{"applied"}) {
		t.Fatalf("resolution: %v", got)
	}
	rows = conflictRows(t, pool)
	if len(rows) != 1 || !rows[0].Resolved || rows[0].ResolvedBy == nil || *rows[0].ResolvedBy != mutationID(t, resolve) {
		t.Fatalf("after resolution: %+v", rows)
	}
	if got := candidateHLCs(rows[0].Candidates); !slices.Equal(got, []string{hA, hB}) {
		t.Errorf("a closed conflict keeps its candidates, got %v", got)
	}
	if got := readAllergies(t, pool); !slices.Equal(got, []string{"penicillin", "latex"}) {
		t.Errorf("allergies = %v", got)
	}

	// create, A's edit, B's edit (opens), resolution (closes)
	_, conflicts := changeExtras(t, pool)
	if len(conflicts) != 4 || conflicts[0] != nil || conflicts[1] != nil {
		t.Fatalf("change conflicts = %v", conflicts)
	}
	if opened, _ := conflicts[2]["allergies"].([]any); len(opened) != 2 {
		t.Errorf("the conflicting change carries %v", conflicts[2])
	}
	if closed, ok := conflicts[3]["allergies"].([]any); !ok || len(closed) != 0 {
		t.Errorf("the resolution carries %v, want an empty list", conflicts[3])
	}
}

func TestPushKeepsAConcurrentValueThatLosesAsACandidate(t *testing.T) {
	s, pool := storetest.NewWithPool(t)
	var b builder
	h0 := hlcAt(baseWall, 0, deviceA)
	push(t, s, deviceA, createPatient(t, &b, h0))
	hA := hlcAt(baseWall+60_000, 0, deviceA)
	push(t, s, deviceA, withBase(t, b.mutation(t, "patient", patientID, "update", hA,
		map[string]any{"allergies": []string{"penicillin", "latex"}}), map[string][]string{"allergies": {h0}}))

	// B's clock is behind, so its concurrent edit loses last-writer-wins.
	hB := hlcAt(baseWall+30_000, 0, deviceB)
	late := withBase(t, b.mutation(t, "patient", patientID, "update", hB,
		map[string]any{"allergies": []string{}}), map[string][]string{"allergies": {h0}})
	push(t, s, deviceB, late)

	if got := readAllergies(t, pool); !slices.Equal(got, []string{"penicillin", "latex"}) {
		t.Errorf("allergies = %v, want A's newer value", got)
	}
	got := changes(t, pool)
	if len(got) != 3 || len(got[2].Fields) != 0 || got[2].MutationID != mutationID(t, late) {
		t.Fatalf("changes = %+v; want a third change with no fields", got)
	}
	rows := conflictRows(t, pool)
	if len(rows) != 1 || !slices.Equal(candidateHLCs(rows[0].Candidates), []string{hB, hA}) {
		t.Fatalf("conflicts = %+v", rows)
	}

	// Pushing it again is a duplicate and changes nothing.
	if got := statuses(push(t, s, deviceB, late)); !slices.Equal(got, []string{"duplicate"}) {
		t.Errorf("retry: %v", got)
	}
	if n := len(changes(t, pool)); n != 3 {
		t.Errorf("got %d changes after a retry, want 3", n)
	}
}

func TestPushKeepsAConflictOpenForConcurrentResolutions(t *testing.T) {
	s, pool := storetest.NewWithPool(t)
	var b builder
	h0 := hlcAt(baseWall, 0, deviceA)
	hA := hlcAt(baseWall+60_000, 0, deviceA)
	hB := hlcAt(baseWall+90_000, 0, deviceB)
	push(t, s, deviceA, createPatient(t, &b, h0))
	push(t, s, deviceA, b.mutation(t, "patient", patientID, "update", hA, map[string]any{"allergies": []string{"latex"}}))
	if rows := conflictRows(t, pool); len(rows) != 1 {
		t.Fatalf("an update without a base did not conflict with the existing value: %+v", rows)
	}
	// B resolves A's conflict...
	push(t, s, deviceB, withBase(t, b.mutation(t, "patient", patientID, "update", hB,
		map[string]any{"allergies": []string{"latex"}}), map[string][]string{"allergies": {h0, hA}}))
	// ...and so does C, without having seen B's resolution.
	hC := hlcAt(baseWall+95_000, 0, deviceC)
	second := withBase(t, b.mutation(t, "patient", patientID, "update", hC,
		map[string]any{"allergies": []string{"penicillin"}}), map[string][]string{"allergies": {h0, hA}})
	push(t, s, deviceC, second)

	rows := conflictRows(t, pool)
	if len(rows) != 2 || !rows[0].Resolved || rows[1].Resolved || rows[1].OpenedBy != mutationID(t, second) {
		t.Fatalf("conflicts = %+v; want the first closed and a new one open", rows)
	}
	if got := candidateHLCs(rows[1].Candidates); !slices.Equal(got, []string{hB, hC}) {
		t.Errorf("candidates = %v", got)
	}
}

func TestPushMergesAddWinsSets(t *testing.T) {
	s, pool := storetest.NewWithPool(t)
	var b builder
	h0 := hlcAt(baseWall, 0, deviceA)
	push(t, s, deviceA, b.mutation(t, "patient", patientID, "create", h0, map[string]any{
		"given_name": "Malee", "family_name": "Srisuk", "sex": "female",
		"tags": map[string]any{"add": []string{"follow-up"}},
	}))

	hA := hlcAt(baseWall+60_000, 0, deviceA)
	hB := hlcAt(baseWall+30_000, 0, deviceB)
	hC := hlcAt(baseWall+90_000, 0, deviceC)
	results := push(t, s, deviceA, b.mutation(t, "patient", patientID, "update", hA,
		map[string]any{"tags": map[string]any{"add": []string{"home-visit"}}}))
	results = append(results, push(t, s, deviceB, b.mutation(t, "patient", patientID, "update", hB,
		map[string]any{"tags": map[string]any{"add": []string{"follow-up"}}}))...)
	// C removes follow-up, having seen only the first addition.
	results = append(results, push(t, s, deviceC, withBase(t, b.mutation(t, "patient", patientID, "update", hC,
		map[string]any{"tags": map[string]any{"remove": []string{"follow-up"}}}), map[string][]string{"tags": {h0}}))...)
	if got := statuses(results); !slices.Equal(got, []string{"applied", "applied", "applied"}) {
		t.Fatalf("statuses = %v", got)
	}

	var tags []string
	var itemTags map[string]map[string][]string
	if err := pool.QueryRow(t.Context(), "SELECT tags, item_tags FROM patients WHERE id = $1", patientID).Scan(&tags, &itemTags); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tags, []string{"follow-up", "home-visit"}) {
		t.Errorf("tags = %v; B's concurrent addition must survive C's removal", tags)
	}
	if got := itemTags["tags"]["follow-up"]; !slices.Equal(got, []string{hB}) {
		t.Errorf("follow-up tags = %v, want [%s]", got, hB)
	}

	got := changes(t, pool)
	bases, _ := changeExtras(t, pool)
	if len(got) != 4 {
		t.Fatalf("got %d changes, want 4", len(got))
	}
	if want := map[string]any{"remove": []any{"follow-up"}}; !jsonEqual(got[3].Fields["tags"], want) {
		t.Errorf("removal change fields = %v", got[3].Fields)
	}
	if want := map[string]any{"tags": []any{h0}}; !jsonEqual(bases[3], want) || bases[1] != nil {
		t.Errorf("change bases = %v", bases)
	}
}

func TestPullReturnsBaseAndConflicts(t *testing.T) {
	s := storetest.New(t)
	var b builder
	h0 := hlcAt(baseWall, 0, deviceA)
	push(t, s, deviceA, createPatient(t, &b, h0))
	push(t, s, deviceB, b.mutation(t, "patient", patientID, "update", hlcAt(baseWall+1000, 0, deviceB),
		map[string]any{"allergies": []string{"latex"}, "tags": map[string]any{"add": []string{"follow-up"}}}))

	page, err := s.Pull(t.Context(), storetest.Clinic, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Changes) != 2 {
		t.Fatalf("got %d changes", len(page.Changes))
	}
	if c := page.Changes[0]; c.Base != nil || c.Conflicts != nil {
		t.Errorf("a create has base %s and conflicts %s", c.Base, c.Conflicts)
	}
	var conflicts map[string][]struct {
		HLC   string   `json:"hlc"`
		Value []string `json:"value"`
	}
	if err := json.Unmarshal(page.Changes[1].Conflicts, &conflicts); err != nil {
		t.Fatalf("conflicts %s: %v", page.Changes[1].Conflicts, err)
	}
	if got := conflicts["allergies"]; len(got) != 2 || got[0].HLC != h0 || !slices.Equal(got[0].Value, []string{"penicillin"}) {
		t.Errorf("conflicts = %+v", conflicts)
	}
}

func jsonEqual(a, b any) bool {
	x, errX := json.Marshal(a)
	y, errY := json.Marshal(b)
	return errX == nil && errY == nil && string(x) == string(y)
}
