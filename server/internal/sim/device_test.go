package sim

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/jjordanxstw/fieldsync/server/internal/domain"
	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
)

// write is an accepted write, kept so the invariants can be checked against
// the writes themselves rather than against the merge code.
type write struct {
	id       string
	entityID string
	ts       hlc.Timestamp
	fields   map[string]any
	base     map[string][]hlc.Timestamp
}

// device is a simulated installation of the app. It follows the client
// behaviour of docs/sync-protocol.md: local writes are merged into its
// replica with the same rules as the server and queued in an outbox; pulled
// changes are applied with the client rule.
type device struct {
	id      string
	clinic  string
	secret  string
	token   string
	clock   *hlc.Clock
	skewMs  int64
	records map[string]*domain.State
	outbox  []json.RawMessage
	cursor  string
}

func newDevice(id, clinic string, skewMs int64, now func() int64) (*device, error) {
	clock, err := hlc.NewClock(id, hlc.WithPhysicalClock(func() int64 { return now() + skewMs }))
	if err != nil {
		return nil, err
	}
	return &device{id: id, clinic: clinic, clock: clock, skewMs: skewMs, records: map[string]*domain.State{}}, nil
}

// recordIDs returns the IDs of the records the device has, in order.
func (d *device) recordIDs() []string {
	return slices.Sorted(maps.Keys(d.records))
}

// edit builds a mutation from plain new values (tags as a whole list), the
// way the app's repository does: set operations for add-wins fields, base
// clocks for review-required fields. resolving names a field whose open
// conflict this edit resolves. It applies the mutation locally, queues it
// and returns the accepted form, or nil if nothing changes.
func (d *device) edit(op domain.Op, entityID string, values map[string]any, resolving string, newID func() string) (*write, error) {
	e, _ := domain.LookupEntity("patient")
	state := d.records[entityID]
	if state == nil {
		state = domain.NewState()
	}
	wire := map[string]any{}
	base := map[string][]hlc.Timestamp{}
	for _, f := range e.Fields {
		value, ok := values[f.Name]
		if !ok {
			continue
		}
		switch f.Policy {
		case domain.PolicyAddWins:
			next, _ := value.([]string)
			current := state.Tags[f.Name]
			var set domain.SetOp
			var cancelled []hlc.Timestamp
			for _, item := range next {
				if _, present := current[item]; !present {
					set.Add = append(set.Add, item)
				}
			}
			for _, item := range current.Items() {
				if !slices.Contains(next, item) {
					set.Remove = append(set.Remove, item)
					cancelled = append(cancelled, current[item]...)
				}
			}
			if len(set.Add)+len(set.Remove) == 0 {
				continue
			}
			wire[f.Name] = set
			if len(cancelled) > 0 {
				slices.SortFunc(cancelled, hlc.Timestamp.Compare)
				base[f.Name] = slices.Compact(cancelled)
			}
		case domain.PolicyReviewRequired:
			wire[f.Name] = value
			if op == domain.OpUpdate {
				base[f.Name] = reviewBase(state, f.Name, resolving == f.Name)
			}
		default:
			wire[f.Name] = value
		}
	}
	if len(wire) == 0 {
		return nil, nil
	}

	ts, err := d.clock.Now()
	if err != nil {
		return nil, err
	}
	m := map[string]any{"id": newID(), "entity": "patient", "entity_id": entityID, "op": op, "hlc": ts.String(), "fields": wire}
	if len(base) > 0 {
		m["base"] = base
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	parsed, err := domain.ParseMutation(raw)
	if err != nil {
		return nil, fmt.Errorf("device %s built an invalid mutation %s: %w", d.id, raw, err)
	}
	domain.Apply(e, state, parsed.Write())
	d.records[entityID] = state
	d.outbox = append(d.outbox, raw)
	return &write{id: parsed.ID, entityID: entityID, ts: parsed.HLC, fields: parsed.Fields, base: parsed.Base}, nil
}

// reviewBase is the base of a review-required edit: the HLC of the value
// shown, plus every candidate when resolving a conflict.
func reviewBase(s *domain.State, name string, resolving bool) []hlc.Timestamp {
	base := []hlc.Timestamp{} // an empty list, never null, on the wire
	if clock, ok := s.Clocks[name]; ok {
		base = append(base, clock)
	}
	if resolving {
		for _, c := range s.Conflicts[name] {
			if !slices.Contains(base, c.HLC) {
				base = append(base, c.HLC)
			}
		}
	}
	slices.SortFunc(base, hlc.Timestamp.Compare)
	return base
}

// wireChange is a change as pull returns it.
type wireChange struct {
	MutationID string                     `json:"mutation_id"`
	Entity     string                     `json:"entity"`
	EntityID   string                     `json:"entity_id"`
	Op         string                     `json:"op"`
	HLC        hlc.Timestamp              `json:"hlc"`
	Fields     map[string]json.RawMessage `json:"fields"`
	Base       map[string][]hlc.Timestamp `json:"base"`
	Conflicts  map[string][]struct {
		HLC   hlc.Timestamp   `json:"hlc"`
		Value json.RawMessage `json:"value"`
	} `json:"conflicts"`
}

// applyChange applies a pulled change with the client rule
// (docs/sync-protocol.md#applying-changes): last-writer-wins for values,
// set operations with the cancelled tags, and the server's conflict states
// as they are.
func (d *device) applyChange(c *wireChange) error {
	e, ok := domain.LookupEntity(c.Entity)
	if !ok {
		return fmt.Errorf("unknown entity %q", c.Entity)
	}
	state := d.records[c.EntityID]
	if state == nil {
		state = domain.NewState()
		d.records[c.EntityID] = state
	}
	for _, f := range e.Fields {
		raw, ok := c.Fields[f.Name]
		if !ok {
			continue
		}
		if f.Policy == domain.PolicyAddWins {
			var set struct {
				Add    []string `json:"add"`
				Remove []string `json:"remove"`
			}
			if err := json.Unmarshal(raw, &set); err != nil {
				return fmt.Errorf("set operation on %s: %w", f.Name, err)
			}
			// Apply only this field, so no review rule runs on a pulled change.
			domain.Apply(e, state, domain.Write{
				HLC:    c.HLC,
				Fields: map[string]any{f.Name: domain.SetOp{Add: set.Add, Remove: set.Remove}},
				Base:   map[string][]hlc.Timestamp{f.Name: c.Base[f.Name]},
			})
			continue
		}
		value, err := domain.DecodeValue(&f, raw)
		if err != nil {
			return fmt.Errorf("value of %s: %w", f.Name, err)
		}
		if current, ok := state.Clocks[f.Name]; !ok || c.HLC.After(current) {
			state.Clocks[f.Name] = c.HLC
			state.Values[f.Name] = value
		}
	}
	for name, candidates := range c.Conflicts {
		f, ok := e.Field(name)
		if !ok || f.Policy != domain.PolicyReviewRequired {
			continue
		}
		if len(candidates) == 0 {
			delete(state.Conflicts, name)
			continue
		}
		decoded := make([]domain.Candidate, len(candidates))
		for i, cand := range candidates {
			value, err := domain.DecodeValue(f, cand.Value)
			if err != nil {
				return fmt.Errorf("candidate of %s: %w", name, err)
			}
			decoded[i] = domain.Candidate{HLC: cand.HLC, Value: value}
		}
		state.Conflicts[name] = decoded
	}
	return nil
}
