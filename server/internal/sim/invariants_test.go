package sim

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jjordanxstw/fieldsync/server/internal/domain"
	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
)

// check verifies the end state of a run: every replica converged, the
// database holds what the merge rules produce for the writes in the order
// the server applied them, and every policy invariant holds.
func (w *world) check() {
	w.t.Helper()
	if len(w.net.rejected) > 0 {
		w.fatalf("the server rejected %d mutations; first: %+v", len(w.net.rejected), w.net.rejected[0])
	}
	for _, d := range w.devices {
		if len(d.outbox) > 0 {
			w.fatalf("device %s still has %d mutations to push", d.id, len(d.outbox))
		}
	}

	for i, clinic := range clinics {
		w.checkClinic(clinic, fmt.Sprintf("01a23933-6800-7000-8000-0000000000f%d", i))
	}
}

// checkClinic checks one clinic's end state. The clinics reuse each other's
// IDs, so a write that leaked from the other clinic would show up as a
// value no write of this clinic set.
func (w *world) checkClinic(clinic, observerID string) {
	w.t.Helper()
	// A device that never edited anything pulls the whole change log.
	observer, err := newDevice(observerID, clinic, 0, func() int64 { return w.now })
	if err != nil {
		w.t.Fatal(err)
	}
	if err := w.net.register(observer, w.codes[clinic]); err != nil {
		w.fatalf("register the observer of clinic %s: %v", clinic, err)
	}
	if err := w.sync(observer); err != nil {
		w.fatalf("observer sync: %v", err)
	}
	want := observer.records
	for _, d := range w.devices {
		if d.clinic == clinic {
			w.sameRecords("device "+d.id, d.records, want)
		}
	}

	var applied []*write
	prefix := writeKey(clinic, "")
	for _, key := range w.net.applied {
		if strings.HasPrefix(key, prefix) {
			wr := w.writes[key]
			if wr == nil {
				w.fatalf("the server applied unknown mutation %s", key)
			}
			applied = append(applied, wr)
		}
	}
	replay := map[string]*domain.State{}
	for _, wr := range applied {
		if replay[wr.entityID] == nil {
			replay[wr.entityID] = domain.NewState()
		}
		domain.Apply(patientEntity, replay[wr.entityID], domain.Write{HLC: wr.ts, Fields: wr.fields, Base: wr.base})
	}
	w.sameRecords("replay of the server's order for clinic "+clinic, replay, want)
	w.sameRecords("database of clinic "+clinic, w.loadDatabase(clinic), want)
	w.checkPolicies(want, applied)
}

// sameRecords fails with the first record that differs.
func (w *world) sameRecords(what string, got, want map[string]*domain.State) {
	w.t.Helper()
	if g, x := canonical(w.t, got), canonical(w.t, want); g != x {
		var gm, xm map[string]json.RawMessage
		_ = json.Unmarshal([]byte(g), &gm)
		_ = json.Unmarshal([]byte(x), &xm)
		for _, id := range slices.Sorted(maps.Keys(xm)) {
			if string(gm[id]) != string(xm[id]) {
				w.fatalf("%s differs from the observer on record %s\n got %s\nwant %s", what, id, gm[id], xm[id])
			}
		}
		w.fatalf("%s has records the observer does not have: %d vs %d", what, len(gm), len(xm))
	}
}

// loadDatabase reads every patient and open conflict of a clinic from
// PostgreSQL.
func (w *world) loadDatabase(clinic string) map[string]*domain.State {
	w.t.Helper()
	ctx := w.t.Context()
	out := map[string]*domain.State{}
	rows, err := w.pool.Query(ctx, "SELECT id::text, to_jsonb(p), field_hlcs, item_tags FROM patients p WHERE clinic_id = $1", clinic)
	if err != nil {
		w.t.Fatal(err)
	}
	for rows.Next() {
		var id string
		var columns map[string]json.RawMessage
		var clocks domain.FieldClocks
		var tags map[string]domain.ItemTags
		if err := rows.Scan(&id, &columns, &clocks, &tags); err != nil {
			w.t.Fatal(err)
		}
		s := domain.NewState()
		maps.Copy(s.Clocks, clocks)
		maps.Copy(s.Tags, tags)
		for name := range clocks {
			f, _ := patientEntity.Field(name)
			if s.Values[name], err = domain.DecodeValue(f, columns[name]); err != nil {
				w.t.Fatal(err)
			}
		}
		var column []string
		if err := json.Unmarshal(columns["tags"], &column); err != nil || !slices.Equal(column, s.Tags["tags"].Items()) {
			w.fatalf("patient %s: tags column %s does not match its item tags %v", id, columns["tags"], s.Tags["tags"].Items())
		}
		out[id] = s
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}

	conflicts, err := w.pool.Query(ctx,
		"SELECT entity_id::text, field, candidates FROM conflicts WHERE clinic_id = $1 AND entity = 'patient' AND resolved_by IS NULL", clinic)
	if err != nil {
		w.t.Fatal(err)
	}
	defer conflicts.Close()
	for conflicts.Next() {
		var id, field string
		var stored []struct {
			HLC   hlc.Timestamp   `json:"hlc"`
			Value json.RawMessage `json:"value"`
		}
		if err := conflicts.Scan(&id, &field, &stored); err != nil {
			w.t.Fatal(err)
		}
		f, _ := patientEntity.Field(field)
		for _, c := range stored {
			value, err := domain.DecodeValue(f, c.Value)
			if err != nil {
				w.t.Fatal(err)
			}
			out[id].Conflicts[field] = append(out[id].Conflicts[field], domain.Candidate{HLC: c.HLC, Value: value})
		}
	}
	if err := conflicts.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}

