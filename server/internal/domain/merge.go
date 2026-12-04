package domain

import (
	"encoding/json"
	"slices"

	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
)

// Candidate is one of the competing values of a review_required field.
type Candidate struct {
	HLC   hlc.Timestamp `json:"hlc"`
	Value any           `json:"value"`
}

// SetOp is a set operation on an add_wins field: the items to add and the
// items to remove (docs/sync-protocol.md#set-operations).
type SetOp struct {
	Add    []string
	Remove []string
}

// MarshalJSON encodes the operation as {"add": [...], "remove": [...]},
// leaving out empty lists.
func (op SetOp) MarshalJSON() ([]byte, error) {
	out := make(map[string][]string, 2)
	if len(op.Add) > 0 {
		out["add"] = op.Add
	}
	if len(op.Remove) > 0 {
		out["remove"] = op.Remove
	}
	return json.Marshal(out)
}

// ItemTags maps every item of an add_wins set to its addition tags: the HLCs
// of the writes that added it and that no removal has cancelled, in order.
type ItemTags map[string][]hlc.Timestamp

// Items returns the items of the set in code point order, which for valid
// UTF-8 is the byte order of their encoding.
func (t ItemTags) Items() []string {
	items := make([]string, 0, len(t))
	for item := range t {
		items = append(items, item)
	}
	slices.Sort(items)
	return items
}

// State is what a replica keeps about one record in order to merge writes
// into it (docs/sync-protocol.md#merging-writes).
type State struct {
	// Values holds current field values. Apply reads the values of
	// review_required fields and updates the value of every field a write
	// changes; the value of an add_wins field is its list of items.
	Values map[string]any
	// Clocks holds the HLC of the write that set each lww, immutable and
	// review_required field.
	Clocks FieldClocks
	// Tags holds the item tags of each add_wins field that has items.
	Tags map[string]ItemTags
	// Conflicts holds the candidates of each review_required field with an
	// open conflict, in HLC order.
	Conflicts map[string][]Candidate
}

// NewState returns the state of a record that does not exist yet.
func NewState() *State {
	return &State{
		Values:    map[string]any{},
		Clocks:    FieldClocks{},
		Tags:      map[string]ItemTags{},
		Conflicts: map[string][]Candidate{},
	}
}

// Write is a write to merge into a record: the HLC, fields and base of a
// validated mutation.
type Write struct {
	HLC    hlc.Timestamp
	Fields map[string]any
	Base   map[string][]hlc.Timestamp
}

// Effect is what applying a write changed. It is the content of the change
// the server appends to its change log (docs/sync-protocol.md#changes).
type Effect struct {
	// Fields holds the fields that won by last-writer-wins, with their
	// values, and for add_wins fields the part of the operation that changed
	// something, as a SetOp.
	Fields map[string]any
	// Base holds, for add_wins fields whose operation removed items, the
	// addition tags that the removal cancelled, in order.
	Base map[string][]hlc.Timestamp
	// Conflicts holds the review_required fields whose open conflict the
	// write opened, changed or closed: the candidates after the write, or an
	// empty slice if the conflict closed.
	Conflicts map[string][]Candidate
}

// Empty reports whether the write changed nothing.
func (e *Effect) Empty() bool {
	return len(e.Fields) == 0 && len(e.Conflicts) == 0
}

// Apply merges w into s, field by field with each field's conflict policy,
// and returns what changed. Fields that are not part of the entity are
// ignored. Applying the same write twice changes nothing the second time.
func Apply(e *Entity, s *State, w Write) Effect {
	eff := Effect{Fields: map[string]any{}, Base: map[string][]hlc.Timestamp{}, Conflicts: map[string][]Candidate{}}
	for i := range e.Fields {
		f := &e.Fields[i]
		value, ok := w.Fields[f.Name]
		if !ok {
			continue
		}
		switch f.Policy {
		case PolicyAddWins:
			op, _ := value.(SetOp)
			applySetOp(s, &eff, f.Name, op, w.HLC, w.Base[f.Name])
			continue
		case PolicyReviewRequired:
			applyReview(s, &eff, f.Name, value, w.HLC, w.Base[f.Name])
		}
		if current, ok := s.Clocks[f.Name]; !ok || w.HLC.After(current) {
			s.Clocks[f.Name] = w.HLC
			s.Values[f.Name] = value
			eff.Fields[f.Name] = value
		}
	}
	return eff
}

