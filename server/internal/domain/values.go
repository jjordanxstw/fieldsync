package domain

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	minYear = 1900
	maxYear = 2100

	dateLayout      = "2006-01-02"
	timestampLayout = "2006-01-02T15:04:05.000Z"
)

// parseValue validates the raw JSON value of field f in a mutation with
// operation op and returns its normalized form. The value of a PolicyAddWins
// field is a set operation, returned as a SetOp.
func parseValue(f *Field, raw json.RawMessage, op Op) (any, *ValidationError) {
	if f.Policy == PolicyAddWins {
		return parseSetOp(f, raw, op)
	}
	return parsePlainValue(f, raw)
}

// DecodeValue decodes a stored value of field f, such as a conflict
// candidate, into its normalized form. The value of a PolicyAddWins field is
// its list of items.
func DecodeValue(f *Field, raw json.RawMessage) (any, error) {
	v, verr := parsePlainValue(f, raw)
	if verr != nil {
		return nil, verr
	}
	return v, nil
}

func parsePlainValue(f *Field, raw json.RawMessage) (any, *ValidationError) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if f.Required {
			return nil, invalid(CodeInvalidField, f.Name, "must not be null")
		}
		return nil, nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, invalid(CodeInvalidField, f.Name, "is not a valid JSON value")
	}

	switch f.Type {
	case TypeString:
		s, ok := v.(string)
		if !ok {
			return nil, invalid(CodeInvalidField, f.Name, "must be a string")
		}
		if n := utf8.RuneCountInString(s); n < f.MinLen || n > f.MaxLen {
			return nil, invalid(CodeInvalidField, f.Name, "must be %d to %d characters long", f.MinLen, f.MaxLen)
		}
		return s, nil
	case TypeEnum:
		s, ok := v.(string)
		for _, allowed := range f.Values {
			if ok && s == allowed {
				return s, nil
			}
		}
		return nil, invalid(CodeInvalidField, f.Name, "must be one of %s", strings.Join(f.Values, ", "))
	case TypeInteger:
		n, ok := v.(float64)
		if !ok || n != math.Trunc(n) || n < f.Min || n > f.Max {
			return nil, invalid(CodeInvalidField, f.Name, "must be an integer from %s to %s", formatNumber(f.Min), formatNumber(f.Max))
		}
		return int64(n), nil
	case TypeDecimal:
		n, ok := v.(float64)
		if !ok || n < f.Min || n > f.Max {
			return nil, invalid(CodeInvalidField, f.Name, "must be a number from %s to %s", formatNumber(f.Min), formatNumber(f.Max))
		}
		return n, nil
	case TypeDate:
		s, ok := v.(string)
		if !ok || !validTime(s, dateLayout) {
			return nil, invalid(CodeInvalidField, f.Name, "must be a date (YYYY-MM-DD) from %d to %d", minYear, maxYear)
		}
		return s, nil
	case TypeTimestamp:
		s, ok := v.(string)
		if !ok || !validTime(s, timestampLayout) {
			return nil, invalid(CodeInvalidField, f.Name, "must be a UTC timestamp (YYYY-MM-DDTHH:MM:SS.sssZ) from %d to %d", minYear, maxYear)
		}
		return s, nil
	case TypeStringSet:
		return parseStringSet(f, v)
	case TypeRef:
		s, ok := v.(string)
		if !ok || !ValidUUID(s) {
			return nil, invalid(CodeInvalidField, f.Name, "must be the lower-case UUID of a %s", f.Ref)
		}
		return s, nil
	default:
		return nil, invalid(CodeInvalidField, f.Name, "has unsupported type %q", f.Type)
	}
}

func parseStringSet(f *Field, v any) (any, *ValidationError) {
	items, ok := v.([]any)
	if !ok || len(items) > maxSetItems {
		return nil, invalid(CodeInvalidField, f.Name, "must be a list of at most %d strings", maxSetItems)
	}
	set := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			return nil, invalid(CodeInvalidField, f.Name, "must contain only strings")
		}
		if n := utf8.RuneCountInString(s); n < 1 || n > maxSetItemLen {
			return nil, invalid(CodeInvalidField, f.Name, "items must be 1 to %d characters long", maxSetItemLen)
		}
		if seen[s] {
			return nil, invalid(CodeInvalidField, f.Name, "contains %q more than once", s)
		}
		seen[s] = true
		set = append(set, s)
	}
	return set, nil
}

// parseSetOp validates a set operation, {"add": [...], "remove": [...]}
// (docs/sync-protocol.md#set-operations).
func parseSetOp(f *Field, raw json.RawMessage, op Op) (any, *ValidationError) {
	members, ok := decodeObject(raw)
	if !ok {
		return nil, invalid(CodeInvalidField, f.Name, "must be a set operation: an object with add and remove lists")
	}
	for _, key := range sortedKeys(members) {
		if key != "add" && key != "remove" {
			return nil, invalid(CodeInvalidField, f.Name, "set operations only have add and remove, not %q", key)
		}
	}
	var set SetOp
	for _, list := range []struct {
		name  string
		items *[]string
	}{{"add", &set.Add}, {"remove", &set.Remove}} {
		raw, present := members[list.name]
		if !present {
			continue
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, invalid(CodeInvalidField, f.Name, "%s is not a valid JSON value", list.name)
		}
		items, verr := parseStringSet(f, v)
		if verr != nil {
			return nil, verr
		}
		*list.items = items.([]string)
	}
	if len(set.Add)+len(set.Remove) == 0 {
		return nil, invalid(CodeInvalidField, f.Name, "must add or remove at least one item")
	}
	if op == OpCreate && len(set.Remove) > 0 {
		return nil, invalid(CodeInvalidField, f.Name, "cannot remove items when the record is created")
	}
	for _, item := range set.Remove {
		if slices.Contains(set.Add, item) {
			return nil, invalid(CodeInvalidField, f.Name, "lists %q in both add and remove", item)
		}
	}
	if len(set.Add) == 0 {
		set.Add = nil
	}
	if len(set.Remove) == 0 {
		set.Remove = nil
	}
	return set, nil
}

// validTime reports whether s matches layout exactly, is a real calendar date
// and time, and falls within the allowed years.
func validTime(s, layout string) bool {
	if len(s) != len(layout) {
		return false
	}
	// time.Parse accepts some variations of numeric fields; require ASCII
	// digits wherever the layout has a digit.
	for i := range len(layout) {
		isDigit := layout[i] >= '0' && layout[i] <= '9'
		if isDigit != (s[i] >= '0' && s[i] <= '9') {
			return false
		}
	}
	t, err := time.Parse(layout, s)
	if err != nil {
		return false
	}
	return t.Year() >= minYear && t.Year() <= maxYear
}

func formatNumber(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}
