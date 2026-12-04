package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
)

// Op is the operation of a mutation.
type Op string

// Mutation operations.
const (
	OpCreate Op = "create"
	OpUpdate Op = "update"
)

// Code is a machine-readable validation error code from
// docs/sync-protocol.md#errors.
type Code string

// Mutation-level error codes.
const (
	CodeInvalidMutation  Code = "invalid_mutation"
	CodeUnknownEntity    Code = "unknown_entity"
	CodeInvalidHLC       Code = "invalid_hlc"
	CodeUnknownField     Code = "unknown_field"
	CodeImmutableField   Code = "immutable_field"
	CodeInvalidField     Code = "invalid_field"
	CodeMissingField     Code = "missing_field"
	CodeAlreadyExists    Code = "already_exists"
	CodeNotFound         Code = "not_found"
	CodeInvalidReference Code = "invalid_reference"
)

// ValidationError explains why a mutation was rejected.
type ValidationError struct {
	Code Code
	// Field names the mutation member or entity field that failed, if any.
	Field string
	// Message is a human-readable explanation.
	Message string
}

func (e *ValidationError) Error() string {
	if e.Field == "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	return fmt.Sprintf("%s: %s %s", e.Code, e.Field, e.Message)
}

func invalid(code Code, field, format string, args ...any) *ValidationError {
	return &ValidationError{Code: code, Field: field, Message: fmt.Sprintf(format, args...)}
}

// Mutation is a validated mutation.
type Mutation struct {
	ID       string
	Entity   *Entity
	EntityID string
	Op       Op
	HLC      hlc.Timestamp
	// Fields maps field names to normalized values: nil, string, int64,
	// float64 or []string, depending on the field type. PolicyAddWins fields
	// hold a SetOp.
	Fields map[string]any
	// Base maps review_required and add_wins fields to the HLCs of the
	// writes this one replaces. A missing entry means none.
	Base map[string][]hlc.Timestamp
}

// Write returns the mutation as a write to merge into its record.
func (m *Mutation) Write() Write {
	return Write{HLC: m.HLC, Fields: m.Fields, Base: m.Base}
}

// Limit on the HLCs in one base entry.
const maxBaseHLCs = 100

// FieldNames returns the names of the mutation's fields in schema order.
func (m *Mutation) FieldNames() []string {
	names := make([]string, 0, len(m.Fields))
	for _, f := range m.Entity.Fields {
		if _, ok := m.Fields[f.Name]; ok {
			names = append(names, f.Name)
		}
	}
	return names
}

var mutationMembers = []string{"base", "entity", "entity_id", "fields", "hlc", "id", "op"}

// MutationID returns the mutation ID of an unvalidated mutation, if it has a
// valid one. The server uses it to detect duplicates before validation.
func MutationID(raw []byte) (string, bool) {
	var m struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || !ValidUUID(m.ID) {
		return "", false
	}
	return m.ID, true
}

