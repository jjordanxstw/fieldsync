package hlc

import (
	"errors"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"time"
)

const baseWall int64 = 1_796_342_400_000

func fixedClock(t *testing.T, node string, physical *int64, opts ...Option) *Clock {
	t.Helper()
	opts = append([]Option{WithPhysicalClock(func() int64 { return *physical })}, opts...)
	c, err := NewClock(node, opts...)
	if err != nil {
		t.Fatalf("NewClock() error = %v", err)
	}
	return c
}

func TestNewClockRejectsBadInput(t *testing.T) {
	tests := []struct {
		name string
		node string
		opts []Option
	}{
		{name: "empty node", node: ""},
		{name: "node with colon", node: "a:b"},
		{name: "negative drift", node: "a", opts: []Option{WithMaxDrift(-time.Second)}},
		{name: "nil physical clock", node: "a", opts: []Option{WithPhysicalClock(nil)}},
		{name: "last from another node", node: "a", opts: []Option{WithLast(MustParse("1796342400000:00000:b"))}},
		{name: "invalid last", node: "a", opts: []Option{WithLast(Timestamp{Wall: -1, Node: "a"})}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewClock(tt.node, tt.opts...); err == nil {
				t.Fatal("NewClock() succeeded, want an error")
			}
		})
	}
}

func TestClockDefaultsToSystemTime(t *testing.T) {
	c, err := NewClock("server")
	if err != nil {
		t.Fatalf("NewClock() error = %v", err)
	}
	before := time.Now().UnixMilli()
	ts, err := c.Now()
	if err != nil {
		t.Fatalf("Now() error = %v", err)
	}
	after := time.Now().UnixMilli()
	if ts.Wall < before || ts.Wall > after {
		t.Errorf("Now().Wall = %d, want between %d and %d", ts.Wall, before, after)
	}
	if c.Node() != "server" || c.Last() != ts {
		t.Errorf("Node() = %q, Last() = %v; want server and %v", c.Node(), c.Last(), ts)
	}
}

func TestRecvRejectsInvalidRemote(t *testing.T) {
	physical := baseWall
	c := fixedClock(t, "a", &physical)
	if _, err := c.Recv(Timestamp{}); !errors.Is(err, ErrInvalidTimestamp) {
		t.Errorf("Recv(zero) error = %v, want ErrInvalidTimestamp", err)
	}
}

func TestClockRejectsWallBeyondRange(t *testing.T) {
	physical := MaxWall + 1
	c := fixedClock(t, "a", &physical)
	if _, err := c.Now(); !errors.Is(err, ErrInvalidTimestamp) {
		t.Errorf("Now() error = %v, want ErrInvalidTimestamp", err)
	}
}

func TestDriftErrorIsDescriptive(t *testing.T) {
	physical := baseWall
	c := fixedClock(t, "server", &physical, WithMaxDrift(time.Minute))
	remote := Timestamp{Wall: baseWall + 2*time.Minute.Milliseconds(), Node: "device"}
	_, err := c.Recv(remote)
	if !errors.Is(err, ErrClockDrift) {
		t.Fatalf("Recv() error = %v, want ErrClockDrift", err)
	}
	if want := "120000 ms ahead, the limit is 60000 ms"; !strings.Contains(err.Error(), want) {
		t.Errorf("error %q does not mention %q", err, want)
	}
}

// TestClockProperties drives clocks with random physical times (including
// clocks that jump backwards) and random received timestamps, and checks the
// HLC guarantees after every step.
func TestClockProperties(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	for run := range 200 {
		physical := baseWall
		c := fixedClock(t, "local", &physical, WithMaxDrift(time.Minute))
		var last Timestamp

		for step := range 300 {
			physical += r.Int64N(21) - 10 // the physical clock may go backwards

			var got Timestamp
			var err error
			if r.IntN(3) == 0 {
				remote := Timestamp{
					Wall:    physical + r.Int64N(2*time.Minute.Milliseconds()) - time.Minute.Milliseconds()/2,
					Counter: r.IntN(50),
					Node:    "remote",
				}
				got, err = c.Recv(remote)
				if remote.Wall > physical+time.Minute.Milliseconds() {
					if !errors.Is(err, ErrClockDrift) {
						t.Fatalf("run %d step %d: Recv(%s) error = %v, want ErrClockDrift", run, step, remote, err)
					}
					if c.Last() != last && !last.IsZero() {
						t.Fatalf("run %d step %d: rejected Recv changed the clock", run, step)
					}
					continue
				}
				if err == nil && !got.After(remote) {
					t.Fatalf("run %d step %d: Recv(%s) = %s, not after the remote", run, step, remote, got)
				}
			} else {
				got, err = c.Now()
			}
			if err != nil {
				t.Fatalf("run %d step %d: unexpected error %v", run, step, err)
			}
			if !got.After(last) {
				t.Fatalf("run %d step %d: %s is not after the previous timestamp %s", run, step, got, last)
			}
			if got.Wall < physical {
				t.Fatalf("run %d step %d: wall %d is behind physical time %d", run, step, got.Wall, physical)
			}
			last = got
		}
	}
}

func TestClockIsSafeForConcurrentUse(t *testing.T) {
	c, err := NewClock("server")
	if err != nil {
		t.Fatalf("NewClock() error = %v", err)
	}
	const workers, perWorker = 8, 500
	results := make(chan Timestamp, workers*perWorker)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for range perWorker {
				ts, err := c.Now()
				if err != nil {
					t.Errorf("Now() error = %v", err)
					return
				}
				results <- ts
			}
		})
	}
	wg.Wait()
	close(results)

	seen := make(map[Timestamp]bool, workers*perWorker)
	for ts := range results {
		if seen[ts] {
			t.Fatalf("timestamp %s issued twice", ts)
		}
		seen[ts] = true
	}
}
