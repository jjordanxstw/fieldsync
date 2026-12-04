package domain

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
)

func patientEntity(t testing.TB) *Entity {
	t.Helper()
	e, ok := LookupEntity("patient")
	if !ok {
		t.Fatal("no patient entity")
	}
	return e
}

func TestSetOpMarshalJSON(t *testing.T) {
	tests := []struct {
		op   SetOp
		want string
	}{
		{SetOp{Add: []string{"a"}}, `{"add":["a"]}`},
		{SetOp{Remove: []string{"b"}}, `{"remove":["b"]}`},
		{SetOp{Add: []string{"a"}, Remove: []string{"b"}}, `{"add":["a"],"remove":["b"]}`},
		{SetOp{Add: []string{}}, `{}`},
	}
	for _, tt := range tests {
		got, err := json.Marshal(tt.op)
		if err != nil || string(got) != tt.want {
			t.Errorf("Marshal(%+v) = %s, %v; want %s", tt.op, got, err, tt.want)
		}
	}
}

func TestSameValue(t *testing.T) {
	tests := []struct {
		a, b any
		want bool
	}{
		{nil, nil, true},
		{"x", "x", true},
		{"x", "y", false},
		{int64(72), int64(72), true},
		{[]string{"a", "b"}, []string{"b", "a"}, true},
		{[]string{"a", "b"}, []string{"a", "c"}, false},
		{[]string{"a"}, []string{"a", "a"}, false},
		{[]string{}, nil, false},
		{nil, []string{}, false},
		{[]string{}, []string{}, true},
		{"a", []string{"a"}, false},
	}
	for _, tt := range tests {
		if got := SameValue(tt.a, tt.b); got != tt.want {
			t.Errorf("SameValue(%#v, %#v) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestItemTagsItemsAreInCodePointOrder(t *testing.T) {
	ts := hlc.MustParse("1796342400000:00000:a")
	tags := ItemTags{"b": {ts}, "B": {ts}, "ก": {ts}, "😀": {ts}, "Ａ": {ts}}
	if got, want := tags.Items(), []string{"B", "b", "ก", "Ａ", "😀"}; !slices.Equal(got, want) {
		t.Errorf("Items() = %q, want %q", got, want)
	}
	if got := (ItemTags{}).Items(); got == nil || len(got) != 0 {
		t.Errorf("empty Items() = %#v, want an empty, non-nil slice", got)
	}
}

func TestApplyIgnoresUnknownFieldsAndReportsEmptyEffects(t *testing.T) {
	e := patientEntity(t)
	s := NewState()
	ts := hlc.MustParse("1796342400000:00000:a")
	eff := Apply(e, s, Write{HLC: ts, Fields: map[string]any{"pulse_bpm": int64(72)}})
	if !eff.Empty() || len(s.Values) != 0 {
		t.Errorf("unknown field changed the state: %+v, %+v", eff, s)
	}
	eff = Apply(e, s, Write{HLC: ts, Fields: map[string]any{"village": "Riverside"}})
	if eff.Empty() || s.Values["village"] != "Riverside" {
		t.Errorf("Apply() = %+v, state %+v", eff, s)
	}
}

func TestDecodeValue(t *testing.T) {
	e := patientEntity(t)
	tags, _ := e.Field("tags")
	got, err := DecodeValue(tags, json.RawMessage(`["follow-up"]`))
	if err != nil || !slices.Equal(got.([]string), []string{"follow-up"}) {
		t.Errorf("DecodeValue(tags) = %#v, %v", got, err)
	}
	sex, _ := e.Field("sex")
	if _, err := DecodeValue(sex, json.RawMessage(`"F"`)); err == nil {
		t.Error("DecodeValue accepted an invalid enum value")
	}
}

// historyWrite is a write together with the writes its device had seen when
// it made it (its causal past, by index).
type historyWrite struct {
	w    Write
	seen map[int]bool
}

// randomHistory simulates devices that edit allergies and tags while seeing
// only part of each other's writes. Every allergies value is distinct, and
// every write's HLC is above everything its device had seen, as a real clock
// guarantees.
func randomHistory(r *rand.Rand, e *Entity) []historyWrite {
	const devices = 3
	var history []historyWrite
	lastWall := make([]int64, devices)
	own := make([][]int, devices)
	items := []string{"follow-up", "home-visit", "hypertension", "pregnant"}

	for i := range 2 + r.IntN(14) {
		dev := r.IntN(devices)
		seen := map[int]bool{}
		var visit func(j int)
		visit = func(j int) {
			if seen[j] {
				return
			}
			seen[j] = true
			for k := range history[j].seen {
				visit(k)
			}
		}
		for _, j := range own[dev] {
			visit(j)
		}
		for j := range history {
			if r.IntN(3) == 0 {
				visit(j)
			}
		}

		view := NewState()
		wall := lastWall[dev]
		for j := range history {
			if seen[j] {
				Apply(e, view, history[j].w)
				wall = max(wall, history[j].w.HLC.Wall)
			}
		}
		wall += 1 + int64(r.IntN(3))
		lastWall[dev] = wall
		w := Write{
			HLC:    hlc.Timestamp{Wall: wall, Node: fmt.Sprintf("device-%d", dev)},
			Fields: map[string]any{},
			Base:   map[string][]hlc.Timestamp{},
		}

		if r.IntN(3) > 0 {
			w.Fields["allergies"] = []string{fmt.Sprintf("allergen-%d", i)}
			var base []hlc.Timestamp
			if clock, ok := view.Clocks["allergies"]; ok {
				base = append(base, clock)
			}
			if open := view.Conflicts["allergies"]; open != nil && r.IntN(2) == 0 {
				for _, c := range open { // a resolution
					if !slices.Contains(base, c.HLC) {
						base = append(base, c.HLC)
					}
				}
			}
			w.Base["allergies"] = base
		}
		if r.IntN(2) == 0 {
			var op SetOp
			var base []hlc.Timestamp
			for _, item := range items {
				switch tags, present := view.Tags["tags"][item]; {
				case present && r.IntN(3) == 0:
					op.Remove = append(op.Remove, item)
					base = append(base, tags...)
				case !present && r.IntN(3) == 0:
					op.Add = append(op.Add, item)
				}
			}
			if len(op.Add)+len(op.Remove) > 0 {
				w.Fields["tags"] = op
				w.Base["tags"] = base
			}
		}
		if len(w.Fields) == 0 {
			w.Fields["village"] = fmt.Sprintf("village-%d", i)
		}
		history = append(history, historyWrite{w: w, seen: seen})
		own[dev] = append(own[dev], i)
	}
	return history
}

// causalOrder returns a random delivery order in which every write comes
// after the writes its device had seen.
func causalOrder(r *rand.Rand, history []historyWrite) []int {
	var order []int
	delivered := map[int]bool{}
	for len(order) < len(history) {
		var ready []int
		for i, hw := range history {
			if delivered[i] {
				continue
			}
			ok := true
			for j := range hw.seen {
				ok = ok && delivered[j]
			}
			if ok {
				ready = append(ready, i)
			}
		}
		next := ready[r.IntN(len(ready))]
		delivered[next] = true
		order = append(order, next)
	}
	return order
}

func encodeState(t *testing.T, s *State) string {
	t.Helper()
	raw, err := json.Marshal(stateToJSON(s))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestApplyIsOrderIndependent checks that replicas receiving the same writes
// in different causal orders end in the same state, conflicts and item tags
// included, when no two writes set the same value. It also checks the state
// against direct definitions: the value is the newest write, and an item is
// in the set while one of its additions has not been cancelled.
func TestApplyIsOrderIndependent(t *testing.T) {
	e := patientEntity(t)
	r := rand.New(rand.NewPCG(11, 12))
	conflicted, tagged := 0, 0
	for run := range 400 {
		history := randomHistory(r, e)

		var want string
		for rep := range 4 {
			s := NewState()
			for _, i := range causalOrder(r, history) {
				Apply(e, s, history[i].w)
				if rep == 0 && r.IntN(5) == 0 { // duplicate delivery changes nothing
					if eff := Apply(e, s, history[i].w); !eff.Empty() {
						t.Fatalf("run %d: re-applying write %d changed %+v", run, i, eff)
					}
				}
			}
			got := encodeState(t, s)
			if rep == 0 {
				want = got
				checkDefinitions(t, run, history, s)
				if len(s.Conflicts) > 0 {
					conflicted++
				}
				if len(s.Tags) > 0 {
					tagged++
				}
			} else if got != want {
				t.Fatalf("run %d: replicas diverged\n got %s\nwant %s", run, got, want)
			}
		}
	}
	// Guard against a generator that never reaches the interesting cases.
	if conflicted < 50 || tagged < 50 {
		t.Errorf("only %d runs ended with a conflict and %d with tags", conflicted, tagged)
	}
}

func checkDefinitions(t *testing.T, run int, history []historyWrite, s *State) {
	t.Helper()
	var newest *Write
	adds := map[string][]hlc.Timestamp{}
	cancelled := map[string]map[hlc.Timestamp]bool{}
	for i := range history {
		w := &history[i].w
		if _, ok := w.Fields["allergies"]; ok && (newest == nil || w.HLC.After(newest.HLC)) {
			newest = w
		}
		if op, ok := w.Fields["tags"].(SetOp); ok {
			for _, item := range op.Add {
				adds[item] = append(adds[item], w.HLC)
			}
			for _, item := range op.Remove {
				if cancelled[item] == nil {
					cancelled[item] = map[hlc.Timestamp]bool{}
				}
				for _, tag := range w.Base["tags"] {
					cancelled[item][tag] = true
				}
			}
		}
	}
	if newest != nil && !SameValue(s.Values["allergies"], newest.Fields["allergies"]) {
		t.Fatalf("run %d: allergies = %v, want the newest write %v", run, s.Values["allergies"], newest.Fields["allergies"])
	}
	if open := s.Conflicts["allergies"]; open != nil && open[len(open)-1].HLC != newest.HLC {
		t.Fatalf("run %d: the newest write %s is not the last candidate of %+v", run, newest.HLC, open)
	}
	var wantItems []string
	for item, tags := range adds {
		for _, tag := range tags {
			if !cancelled[item][tag] {
				wantItems = append(wantItems, item)
				break
			}
		}
	}
	slices.Sort(wantItems)
	if got, _ := s.Values["tags"].([]string); len(adds) > 0 && !slices.Equal(got, wantItems) {
		t.Fatalf("run %d: tags = %q, want %q", run, got, wantItems)
	}
}
