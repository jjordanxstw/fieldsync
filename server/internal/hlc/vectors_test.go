package hlc

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// vectorFile is shared with the TypeScript implementation in mobile/.
var vectorFile = filepath.Join("..", "..", "..", "testdata", "hlc-vectors.json")

type hlcVectors struct {
	MaxWall    int64 `json:"max_wall"`
	MaxCounter int   `json:"max_counter"`
	Valid      []struct {
		HLC     string `json:"hlc"`
		Wall    int64  `json:"wall"`
		Counter int    `json:"counter"`
		Node    string `json:"node"`
	} `json:"valid"`
	Invalid []struct {
		HLC    string `json:"hlc"`
		Reason string `json:"reason"`
	} `json:"invalid"`
	Compare []struct {
		A      string `json:"a"`
		B      string `json:"b"`
		Result int    `json:"result"`
	} `json:"compare"`
	Clocks []struct {
		Name       string `json:"name"`
		Node       string `json:"node"`
		MaxDriftMS int64  `json:"max_drift_ms"`
		Initial    string `json:"initial"`
		Steps      []struct {
			Op       string `json:"op"`
			Physical int64  `json:"physical"`
			Remote   string `json:"remote"`
			Expect   string `json:"expect"`
			Error    string `json:"error"`
		} `json:"steps"`
	} `json:"clocks"`
}

func loadVectors(t *testing.T) hlcVectors {
	t.Helper()
	data, err := os.ReadFile(vectorFile)
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	var v hlcVectors
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("decode vectors: %v", err)
	}
	return v
}

func TestVectorLimits(t *testing.T) {
	v := loadVectors(t)
	if v.MaxWall != MaxWall {
		t.Errorf("MaxWall = %d, vectors say %d", MaxWall, v.MaxWall)
	}
	if v.MaxCounter != MaxCounter {
		t.Errorf("MaxCounter = %d, vectors say %d", MaxCounter, v.MaxCounter)
	}
}

func TestVectorValid(t *testing.T) {
	for _, tc := range loadVectors(t).Valid {
		t.Run(tc.HLC, func(t *testing.T) {
			got, err := Parse(tc.HLC)
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			want := Timestamp{Wall: tc.Wall, Counter: tc.Counter, Node: tc.Node}
			if got != want {
				t.Errorf("Parse() = %+v, want %+v", got, want)
			}
			if s := got.String(); s != tc.HLC {
				t.Errorf("String() = %q, want %q", s, tc.HLC)
			}
		})
	}
}

func TestVectorInvalid(t *testing.T) {
	for _, tc := range loadVectors(t).Invalid {
		t.Run(tc.Reason, func(t *testing.T) {
			_, err := Parse(tc.HLC)
			if !errors.Is(err, ErrInvalidTimestamp) {
				t.Fatalf("Parse(%q) error = %v, want ErrInvalidTimestamp", tc.HLC, err)
			}
		})
	}
}

func TestVectorCompare(t *testing.T) {
	for _, tc := range loadVectors(t).Compare {
		t.Run(tc.A+" vs "+tc.B, func(t *testing.T) {
			a, b := MustParse(tc.A), MustParse(tc.B)
			if got := a.Compare(b); got != tc.Result {
				t.Errorf("Compare() = %d, want %d", got, tc.Result)
			}
			if got := -b.Compare(a); got != tc.Result {
				t.Errorf("reversed Compare() = %d, want %d", got, tc.Result)
			}
			if got := compareStrings(tc.A, tc.B); got != tc.Result {
				t.Errorf("string comparison = %d, want %d", got, tc.Result)
			}
		})
	}
}

func TestVectorClocks(t *testing.T) {
	for _, sc := range loadVectors(t).Clocks {
		t.Run(sc.Name, func(t *testing.T) {
			var physical int64
			opts := []Option{
				WithMaxDrift(time.Duration(sc.MaxDriftMS) * time.Millisecond),
				WithPhysicalClock(func() int64 { return physical }),
			}
			if sc.Initial != "" {
				opts = append(opts, WithLast(MustParse(sc.Initial)))
			}
			clock, err := NewClock(sc.Node, opts...)
			if err != nil {
				t.Fatalf("NewClock() error = %v", err)
			}

			for i, step := range sc.Steps {
				physical = step.Physical
				var got Timestamp
				switch step.Op {
				case "now":
					got, err = clock.Now()
				case "recv":
					got, err = clock.Recv(MustParse(step.Remote))
				default:
					t.Fatalf("step %d: unknown op %q", i, step.Op)
				}

				if step.Error != "" {
					if want := vectorError(t, step.Error); !errors.Is(err, want) {
						t.Fatalf("step %d (%s): error = %v, want %v", i, step.Op, err, want)
					}
					continue
				}
				if err != nil {
					t.Fatalf("step %d (%s): unexpected error %v", i, step.Op, err)
				}
				if got.String() != step.Expect {
					t.Fatalf("step %d (%s): got %s, want %s", i, step.Op, got, step.Expect)
				}
			}
		})
	}
}

func vectorError(t *testing.T, name string) error {
	t.Helper()
	switch name {
	case "clock_drift":
		return ErrClockDrift
	case "counter_overflow":
		return ErrCounterOverflow
	default:
		t.Fatalf("unknown error name %q in vectors", name)
		return nil
	}
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}
