package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jjordanxstw/fieldsync/server/internal/store"
	"github.com/jjordanxstw/fieldsync/server/internal/store/storetest"
)

// clinicB is a second clinic; storetest.Clinic is the first.
const clinicB = "01a23933-6800-7000-8000-0000000000cb"

func pushTo(t testing.TB, s *store.Store, clinic, device string, mutations ...json.RawMessage) []store.PushResult {
	t.Helper()
	results, err := s.Push(t.Context(), clinic, device, mutations)
	if err != nil {
		t.Fatalf("Push(%s) error = %v", clinic, err)
	}
	return results
}

func TestClinicsDoNotSeeOrChangeEachOthersData(t *testing.T) {
	s, pool := storetest.NewWithPool(t)
	if err := s.CreateClinic(t.Context(), clinicB, "Hilltop"); err != nil {
		t.Fatal(err)
	}
	var b builder
	create := createPatient(t, &b, hlcAt(baseWall, 0, deviceA))
	if got := statuses(pushTo(t, s, storetest.Clinic, deviceA, create)); !slices.Equal(got, []string{"applied"}) {
		t.Fatalf("clinic A create: %v", got)
	}

	// Clinic B cannot pull it or update it.
	page, err := s.Pull(t.Context(), clinicB, 0, 10)
	if err != nil || len(page.Changes) != 0 {
		t.Fatalf("clinic B pulled %+v, %v", page, err)
	}
	update := b.mutation(t, "patient", patientID, "update", hlcAt(baseWall, 1, deviceB), map[string]any{"village": "Hilltop"})
	if got := statuses(pushTo(t, s, clinicB, deviceB, update)); !slices.Equal(got, []string{"rejected:not_found"}) {
		t.Errorf("clinic B update of clinic A's patient: %v", got)
	}

	// The same mutation ID and record ID in clinic B are new, separate rows:
	// not a duplicate, not "already exists".
	var sameIDs map[string]any
	if err := json.Unmarshal(create, &sameIDs); err != nil {
		t.Fatal(err)
	}
	sameIDs["hlc"] = hlcAt(baseWall, 2, deviceB)
	sameIDs["fields"] = map[string]any{"given_name": "Malee", "family_name": "Srisuk", "sex": "female"}
	raw, _ := json.Marshal(sameIDs)
	if got := statuses(pushTo(t, s, clinicB, deviceB, raw)); !slices.Equal(got, []string{"applied"}) {
		t.Fatalf("clinic B create with the same IDs: %v", got)
	}
	rows, err := pool.Query(t.Context(), "SELECT clinic_id::text, given_name FROM patients WHERE id = $1 ORDER BY clinic_id", patientID)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var clinic, name string
		if err := rows.Scan(&clinic, &name); err != nil {
			t.Fatal(err)
		}
		names = append(names, clinic+":"+name)
	}
	rows.Close()
	if want := []string{storetest.Clinic + ":Amara", clinicB + ":Malee"}; !slices.Equal(names, want) {
		t.Errorf("patients with ID %s = %v, want %v", patientID, names, want)
	}

	// References only resolve inside the clinic.
	otherPatient := "01a23e22-d580-7000-8000-0000000000aa"
	pushTo(t, s, storetest.Clinic, deviceA, b.mutation(t, "patient", otherPatient, "create", hlcAt(baseWall, 3, deviceA),
		map[string]any{"given_name": "Lee", "family_name": "Chen", "sex": "male"}))
	visit := b.mutation(t, "visit", visitID, "create", hlcAt(baseWall, 4, deviceB),
		map[string]any{"patient_id": otherPatient, "visited_at": "2026-12-04T08:30:00.000Z"})
	if got := statuses(pushTo(t, s, clinicB, deviceB, visit)); !slices.Equal(got, []string{"rejected:invalid_reference"}) {
		t.Errorf("clinic B visit for clinic A's patient: %v", got)
	}

	// Each clinic pulls exactly its own changes, and a conflict in one
	// clinic does not exist in the other.
	pushTo(t, s, storetest.Clinic, deviceA, b.mutation(t, "patient", patientID, "update", hlcAt(baseWall, 5, deviceA),
		map[string]any{"allergies": []string{"latex"}}))
	for clinic, want := range map[string]int{storetest.Clinic: 3, clinicB: 1} {
		page, err := s.Pull(t.Context(), clinic, 0, 10)
		if err != nil || len(page.Changes) != want {
			t.Errorf("clinic %s pulled %d changes (%v), want %d", clinic, len(page.Changes), err, want)
		}
	}
	var conflicts map[string]int
	conflictRows, err := pool.Query(t.Context(), "SELECT clinic_id::text, count(*) FROM conflicts GROUP BY clinic_id")
	if err != nil {
		t.Fatal(err)
	}
	for conflictRows.Next() {
		var clinic string
		var n int
		if err := conflictRows.Scan(&clinic, &n); err != nil {
			t.Fatal(err)
		}
		if conflicts == nil {
			conflicts = map[string]int{}
		}
		conflicts[clinic] = n
	}
	conflictRows.Close()
	if len(conflicts) != 1 || conflicts[storetest.Clinic] != 1 {
		t.Errorf("conflicts per clinic = %v, want one in clinic A only", conflicts)
	}
}

func TestPullCursorsAreCheckedPerClinic(t *testing.T) {
	s := storetest.New(t)
	if err := s.CreateClinic(t.Context(), clinicB, "Hilltop"); err != nil {
		t.Fatal(err)
	}
	seedPatients(t, s, 3)
	all, err := s.Pull(t.Context(), storetest.Clinic, 0, 10)
	if err != nil || len(all.Changes) != 3 {
		t.Fatalf("clinic A: %+v, %v", all, err)
	}
	if _, err := s.Pull(t.Context(), clinicB, all.Changes[2].Seq, 10); !errors.Is(err, store.ErrCursorAhead) {
		t.Errorf("clinic B with a cursor beyond its own log: err = %v, want ErrCursorAhead", err)
	}
}

// TestClinicsPushInParallel holds clinic A's push lock in an open
// transaction and checks that clinic B can still push while clinic A waits.
func TestClinicsPushInParallel(t *testing.T) {
	s, pool := storetest.NewWithPool(t)
	if err := s.CreateClinic(t.Context(), clinicB, "Hilltop"); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	// The same key as the store's push lock for clinic A.
	if _, err := tx.Exec(t.Context(), "SELECT pg_advisory_xact_lock($1, hashtext($2))", int32(0x6673796e), storetest.Clinic); err != nil {
		t.Fatal(err)
	}

	var b builder
	newCreate := func(n int) json.RawMessage {
		return b.mutation(t, "patient", fmt.Sprintf("01a23e22-d580-7000-8000-%012x", 100+n), "create",
			hlcAt(baseWall, n, deviceA), map[string]any{"given_name": "P", "family_name": "Q", "sex": "unknown"})
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := s.Push(ctx, clinicB, deviceA, []json.RawMessage{newCreate(1)}); err != nil {
		t.Fatalf("clinic B push while clinic A is locked: %v", err)
	}

	blocked, cancelBlocked := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancelBlocked()
	var wg sync.WaitGroup
	var blockedErr error
	wg.Go(func() {
		_, blockedErr = s.Push(blocked, storetest.Clinic, deviceA, []json.RawMessage{newCreate(2)})
	})
	wg.Wait()
	if blockedErr == nil {
		t.Error("a clinic A push did not wait for clinic A's lock")
	}
}
