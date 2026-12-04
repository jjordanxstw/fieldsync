package hlc

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"
)

const nodeAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-"

func randomTimestamp(r *rand.Rand) Timestamp {
	node := make([]byte, 1+r.IntN(MaxNodeLen))
	for i := range node {
		node[i] = nodeAlphabet[r.IntN(len(nodeAlphabet))]
	}
	// Bias towards small ranges so that equal walls and counters are common.
	wall := r.Int64N(MaxWall + 1)
	if r.IntN(2) == 0 {
		wall = 1_796_342_400_000 + r.Int64N(3)
	}
	counter := r.IntN(MaxCounter + 1)
	if r.IntN(2) == 0 {
		counter = r.IntN(3)
	}
	return Timestamp{Wall: wall, Counter: counter, Node: string(node)}
}

func TestStringParseRoundTrip(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 5000 {
		ts := randomTimestamp(r)
		got, err := Parse(ts.String())
		if err != nil {
			t.Fatalf("Parse(%q) error = %v", ts, err)
		}
		if got != ts {
			t.Fatalf("round trip of %+v gave %+v", ts, got)
		}
	}
}

// TestStringOrderMatchesCompare checks the property the fixed-width format
// exists for: byte-wise string order equals timestamp order.
func TestStringOrderMatchesCompare(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for range 20000 {
		a, b := randomTimestamp(r), randomTimestamp(r)
		if r.IntN(4) == 0 {
			b.Wall = a.Wall
			if r.IntN(2) == 0 {
				b.Counter = a.Counter
			}
		}
		if got, want := strings.Compare(a.String(), b.String()), a.Compare(b); got != want {
			t.Fatalf("string order %d != Compare %d for %s and %s", got, want, a, b)
		}
	}
}

func TestValid(t *testing.T) {
	tests := []struct {
		name string
		ts   Timestamp
		want bool
	}{
		{name: "smallest", ts: Timestamp{Node: "a"}, want: true},
		{name: "largest", ts: Timestamp{Wall: MaxWall, Counter: MaxCounter, Node: strings.Repeat("z", MaxNodeLen)}, want: true},
		{name: "zero value", ts: Timestamp{}, want: false},
		{name: "negative wall", ts: Timestamp{Wall: -1, Node: "a"}, want: false},
		{name: "wall too large", ts: Timestamp{Wall: MaxWall + 1, Node: "a"}, want: false},
		{name: "negative counter", ts: Timestamp{Counter: -1, Node: "a"}, want: false},
		{name: "counter too large", ts: Timestamp{Counter: MaxCounter + 1, Node: "a"}, want: false},
		{name: "node with colon", ts: Timestamp{Node: "a:b"}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.ts.Valid(); got != tt.want {
				t.Errorf("Valid() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIsZeroAndAfter(t *testing.T) {
	if !(Timestamp{}).IsZero() {
		t.Error("zero Timestamp: IsZero() = false")
	}
	a := MustParse("1796342400000:00000:a")
	b := MustParse("1796342400000:00001:a")
	if a.IsZero() {
		t.Error("non-zero Timestamp: IsZero() = true")
	}
	if !b.After(a) || a.After(b) || a.After(a) {
		t.Error("After() does not follow Compare()")
	}
}

func TestJSONRoundTrip(t *testing.T) {
	type wrapper struct {
		HLC Timestamp `json:"hlc"`
	}
	in := wrapper{HLC: MustParse("1796342400000:00042:device-a")}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	if want := `{"hlc":"1796342400000:00042:device-a"}`; string(data) != want {
		t.Errorf("Marshal() = %s, want %s", data, want)
	}
	var out wrapper
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if out != in {
		t.Errorf("Unmarshal() = %+v, want %+v", out, in)
	}
}

func TestJSONRejectsInvalid(t *testing.T) {
	var ts Timestamp
	if err := json.Unmarshal([]byte(`"1796342400000:0:a"`), &ts); !errors.Is(err, ErrInvalidTimestamp) {
		t.Errorf("Unmarshal() error = %v, want ErrInvalidTimestamp", err)
	}
	if _, err := json.Marshal(Timestamp{}); !errors.Is(err, ErrInvalidTimestamp) {
		t.Errorf("Marshal(zero) error = %v, want ErrInvalidTimestamp", err)
	}
}

func TestMustParsePanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("MustParse() of an invalid string did not panic")
		}
	}()
	MustParse("not an hlc")
}

func FuzzParse(f *testing.F) {
	f.Add("1796342400000:00042:device-a")
	f.Add("0000000000000:00000:a")
	f.Add("1796342400000:00000:")
	f.Add("1796342400000-00000-a")
	f.Fuzz(func(t *testing.T, s string) {
		ts, err := Parse(s)
		if err != nil {
			return
		}
		if !ts.Valid() {
			t.Fatalf("Parse(%q) returned invalid %+v", s, ts)
		}
		if ts.String() != s {
			t.Fatalf("Parse(%q).String() = %q", s, ts.String())
		}
	})
}