// checkPolicies checks each policy against its definition, using only the
// writes the server accepted (not the merge code):
//   - last-writer-wins: a field holds the value of its newest write;
//   - review required: every candidate is an accepted write, the newest
//     write is the last candidate, candidates differ, and every write is
//     either shown, a candidate, replaced by a writer who saw it, or
//     collapsed into an equal newer value that is itself accounted for;
//   - add-wins: an item is in the set while one of its additions has not
//     been cancelled by a removal whose writer saw it.
func (w *world) checkPolicies(records map[string]*domain.State, applied []*write) {
	w.t.Helper()
	byRecord := map[string][]*write{}
	for _, wr := range applied {
		byRecord[wr.entityID] = append(byRecord[wr.entityID], wr)
	}
	for id, s := range records {
		writes := byRecord[id]
		for _, f := range patientEntity.Fields {
			switch f.Policy {
			case domain.PolicyAddWins:
				w.checkAddWins(id, f.Name, s, writes)
			default:
				w.checkNewest(id, f.Name, s, writes)
			}
			if f.Policy == domain.PolicyReviewRequired {
				w.checkReview(id, f.Name, s, writes)
			}
		}
	}
}

func newestWrite(field string, writes []*write) *write {
	var newest *write
	for _, wr := range writes {
		if _, ok := wr.fields[field]; ok && (newest == nil || wr.ts.After(newest.ts)) {
			newest = wr
		}
	}
	return newest
}

func (w *world) checkNewest(id, field string, s *domain.State, writes []*write) {
	newest := newestWrite(field, writes)
	clock, hasClock := s.Clocks[field]
	switch {
	case newest == nil && hasClock:
		w.fatalf("patient %s: %s has a clock but no write set it", id, field)
	case newest == nil:
	case !hasClock || clock != newest.ts || !domain.SameValue(s.Values[field], newest.fields[field]):
		w.fatalf("patient %s: %s = %v at %v, want the newest write %v at %s",
			id, field, s.Values[field], clock, newest.fields[field], newest.ts)
	}
}

func (w *world) checkReview(id, field string, s *domain.State, writes []*write) {
	candidates := s.Conflicts[field]
	byHLC := map[hlc.Timestamp]*write{}
	var relevant []*write
	for _, wr := range writes {
		if _, ok := wr.fields[field]; ok {
			byHLC[wr.ts] = wr
			relevant = append(relevant, wr)
		}
	}
	for i, c := range candidates {
		wr := byHLC[c.HLC]
		if wr == nil || !domain.SameValue(wr.fields[field], c.Value) {
			w.fatalf("patient %s: candidate %s of %s is not an accepted write", id, c.HLC, field)
		}
		if i > 0 && !c.HLC.After(candidates[i-1].HLC) {
			w.fatalf("patient %s: candidates of %s are not in HLC order", id, field)
		}
		for _, other := range candidates[:i] {
			if domain.SameValue(other.Value, c.Value) {
				w.fatalf("patient %s: %s has two candidates with the value %v", id, field, c.Value)
			}
		}
	}
	if n := len(candidates); n > 0 && candidates[n-1].HLC != newestWrite(field, writes).ts {
		w.fatalf("patient %s: the newest write to %s is not the last candidate", id, field)
	}

	covered := map[hlc.Timestamp]bool{}
	if clock, ok := s.Clocks[field]; ok {
		covered[clock] = true
	}
	for _, c := range candidates {
		covered[c.HLC] = true
	}
	for i, wr := range relevant {
		for _, later := range relevant[i+1:] {
			if slices.Contains(later.base[field], wr.ts) {
				covered[wr.ts] = true
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for _, wr := range relevant {
			if covered[wr.ts] {
				continue
			}
			for _, other := range relevant {
				if covered[other.ts] && other.ts.After(wr.ts) && domain.SameValue(other.fields[field], wr.fields[field]) {
					covered[wr.ts], changed = true, true
					break
				}
			}
		}
	}
	for _, wr := range relevant {
		if !covered[wr.ts] {
			w.fatalf("patient %s: the write of %v to %s at %s was dropped without anyone seeing it",
				id, wr.fields[field], field, wr.ts)
		}
	}
}

func (w *world) checkAddWins(id, field string, s *domain.State, writes []*write) {
	adds := map[string][]hlc.Timestamp{}
	cancelled := map[string]map[hlc.Timestamp]bool{}
	for _, wr := range writes {
		set, ok := wr.fields[field].(domain.SetOp)
		if !ok {
			continue
		}
		for _, item := range set.Add {
			adds[item] = append(adds[item], wr.ts)
		}
		for _, item := range set.Remove {
			if cancelled[item] == nil {
				cancelled[item] = map[hlc.Timestamp]bool{}
			}
			for _, tag := range wr.base[field] {
				cancelled[item][tag] = true
			}
		}
	}
	want := domain.ItemTags{}
	for item, tags := range adds {
		for _, tag := range tags {
			if !cancelled[item][tag] {
				want[item] = append(want[item], tag)
			}
		}
		slices.SortFunc(want[item], hlc.Timestamp.Compare)
	}
	got := s.Tags[field]
	if !slices.Equal(got.Items(), want.Items()) {
		w.fatalf("patient %s: %s = %v, want %v", id, field, got.Items(), want.Items())
	}
	for item, tags := range want {
		if !slices.Equal(got[item], tags) {
			w.fatalf("patient %s: %s item %q has tags %v, want %v", id, field, item, got[item], tags)
		}
	}
}