// applyReview updates the open conflict of a review_required field
// (docs/sync-protocol.md#review-required-fields). The value itself is set by
// last-writer-wins afterwards.
func applyReview(s *State, eff *Effect, name string, value any, ts hlc.Timestamp, seen []hlc.Timestamp) {
	candidates, open := s.Conflicts[name]
	if clock, ok := s.Clocks[name]; !open && ok {
		candidates = []Candidate{{HLC: clock, Value: s.Values[name]}}
	}
	next := make([]Candidate, 0, len(candidates)+1)
	for _, c := range candidates {
		if !slices.Contains(seen, c.HLC) {
			next = append(next, c)
		}
	}
	next = collapse(append(next, Candidate{HLC: ts, Value: value}))

	if len(next) < 2 {
		next = nil
	}
	if sameCandidates(s.Conflicts[name], next) {
		return
	}
	if next == nil {
		delete(s.Conflicts, name)
		eff.Conflicts[name] = []Candidate{}
		return
	}
	s.Conflicts[name] = next
	eff.Conflicts[name] = next
}

// collapse sorts candidates by HLC and keeps, among candidates with equal
// values, only the one with the highest HLC.
func collapse(candidates []Candidate) []Candidate {
	slices.SortStableFunc(candidates, func(a, b Candidate) int { return a.HLC.Compare(b.HLC) })
	kept := make([]Candidate, 0, len(candidates))
	for _, c := range candidates {
		kept = slices.DeleteFunc(kept, func(k Candidate) bool { return SameValue(k.Value, c.Value) })
		kept = append(kept, c)
	}
	return kept
}

// sameCandidates reports whether two candidate lists hold the same writes.
// HLCs are unique per write, so comparing them is enough.
func sameCandidates(a, b []Candidate) bool {
	return slices.EqualFunc(a, b, func(x, y Candidate) bool { return x.HLC == y.HLC })
}

// SameValue reports whether two normalized field values are equal: both nil,
// the same scalar, or sets with the same items in any order.
func SameValue(a, b any) bool {
	as, aSet := a.([]string)
	bs, bSet := b.([]string)
	if aSet || bSet {
		if !aSet || !bSet || len(as) != len(bs) {
			return false
		}
		as, bs = slices.Clone(as), slices.Clone(bs)
		slices.Sort(as)
		slices.Sort(bs)
		return slices.Equal(as, bs)
	}
	return a == b
}

// applySetOp applies an add_wins operation (docs/sync-protocol.md#add-wins-sets).
func applySetOp(s *State, eff *Effect, name string, op SetOp, ts hlc.Timestamp, seen []hlc.Timestamp) {
	tags := s.Tags[name]
	if tags == nil {
		tags = ItemTags{}
	}
	var removed []string
	var cancelled []hlc.Timestamp
	for _, item := range op.Remove {
		var rest, gone []hlc.Timestamp
		for _, tag := range tags[item] {
			if slices.Contains(seen, tag) {
				gone = append(gone, tag)
			} else {
				rest = append(rest, tag)
			}
		}
		if len(gone) == 0 {
			continue
		}
		removed = append(removed, item)
		cancelled = append(cancelled, gone...)
		if len(rest) == 0 {
			delete(tags, item)
		} else {
			tags[item] = rest
		}
	}
	var added []string
	for _, item := range op.Add {
		if slices.Contains(tags[item], ts) {
			continue
		}
		next := append(slices.Clone(tags[item]), ts)
		slices.SortFunc(next, hlc.Timestamp.Compare)
		tags[item] = next
		added = append(added, item)
	}

	if len(tags) == 0 {
		delete(s.Tags, name)
	} else {
		s.Tags[name] = tags
	}
	s.Values[name] = tags.Items()
	if len(added)+len(removed) > 0 {
		eff.Fields[name] = SetOp{Add: added, Remove: removed}
	}
	if len(cancelled) > 0 {
		slices.SortFunc(cancelled, hlc.Timestamp.Compare)
		eff.Base[name] = slices.Compact(cancelled)
	}
}