// MutationHLC returns the HLC of an unvalidated mutation, if it has a valid
// one. The server uses it to check clock drift before applying a batch.
func MutationHLC(raw []byte) (hlc.Timestamp, bool) {
	var m struct {
		HLC string `json:"hlc"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return hlc.Timestamp{}, false
	}
	ts, err := hlc.Parse(m.HLC)
	return ts, err == nil
}

// ParseMutation decodes and validates one mutation, following the order in
// docs/sync-protocol.md#validation. Every error it returns is a
// *ValidationError.
func ParseMutation(raw []byte) (Mutation, error) {
	m, verr := parseMutation(raw)
	if verr != nil {
		return Mutation{}, verr
	}
	return m, nil
}

func parseMutation(raw []byte) (Mutation, *ValidationError) {
	members, ok := decodeObject(raw)
	if !ok {
		return Mutation{}, invalid(CodeInvalidMutation, "", "must be a JSON object")
	}
	for _, key := range sortedKeys(members) {
		if !slices.Contains(mutationMembers, key) {
			return Mutation{}, invalid(CodeInvalidMutation, key, "is not a mutation member")
		}
	}

	var m Mutation
	if m.ID, ok = decodeString(members["id"]); !ok || !ValidUUID(m.ID) {
		return Mutation{}, invalid(CodeInvalidMutation, "id", "must be a lower-case UUID")
	}
	entityName, ok := decodeString(members["entity"])
	if !ok {
		return Mutation{}, invalid(CodeInvalidMutation, "entity", "must be a string")
	}
	if m.Entity, ok = LookupEntity(entityName); !ok {
		return Mutation{}, invalid(CodeUnknownEntity, "entity", "%q is not a known entity", entityName)
	}
	if m.EntityID, ok = decodeString(members["entity_id"]); !ok || !ValidUUID(m.EntityID) {
		return Mutation{}, invalid(CodeInvalidMutation, "entity_id", "must be a lower-case UUID")
	}
	op, _ := decodeString(members["op"])
	if m.Op = Op(op); m.Op != OpCreate && m.Op != OpUpdate {
		return Mutation{}, invalid(CodeInvalidMutation, "op", "must be create or update")
	}
	hlcString, _ := decodeString(members["hlc"])
	ts, err := hlc.Parse(hlcString)
	if err != nil {
		return Mutation{}, invalid(CodeInvalidHLC, "hlc", "must be an HLC timestamp")
	}
	m.HLC = ts

	fields, ok := decodeObject(members["fields"])
	if !ok || len(fields) == 0 {
		return Mutation{}, invalid(CodeInvalidMutation, "fields", "must be a non-empty object")
	}
	m.Fields = make(map[string]any, len(fields))
	for _, name := range sortedKeys(fields) {
		f, ok := m.Entity.Field(name)
		if !ok {
			return Mutation{}, invalid(CodeUnknownField, name, "is not a field of %s", m.Entity.Name)
		}
		if m.Op == OpUpdate && f.Immutable() {
			return Mutation{}, invalid(CodeImmutableField, name, "can only be set when the record is created")
		}
		value, verr := parseValue(f, fields[name], m.Op)
		if verr != nil {
			return Mutation{}, verr
		}
		m.Fields[name] = value
	}
	if m.Op == OpCreate {
		for _, f := range m.Entity.Fields {
			if _, ok := m.Fields[f.Name]; f.Required && !ok {
				return Mutation{}, invalid(CodeMissingField, f.Name, "is required when creating a %s", m.Entity.Name)
			}
		}
	}
	if raw, ok := members["base"]; ok {
		base, verr := parseBase(&m, raw)
		if verr != nil {
			return Mutation{}, verr
		}
		m.Base = base
	}
	return m, nil
}

// parseBase validates the base member of m (docs/sync-protocol.md#validation,
// step 11). Every error names the base member.
func parseBase(m *Mutation, raw json.RawMessage) (map[string][]hlc.Timestamp, *ValidationError) {
	entries, ok := decodeObject(raw)
	if !ok {
		return nil, invalid(CodeInvalidMutation, "base", "must be an object")
	}
	base := make(map[string][]hlc.Timestamp, len(entries))
	for _, name := range sortedKeys(entries) {
		if m.Op != OpUpdate {
			return nil, invalid(CodeInvalidMutation, "base", "can only be given in an update")
		}
		f, ok := m.Entity.Field(name)
		if _, set := m.Fields[name]; !ok || !set {
			return nil, invalid(CodeInvalidMutation, "base", "names %q, which the mutation does not set", name)
		}
		if !f.HasBase() {
			return nil, invalid(CodeInvalidMutation, "base", "names %q, whose policy %s has no base", name, f.Policy)
		}
		items, ok := decodeStringList(entries[name])
		if !ok {
			return nil, invalid(CodeInvalidMutation, "base", "must map %q to a list of HLCs", name)
		}
		if len(items) > maxBaseHLCs {
			return nil, invalid(CodeInvalidMutation, "base", "lists more than %d HLCs for %q", maxBaseHLCs, name)
		}
		clocks := make([]hlc.Timestamp, 0, len(items))
		for _, s := range items {
			ts, err := hlc.Parse(s)
			if err != nil {
				return nil, invalid(CodeInvalidMutation, "base", "%q is not an HLC timestamp", s)
			}
			if slices.Contains(clocks, ts) {
				return nil, invalid(CodeInvalidMutation, "base", "lists %s more than once for %q", s, name)
			}
			if !m.HLC.After(ts) {
				return nil, invalid(CodeInvalidMutation, "base", "%s is not before the mutation's hlc", s)
			}
			clocks = append(clocks, ts)
		}
		base[name] = clocks
	}
	return base, nil
}

// decodeObject decodes a JSON object into its members. JSON null is not an
// object.
func decodeObject(raw []byte) (map[string]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &members); err != nil {
		return nil, false
	}
	return members, true
}

// decodeStringList decodes a JSON array of strings. JSON null is not an
// array.
func decodeStringList(raw json.RawMessage) ([]string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, false
	}
	var items []string
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, false
	}
	return items, true
}

// decodeString decodes a JSON string. It reports false for a missing member
// or any other JSON type.
func decodeString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", false
	}
	return s, true
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// ValidUUID reports whether s is a UUID in lower-case canonical form.
func ValidUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				return false
			}
		}
	}
	return true
}
