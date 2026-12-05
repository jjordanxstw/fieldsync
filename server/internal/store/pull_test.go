package store_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/jjordanxstw/fieldsync/server/internal/store"
	"github.com/jjordanxstw/fieldsync/server/internal/store/storetest"
)

// seedPatients pushes n patient creates and returns their mutation IDs in
// push order.
func seedPatients(t *testing.T, s *store.Store, n int) []string {
	t.Helper()
	var b builder
	mutations := make([]json.RawMessage, n)
	for i := range mutations {
		id := fmt.Sprintf("01a23e22-d580-7000-8000-%012x", i+1)
		mutations[i] = b.mutation(t, "patient", id, "create", hlcAt(baseWall, i, deviceA),
			map[string]any{"given_name": fmt.Sprintf("P%d", i), "family_name": "Q", "sex": "unknown"})
	}
	ids := make([]string, n)
	for i, r := range push(t, s, deviceA, mutations...) {
		ids[i] = r.MutationID
	}
	return ids
}

func TestPullPagesThroughTheChangeLog(t *testing.T) {
	s := storetest.New(t)
	ids := seedPatients(t, s, 5)

	var got []string
	var cursor int64
	pages := 0
	for {
		page, err := s.Pull(t.Context(), storetest.Clinic, cursor, 2)
		if err != nil {
			t.Fatalf("Pull(%d) error = %v", cursor, err)
		}
		pages++
		for _, c := range page.Changes {
			if c.Seq <= cursor {
				t.Fatalf("change %d is not after cursor %d", c.Seq, cursor)
			}
			got = append(got, c.MutationID)
			cursor = c.Seq
		}
		if !page.HasMore {
			break
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(ids) {
		t.Errorf("pulled %v, want %v", got, ids)
	}
	if pages != 3 {
		t.Errorf("took %d pages, want 3", pages)
	}
}

func TestPullReturnsChangeContents(t *testing.T) {
	s := storetest.New(t)
	var b builder
	h := hlcAt(baseWall, 0, deviceA)
	push(t, s, deviceA, createPatient(t, &b, h))

	page, err := s.Pull(t.Context(), storetest.Clinic, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Changes) != 1 || page.HasMore {
		t.Fatalf("page = %+v", page)
	}
	c := page.Changes[0]
	if c.Entity != "patient" || c.EntityID != patientID || c.Op != "create" || c.HLC != h {
		t.Errorf("change = %+v", c)
	}
	var fields map[string]any
	if err := json.Unmarshal(c.Fields, &fields); err != nil {
		t.Fatalf("fields are not a JSON object: %v", err)
	}
	if fields["family_name"] != "Okafor" || fmt.Sprint(fields["allergies"]) != "[penicillin]" {
		t.Errorf("fields = %v", fields)
	}
}

func TestPullAtTheEndOfTheLog(t *testing.T) {
	s := storetest.New(t)

	page, err := s.Pull(t.Context(), storetest.Clinic, 0, 10)
	if err != nil || len(page.Changes) != 0 || page.HasMore {
		t.Fatalf("empty log: page = %+v, err = %v", page, err)
	}

	seedPatients(t, s, 2)
	all, err := s.Pull(t.Context(), storetest.Clinic, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	last := all.Changes[len(all.Changes)-1].Seq
	page, err = s.Pull(t.Context(), storetest.Clinic, last, 10)
	if err != nil || len(page.Changes) != 0 || page.HasMore {
		t.Errorf("at the end: page = %+v, err = %v", page, err)
	}

	if _, err := s.Pull(t.Context(), storetest.Clinic, last+1, 10); !errors.Is(err, store.ErrCursorAhead) {
		t.Errorf("past the end: err = %v, want ErrCursorAhead", err)
	}
}

func TestPullRejectsInvalidRanges(t *testing.T) {
	s := storetest.New(t)
	if _, err := s.Pull(t.Context(), storetest.Clinic, -1, 10); err == nil {
		t.Error("negative cursor accepted")
	}
	if _, err := s.Pull(t.Context(), storetest.Clinic, 0, 0); err == nil {
		t.Error("zero limit accepted")
	}
}
