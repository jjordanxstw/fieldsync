// Package hlc implements the hybrid logical clock (HLC) described in
// docs/sync-protocol.md.
//
// A Timestamp combines a physical time in milliseconds with a logical counter
// and the ID of the node that issued it. Its string form has a fixed width up
// to the node, so comparing two strings byte by byte gives the same order as
// Timestamp.Compare.
package hlc

import (
	"cmp"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	// MaxWall is the largest wall time, in milliseconds since the Unix epoch,
	// that fits in the 13-digit wall field.
	MaxWall int64 = 9_999_999_999_999
	// MaxCounter is the largest value of the 5-digit logical counter.
	MaxCounter = 99_999
	// MaxNodeLen is the maximum length of a node ID.
	MaxNodeLen = 64

	wallDigits    = 13
	counterDigits = 5
)

// ErrInvalidTimestamp is returned when a string is not a valid HLC timestamp.
var ErrInvalidTimestamp = errors.New("hlc: invalid timestamp")

// Timestamp is a hybrid logical clock value.
type Timestamp struct {
	// Wall is the physical part, in milliseconds since the Unix epoch.
	Wall int64
	// Counter orders events that share the same wall time.
	Counter int
	// Node identifies the clock that issued the timestamp.
	Node string
}

// Parse parses the string form of a timestamp, for example
// "1796342400000:00042:device-a".
func Parse(s string) (Timestamp, error) {
	// The fixed-width prefix is "WWWWWWWWWWWWW:CCCCC:".
	const prefixLen = wallDigits + 1 + counterDigits + 1
	if len(s) <= prefixLen || s[wallDigits] != ':' || s[wallDigits+1+counterDigits] != ':' {
		return Timestamp{}, fmt.Errorf("%w: %q", ErrInvalidTimestamp, s)
	}
	wallPart := s[:wallDigits]
	counterPart := s[wallDigits+1 : wallDigits+1+counterDigits]
	node := s[prefixLen:]
	if !allDigits(wallPart) || !allDigits(counterPart) || !ValidNode(node) {
		return Timestamp{}, fmt.Errorf("%w: %q", ErrInvalidTimestamp, s)
	}
	// Both parts are short runs of ASCII digits, so parsing cannot fail.
	wall, _ := strconv.ParseInt(wallPart, 10, 64)
	counter, _ := strconv.Atoi(counterPart)
	return Timestamp{Wall: wall, Counter: counter, Node: node}, nil
}

// MustParse is like Parse but panics on error. It is meant for tests and
// constants.
func MustParse(s string) Timestamp {
	ts, err := Parse(s)
	if err != nil {
		panic(err)
	}
	return ts
}

// String returns the fixed-width string form of t.
func (t Timestamp) String() string {
	return fmt.Sprintf("%013d:%05d:%s", t.Wall, t.Counter, t.Node)
}

// Valid reports whether every part of t is within its allowed range.
func (t Timestamp) Valid() bool {
	return t.Wall >= 0 && t.Wall <= MaxWall &&
		t.Counter >= 0 && t.Counter <= MaxCounter &&
		ValidNode(t.Node)
}

// IsZero reports whether t is the zero Timestamp.
func (t Timestamp) IsZero() bool {
	return t == Timestamp{}
}

// Compare returns -1 if t is before u, 0 if they are equal and +1 if t is
// after u. Timestamps are ordered by wall time, then counter, then node
// (byte-wise).
func (t Timestamp) Compare(u Timestamp) int {
	if c := cmp.Compare(t.Wall, u.Wall); c != 0 {
		return c
	}
	if c := cmp.Compare(t.Counter, u.Counter); c != 0 {
		return c
	}
	return strings.Compare(t.Node, u.Node)
}

// After reports whether t is ordered after u.
func (t Timestamp) After(u Timestamp) bool {
	return t.Compare(u) > 0
}

// MarshalText implements encoding.TextMarshaler.
func (t Timestamp) MarshalText() ([]byte, error) {
	if !t.Valid() {
		return nil, fmt.Errorf("%w: %+v", ErrInvalidTimestamp, t)
	}
	return []byte(t.String()), nil
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (t *Timestamp) UnmarshalText(text []byte) error {
	ts, err := Parse(string(text))
	if err != nil {
		return err
	}
	*t = ts
	return nil
}

// ValidNode reports whether node is a valid node ID: 1 to 64 characters from
// A-Z, a-z, 0-9, '_' and '-'.
func ValidNode(node string) bool {
	if node == "" || len(node) > MaxNodeLen {
		return false
	}
	for i := range len(node) {
		c := node[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

func allDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
