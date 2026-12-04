package domain

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
)

func TestApplyLWW(t *testing.T) {
	older := hlc.MustParse("1796342400000:00000:device-a")
	newer := hlc.MustParse("1796342400000:00001:device-a")
	clocks := FieldClocks{"given_name": newer}

	won := ApplyLWW(clocks, map[string]any{"given_name": "Old", "village": "Riverside"}, older)

	if want := map[string]any{"village": "Riverside"}; !reflect.DeepEqual(won, want) {
		t.Errorf("won = %v, want %v", won, want)
	}
	if clocks["given_name"] != newer || clocks["village"] != older {
		t.Errorf("clocks = %v", clocks)
	}

	if won := ApplyLWW(clocks, map[string]any{"village": "Hilltop"}, older); len(won) != 0 {
		t.Errorf("re-applying an equal timestamp won %v, want nothing", won)
	}
}

type write struct {
	ts     hlc.Timestamp
	fields map[string]any
}

type replica struct {
	values map[string]any
	clocks FieldClocks
}

func (r *replica) apply(w write) {
	maps.Copy(r.values, ApplyLWW(r.clocks, w.fields, w.ts))
}

// TestApplyLWWConverges simulates replicas that receive the same writes in
// different orders, some of them more than once, and checks that they all end
// in the same state, equal to the state built from the highest write per
// field.
func TestApplyLWWConverges(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	fieldNames := []string{"given_name", "family_name", "village", "phone"}
	nodes := []string{"device-a", "device-b", "device-c"}

	for run := range 300 {
		writes := make([]write, 1+r.IntN(30))
		// Real clocks never issue the same timestamp twice, and convergence
		// depends on that, so the generated timestamps are unique.
		used := map[hlc.Timestamp]bool{}
		for i := range writes {
			fields := map[string]any{}
			for _, name := range fieldNames {
				if r.IntN(2) == 0 {
					fields[name] = fmt.Sprintf("%s-%d", name, r.IntN(5))
				}
			}
			// A narrow range of walls and counters makes ties on wall and
			// counter common, so the node tiebreak is exercised.
			ts := hlc.Timestamp{Wall: 1_796_342_400_000 + r.Int64N(3), Counter: r.IntN(3), Node: nodes[r.IntN(len(nodes))]}
			for used[ts] {
				ts.Counter++
			}
			used[ts] = true
			writes[i] = write{ts: ts, fields: fields}
		}

		// The expected state: for each field, the value of the highest write.
		want := replica{values: map[string]any{}, clocks: FieldClocks{}}
		for _, w := range writes {
			for name, value := range w.fields {
				if current, ok := want.clocks[name]; !ok || w.ts.After(current) {
					want.clocks[name], want.values[name] = w.ts, value
				}
			}
		}

		for rep := range 5 {
			got := replica{values: map[string]any{}, clocks: FieldClocks{}}
			order := r.Perm(len(writes))
			for _, i := range order {
				got.apply(writes[i])
				if r.IntN(4) == 0 { // duplicate delivery
					got.apply(writes[i])
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("run %d replica %d diverged\n got %v\nwant %v", run, rep, got, want)
			}
		}
	}
}
