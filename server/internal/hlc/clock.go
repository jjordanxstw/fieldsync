package hlc

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

var (
	// ErrClockDrift is returned by Clock.Recv when a remote timestamp is further
	// ahead of the physical clock than the configured drift bound.
	ErrClockDrift = errors.New("hlc: remote timestamp is too far ahead of the physical clock")
	// ErrCounterOverflow is returned when the logical counter would exceed
	// MaxCounter. It clears once the physical clock moves past the clock's
	// wall time.
	ErrCounterOverflow = errors.New("hlc: logical counter overflow")
)

// Clock issues timestamps. It is safe for concurrent use.
type Clock struct {
	node     string
	maxDrift int64 // milliseconds; 0 disables the drift check
	physical func() int64

	mu      sync.Mutex
	wall    int64
	counter int
}

// Option configures a Clock.
type Option func(*Clock) error

// WithMaxDrift makes Recv reject remote timestamps whose wall time is more
// than d ahead of the physical clock. Zero, the default, disables the check.
func WithMaxDrift(d time.Duration) Option {
	return func(c *Clock) error {
		if d < 0 {
			return fmt.Errorf("hlc: max drift must not be negative, got %s", d)
		}
		c.maxDrift = d.Milliseconds()
		return nil
	}
}

// WithPhysicalClock replaces the physical time source, which returns
// milliseconds since the Unix epoch. Tests use it to control time.
func WithPhysicalClock(now func() int64) Option {
	return func(c *Clock) error {
		if now == nil {
			return errors.New("hlc: physical clock must not be nil")
		}
		c.physical = now
		return nil
	}
}

// WithLast restores a clock from the last timestamp it issued, so it never
// issues that timestamp, or an earlier one, again. The node of last must
// match the clock's node.
func WithLast(last Timestamp) Option {
	return func(c *Clock) error {
		if !last.Valid() {
			return fmt.Errorf("%w: %+v", ErrInvalidTimestamp, last)
		}
		if last.Node != c.node {
			return fmt.Errorf("hlc: last timestamp belongs to node %q, not %q", last.Node, c.node)
		}
		c.wall, c.counter = last.Wall, last.Counter
		return nil
	}
}

// NewClock returns a clock for the given node.
func NewClock(node string, opts ...Option) (*Clock, error) {
	if !ValidNode(node) {
		return nil, fmt.Errorf("hlc: invalid node ID %q", node)
	}
	c := &Clock{
		node:     node,
		physical: func() int64 { return time.Now().UnixMilli() },
	}
	for _, opt := range opts {
		if err := opt(c); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// Node returns the clock's node ID.
func (c *Clock) Node() string {
	return c.node
}

// Last returns the last timestamp the clock issued, or a timestamp with zero
// wall time and counter if it has issued none.
func (c *Clock) Last() Timestamp {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Timestamp{Wall: c.wall, Counter: c.counter, Node: c.node}
}

// Now returns a new timestamp for a local event. It is greater than every
// timestamp the clock has issued or received before.
func (c *Clock) Now() (Timestamp, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	pt := c.physical()
	wall, counter := c.wall, c.counter+1
	if pt > c.wall {
		wall, counter = pt, 0
	}
	return c.commit(wall, counter)
}

// Recv merges a timestamp received from another node and returns a new
// timestamp that is greater than both remote and every timestamp the clock
// issued before. If the clock has a drift bound and remote is too far ahead of
// the physical clock, Recv returns ErrClockDrift and leaves the clock
// unchanged.
func (c *Clock) Recv(remote Timestamp) (Timestamp, error) {
	if !remote.Valid() {
		return Timestamp{}, fmt.Errorf("%w: %+v", ErrInvalidTimestamp, remote)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	pt := c.physical()
	if c.maxDrift > 0 && remote.Wall > pt+c.maxDrift {
		return Timestamp{}, fmt.Errorf("%w: remote wall time %d is %d ms ahead, the limit is %d ms",
			ErrClockDrift, remote.Wall, remote.Wall-pt, c.maxDrift)
	}

	wall := max(c.wall, remote.Wall, pt)
	fromLocal, fromRemote := wall == c.wall, wall == remote.Wall
	var counter int
	switch {
	case fromLocal && fromRemote:
		counter = max(c.counter, remote.Counter) + 1
	case fromLocal:
		counter = c.counter + 1
	case fromRemote:
		counter = remote.Counter + 1
	default:
		counter = 0
	}
	return c.commit(wall, counter)
}

// commit stores a new clock state and returns it as a timestamp. The caller
// must hold c.mu.
func (c *Clock) commit(wall int64, counter int) (Timestamp, error) {
	if counter > MaxCounter {
		return Timestamp{}, fmt.Errorf("%w at wall time %d", ErrCounterOverflow, wall)
	}
	if wall > MaxWall {
		return Timestamp{}, fmt.Errorf("%w: wall time %d is out of range", ErrInvalidTimestamp, wall)
	}
	c.wall, c.counter = wall, counter
	return Timestamp{Wall: wall, Counter: counter, Node: c.node}, nil
}
