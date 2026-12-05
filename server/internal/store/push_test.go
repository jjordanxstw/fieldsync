package store_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jjordanxstw/fieldsync/server/internal/domain"
	"github.com/jjordanxstw/fieldsync/server/internal/store"
	"github.com/jjordanxstw/fieldsync/server/internal/store/storetest"
)

const (
	deviceA   = "01a23933-6800-7000-8000-0000000000a1"
	deviceB   = "01a23933-6800-7000-8000-0000000000b2"
	patientID = "01a23e22-d580-7000-8000-000000000001"
	visitID   = "01a23e3e-4cc0-7000-8000-000000000002"
	baseWall  = 1_796_342_400_000
)

// builder makes raw mutations with unique IDs.
type builder struct {
	n int
}

func (b *builder) id() string {
	b.n++
	return fmt.Sprintf("01a23e59-c400-7000-8000-%012x", b.n)
}

func hlcAt(wall int64, counter int, node string) string {
	return fmt.Sprintf("%013d:%05d:%s", wall, counter, node)
}

func (b *builder) mutation(t testing.TB, entity, entityID, op, hlc string, fields map[string]any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"id": b.id(), "entity": entity, "entity_id": entityID, "op": op, "hlc": hlc, "fields": fields,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func createPatient(t testing.TB, b *builder, hlc string) json.RawMessage {
	t.Helper()
	return b.mutation(t, "patient", patientID, "create", hlc, map[string]any{
		"given_name": "Amara", "family_name": "Okafor", "sex": "female",
		"date_of_birth": "1990-05-17", "allergies": []string{"penicillin"},
	})
}

func push(t testing.TB, s *store.Store, device string, mutations ...json.RawMessage) []store.PushResult {
	t.Helper()
	results, err := s.Push(t.Context(), storetest.Clinic, device, mutations)
	if err != nil {
		t.Fatalf("Push() error = %v", err)
	}
	return results
}

func statuses(results []store.PushResult) []string {
	out := make([]string, len(results))
	for i, r := range results {
		out[i] = string(r.Status)
		if r.Error != nil {
			out[i] += ":" + string(r.Error.Code)
		}
	}
	return out
}

type changeRow struct {
	MutationID string
	Entity     string
	EntityID   string
	Op         string
	HLC        string
	Fields     map[string]any
}

func changes(t testing.TB, pool *pgxpool.Pool) []changeRow {
	t.Helper()
	rows, err := pool.Query(t.Context(),
		"SELECT mutation_id::text, entity, entity_id::text, op, hlc, fields FROM changes ORDER BY seq")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []changeRow
	for rows.Next() {
		var c changeRow
		if err := rows.Scan(&c.MutationID, &c.Entity, &c.EntityID, &c.Op, &c.HLC, &c.Fields); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPushAppliesCreate(t *testing.T) {
	s, pool := storetest.NewWithPool(t)
	var b builder
	h := hlcAt(baseWall, 0, deviceA)
	m := createPatient(t, &b, h)

	results := push(t, s, deviceA, m)

	id, _ := domain.MutationID(m)
	if want := []store.PushResult{{MutationID: id, Status: store.StatusApplied}}; !slices.Equal(results, want) {
		t.Fatalf("results = %+v, want %+v", results, want)
	}

	var given, dob, allergies, clocks string
	err := pool.QueryRow(t.Context(),
		"SELECT given_name, date_of_birth::text, allergies::text, field_hlcs->>'sex' FROM patients WHERE id = $1",
		patientID).Scan(&given, &dob, &allergies, &clocks)
	if err != nil {
		t.Fatalf("read patient: %v", err)
	}
	if given != "Amara" || dob != "1990-05-17" || allergies != "{penicillin}" || clocks != h {
		t.Errorf("patient = %q %q %q %q", given, dob, allergies, clocks)
	}

	got := changes(t, pool)
	if len(got) != 1 {
		t.Fatalf("got %d changes, want 1", len(got))
	}
	c := got[0]
	if c.MutationID != id || c.Entity != "patient" || c.EntityID != patientID || c.Op != "create" || c.HLC != h {
		t.Errorf("change = %+v", c)
	}
	if len(c.Fields) != 5 || c.Fields["given_name"] != "Amara" {
		t.Errorf("change fields = %v", c.Fields)
	}
}

func TestPushIsIdempotent(t *testing.T) {
	s, pool := storetest.NewWithPool(t)
	var b builder
	m := createPatient(t, &b, hlcAt(baseWall, 0, deviceA))

	if got := statuses(push(t, s, deviceA, m, m)); !slices.Equal(got, []string{"applied", "duplicate"}) {
		t.Errorf("same batch: %v", got)
	}
	if got := statuses(push(t, s, deviceA, m)); !slices.Equal(got, []string{"duplicate"}) {
		t.Errorf("retry: %v", got)
	}
	if n := len(changes(t, pool)); n != 1 {
		t.Errorf("got %d changes, want 1", n)
	}
}

func TestPushResolvesFieldsWithLastWriterWins(t *testing.T) {
	s, pool := storetest.NewWithPool(t)
	var b builder
	push(t, s, deviceA, createPatient(t, &b, hlcAt(baseWall, 0, deviceA)))

	newer := b.mutation(t, "patient", patientID, "update", hlcAt(baseWall+2000, 0, deviceB),
		map[string]any{"village": "Riverside", "phone": "+15550100"})
	older := b.mutation(t, "patient", patientID, "update", hlcAt(baseWall+1000, 0, deviceA),
		map[string]any{"village": "Hilltop", "given_name": "Ama"})
	stale := b.mutation(t, "patient", patientID, "update", hlcAt(baseWall+1500, 0, deviceA),
		map[string]any{"phone": "+15550199"})

	if got := statuses(push(t, s, deviceB, newer)); !slices.Equal(got, []string{"applied"}) {
		t.Fatalf("newer: %v", got)
	}
	if got := statuses(push(t, s, deviceA, older, stale)); !slices.Equal(got, []string{"applied", "applied"}) {
		t.Fatalf("older: %v", got)
	}

	var given, village, phone string
	if err := pool.QueryRow(t.Context(), "SELECT given_name, village, phone FROM patients WHERE id = $1",
		patientID).Scan(&given, &village, &phone); err != nil {
		t.Fatal(err)
	}
	if given != "Ama" || village != "Riverside" || phone != "+15550100" {
		t.Errorf("patient = %q, %q, %q; want Ama, Riverside, +15550100", given, village, phone)
	}

	// The older mutation adds a change with only the field that won; the
	// stale one adds none.
	got := changes(t, pool)
	if len(got) != 3 {
		t.Fatalf("got %d changes, want 3: %+v", len(got), got)
	}
	if want := map[string]any{"given_name": "Ama"}; fmt.Sprint(got[2].Fields) != fmt.Sprint(want) {
		t.Errorf("last change fields = %v, want %v", got[2].Fields, want)
	}
	var mutations int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM mutations").Scan(&mutations); err != nil {
		t.Fatal(err)
	}
	if mutations != 4 {
		t.Errorf("recorded %d mutations, want 4", mutations)
	}
}

func TestPushRejectsInvalidMutations(t *testing.T) {
	s, pool := storetest.NewWithPool(t)
	var b builder
	h := hlcAt(baseWall, 0, deviceA)
	visit := map[string]any{"patient_id": patientID, "visited_at": "2026-12-04T08:30:00.000Z"}

	results := push(t, s, deviceA,
		b.mutation(t, "visit", visitID, "create", h, visit),                                                      // patient missing
		createPatient(t, &b, hlcAt(baseWall, 1, deviceA)),                                                        // applied
		createPatient(t, &b, hlcAt(baseWall, 2, deviceA)),                                                        // exists now
		b.mutation(t, "patient", visitID, "update", h, map[string]any{"phone": "1"}),                             // no such patient
		b.mutation(t, "patient", patientID, "update", h, map[string]any{"sex": "F"}),                             // invalid value
		b.mutation(t, "patient", patientID, "update", hlcAt(baseWall, 3, deviceB), nil),                          // invalid shape
		b.mutation(t, "patient", patientID, "update", hlcAt(baseWall, 4, deviceB), map[string]any{"phone": "1"}), // wrong node
		json.RawMessage(`"not a mutation"`),
		b.mutation(t, "visit", visitID, "create", hlcAt(baseWall, 5, deviceA), visit), // patient exists now
	)

	want := []string{
		"rejected:invalid_reference", "applied", "rejected:already_exists", "rejected:not_found",
		"rejected:invalid_field", "rejected:invalid_mutation", "rejected:invalid_hlc",
		"rejected:invalid_mutation", "applied",
	}
	if got := statuses(results); !slices.Equal(got, want) {
		t.Fatalf("statuses = %v\nwant %v", got, want)
	}
	if results[0].Error.Field != "patient_id" || results[7].MutationID != "" {
		t.Errorf("unexpected details: %+v, %+v", results[0], results[7])
	}
	if n := len(changes(t, pool)); n != 2 {
		t.Errorf("got %d changes, want 2", n)
	}
}

func TestPushStoresEveryFieldType(t *testing.T) {
	s, pool := storetest.NewWithPool(t)
	var b builder
	vitalsID := "01a23e3e-4cc0-7000-8000-000000000003"
	results := push(t, s, deviceA,
		createPatient(t, &b, hlcAt(baseWall, 0, deviceA)),
		b.mutation(t, "visit", visitID, "create", hlcAt(baseWall, 1, deviceA),
			map[string]any{"patient_id": patientID, "visited_at": "2026-12-04T08:30:00.000Z"}),
		b.mutation(t, "vitals", vitalsID, "create", hlcAt(baseWall, 2, deviceA), map[string]any{
			"visit_id": visitID, "recorded_at": "2026-12-04T08:35:00.123Z",
			"pulse_bpm": 72.0, "temperature_c": 36.6, "weight_kg": nil,
		}),
	)
	if got := statuses(results); !slices.Equal(got, []string{"applied", "applied", "applied"}) {
		t.Fatalf("statuses = %v", got)
	}

	var recorded string
	var pulse int
	var temp float64
	var weightIsNull bool
	if err := pool.QueryRow(t.Context(), `
		SELECT to_char(recorded_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
		       pulse_bpm, temperature_c, weight_kg IS NULL
		FROM vitals WHERE id = $1`, vitalsID).Scan(&recorded, &pulse, &temp, &weightIsNull); err != nil {
		t.Fatal(err)
	}
	if recorded != "2026-12-04T08:35:00.123Z" || pulse != 72 || temp != 36.6 || !weightIsNull {
		t.Errorf("vitals = %s %d %v %v", recorded, pulse, temp, weightIsNull)
	}
	if fields := changes(t, pool)[2].Fields; fmt.Sprint(fields["pulse_bpm"]) != "72" {
		t.Errorf("change stores pulse_bpm as %v, want 72", fields["pulse_bpm"])
	}
}

// TestConcurrentPushesKeepTheChangeLogOrdered checks the property that the
// advisory lock exists for: a reader that pages through the change log while
// pushes commit concurrently never sees a sequence number appear below one it
// has already passed, so cursors never skip changes.
func TestConcurrentPushesKeepTheChangeLogOrdered(t *testing.T) {
	s, pool := storetest.NewWithPool(t)
	const writers, pushesPerWriter = 6, 15

	var mu sync.Mutex
	var b builder
	nextPatient := 0
	newCreate := func(device string) json.RawMessage {
		mu.Lock()
		defer mu.Unlock()
		nextPatient++
		id := fmt.Sprintf("01a23e22-d580-7000-8000-%012x", nextPatient)
		return b.mutation(t, "patient", id, "create", hlcAt(baseWall, nextPatient, device),
			map[string]any{"given_name": "P", "family_name": "Q", "sex": "unknown"})
	}

	done := make(chan struct{})
	var readerErr error
	seen := map[int64]bool{}
	var readerWG sync.WaitGroup
	readerWG.Go(func() {
		var cursor int64
		for {
			select {
			case <-done:
				return
			default:
			}
			rows, err := pool.Query(t.Context(), "SELECT seq FROM changes WHERE seq > $1 ORDER BY seq", cursor)
			if err != nil {
				readerErr = err
				return
			}
			for rows.Next() {
				var seq int64
				if err := rows.Scan(&seq); err != nil {
					readerErr = err
					return
				}
				seen[seq] = true
				cursor = seq
			}
			rows.Close()
		}
	})

	var writersWG sync.WaitGroup
	for w := range writers {
		device := fmt.Sprintf("01a23933-6800-7000-8000-%012x", w+1)
		writersWG.Go(func() {
			for range pushesPerWriter {
				if _, err := s.Push(t.Context(), storetest.Clinic, device, []json.RawMessage{newCreate(device), newCreate(device)}); err != nil {
					t.Errorf("Push() error = %v", err)
					return
				}
			}
		})
	}
	writersWG.Wait()
	close(done)
	readerWG.Wait()
	if readerErr != nil {
		t.Fatalf("reader: %v", readerErr)
	}

	// One final read from the reader's last position.
	var all []int64
	rows, err := pool.Query(t.Context(), "SELECT seq FROM changes ORDER BY seq")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var seq int64
		if err := rows.Scan(&seq); err != nil {
			t.Fatal(err)
		}
		all = append(all, seq)
	}
	rows.Close()
	if len(all) != writers*pushesPerWriter*2 {
		t.Fatalf("got %d changes, want %d", len(all), writers*pushesPerWriter*2)
	}
	// Every change the reader skipped must be newer than everything it saw;
	// a skipped change below its cursor would be lost forever.
	var maxSeen int64
	for seq := range seen {
		maxSeen = max(maxSeen, seq)
	}
	for _, seq := range all {
		if seq < maxSeen && !seen[seq] {
			t.Fatalf("the reader passed seq %d without seeing it (cursor reached %d)", seq, maxSeen)
		}
	}
}

func TestConcurrentDuplicatePushesApplyOnce(t *testing.T) {
	s, pool := storetest.NewWithPool(t)
	var b builder
	m := createPatient(t, &b, hlcAt(baseWall, 0, deviceA))

	const attempts = 8
	results := make([]store.PushStatus, attempts)
	var wg sync.WaitGroup
	for i := range attempts {
		wg.Go(func() {
			res, err := s.Push(t.Context(), storetest.Clinic, deviceA, []json.RawMessage{m})
			if err != nil {
				t.Errorf("Push() error = %v", err)
				return
			}
			results[i] = res[0].Status
		})
	}
	wg.Wait()

	applied := 0
	for _, status := range results {
		if status == store.StatusApplied {
			applied++
		} else if status != store.StatusDuplicate {
			t.Errorf("unexpected status %q", status)
		}
	}
	if applied != 1 {
		t.Errorf("%d pushes applied the mutation, want exactly 1", applied)
	}
	if n := len(changes(t, pool)); n != 1 {
		t.Errorf("got %d changes, want 1", n)
	}
}
