package domain

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
)

// mergeVectorFile is shared with the TypeScript implementation in mobile/.
var mergeVectorFile = filepath.Join("..", "..", "..", "testdata", "merge-vectors.json")

type candidateJSON struct {
	HLC   hlc.Timestamp   `json:"hlc"`
	Value json.RawMessage `json:"value"`
}

type stateJSON struct {
	Values    map[string]json.RawMessage            `json:"values"`
	Clocks    map[string]hlc.Timestamp              `json:"clocks"`
	ItemTags  map[string]map[string][]hlc.Timestamp `json:"item_tags"`
	Conflicts map[string][]candidateJSON            `json:"conflicts"`
}

type mergeVectors struct {
	Entity string `json:"entity"`
	Cases  []struct {
		Name  string    `json:"name"`
		State stateJSON `json:"state"`
		Steps []struct {
			Write struct {
				HLC    hlc.Timestamp              `json:"hlc"`
				Fields map[string]json.RawMessage `json:"fields"`
				Base   map[string][]hlc.Timestamp `json:"base"`
			} `json:"write"`
			Change json.RawMessage `json:"change"`
		} `json:"steps"`
		Final json.RawMessage `json:"final"`
	} `json:"cases"`
}

func TestMergeVectors(t *testing.T) {
	data, err := os.ReadFile(mergeVectorFile)
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	var vectors mergeVectors
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatalf("decode vectors: %v", err)
	}
	e, ok := LookupEntity(vectors.Entity)
	if !ok {
		t.Fatalf("unknown entity %q", vectors.Entity)
	}
	if len(vectors.Cases) == 0 {
		t.Fatal("no cases")
	}

	for _, tc := range vectors.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			s := decodeState(t, e, tc.State)
			for i, step := range tc.Steps {
				w := Write{HLC: step.Write.HLC, Fields: map[string]any{}, Base: step.Write.Base}
				for name, raw := range step.Write.Fields {
					f, ok := e.Field(name)
					if !ok {
						t.Fatalf("step %d: unknown field %q", i, name)
					}
					value, verr := parseValue(f, raw, OpUpdate)
					if verr != nil {
						t.Fatalf("step %d: %v", i, verr)
					}
					w.Fields[name] = value
				}
				eff := Apply(e, s, w)
				assertJSON(t, "step change", changeJSON(&eff), step.Change)
			}
			assertJSON(t, "final state", stateToJSON(s), tc.Final)
		})
	}
}

func decodeState(t *testing.T, e *Entity, in stateJSON) *State {
	t.Helper()
	s := NewState()
	decode := func(name string, raw json.RawMessage) any {
		f, ok := e.Field(name)
		if !ok {
			t.Fatalf("unknown field %q", name)
		}
		v, err := DecodeValue(f, raw)
		if err != nil {
			t.Fatalf("decode %s: %v", name, err)
		}
		return v
	}
	for name, raw := range in.Values {
		s.Values[name] = decode(name, raw)
	}
	for name, ts := range in.Clocks {
		s.Clocks[name] = ts
	}
	for name, tags := range in.ItemTags {
		s.Tags[name] = ItemTags(tags)
	}
	for name, candidates := range in.Conflicts {
		for _, c := range candidates {
			s.Conflicts[name] = append(s.Conflicts[name], Candidate{HLC: c.HLC, Value: decode(name, c.Value)})
		}
	}
	return s
}

// changeJSON returns the change a write produces, as it appears in the
// vectors and on the wire, or nil if the write changed nothing.
func changeJSON(eff *Effect) any {
	if eff.Empty() {
		return nil
	}
	change := map[string]any{"fields": eff.Fields}
	if len(eff.Base) > 0 {
		change["base"] = eff.Base
	}
	if len(eff.Conflicts) > 0 {
		change["conflicts"] = eff.Conflicts
	}
	return change
}

func stateToJSON(s *State) any {
	return map[string]any{
		"values":    s.Values,
		"clocks":    s.Clocks,
		"item_tags": s.Tags,
		"conflicts": s.Conflicts,
	}
}

// assertJSON compares a value with expected JSON after encoding both, so map
// order and number types do not matter.
func assertJSON(t *testing.T, what string, got any, want json.RawMessage) {
	t.Helper()
	gotRaw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("%s: encode: %v", what, err)
	}
	var gotValue, wantValue any
	if err := json.Unmarshal(gotRaw, &gotValue); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(want, &wantValue); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Errorf("%s\n got %s\nwant %s", what, gotRaw, want)
	}
}
