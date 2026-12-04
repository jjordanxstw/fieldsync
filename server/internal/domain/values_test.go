package domain

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const (
	testDevice  = "01a23933-6800-7000-8000-0000000000d1"
	testPatient = "01a23e22-d580-7000-8000-000000000001"
	testHLC     = "1796342400000:00000:" + testDevice
)

// updateMutation builds a raw update mutation for one entity field.
func updateMutation(t testing.TB, entity string, fields map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"id":        "01a23e59-c400-7000-8000-000000000999",
		"entity":    entity,
		"entity_id": testPatient,
		"op":        "update",
		"hlc":       testHLC,
		"fields":    fields,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestParseMutationNormalizesValues(t *testing.T) {
	raw := []byte(`{"id":"01a23e59-c400-7000-8000-000000000999","entity":"vitals",` +
		`"entity_id":"` + testPatient + `","op":"update","hlc":"` + testHLC + `",` +
		`"fields":{"pulse_bpm":72.0,"temperature_c":36.6,"weight_kg":null}}`)
	m, err := ParseMutation(raw)
	if err != nil {
		t.Fatalf("ParseMutation() error = %v", err)
	}
	want := map[string]any{"pulse_bpm": int64(72), "temperature_c": 36.6, "weight_kg": nil}
	if !reflect.DeepEqual(m.Fields, want) {
		t.Errorf("Fields = %#v, want %#v", m.Fields, want)
	}
	if got := m.FieldNames(); !slices.Equal(got, []string{"pulse_bpm", "temperature_c", "weight_kg"}) {
		t.Errorf("FieldNames() = %v", got)
	}
	if m.Op != OpUpdate || m.Entity.Name != "vitals" || m.HLC.String() != testHLC {
		t.Errorf("unexpected envelope: %+v", m)
	}
}

func TestParseMutationStringSet(t *testing.T) {
	m, err := ParseMutation(updateMutation(t, "patient", map[string]any{"allergies": []string{"penicillin", "latex"}}))
	if err != nil {
		t.Fatalf("ParseMutation() error = %v", err)
	}
	if got := m.Fields["allergies"]; !reflect.DeepEqual(got, []string{"penicillin", "latex"}) {
		t.Errorf("allergies = %#v", got)
	}
}

func TestFieldValueEdgeCases(t *testing.T) {
	tests := []struct {
		name   string
		entity string
		field  string
		value  any
		valid  bool
	}{
		{"leap day in a leap century", "patient", "date_of_birth", "2000-02-29", true},
		{"leap day in a non-leap century", "patient", "date_of_birth", "2100-02-29", false},
		{"last allowed date", "patient", "date_of_birth", "2100-12-31", true},
		{"date after 2100", "patient", "date_of_birth", "2101-01-01", false},
		{"date with time", "patient", "date_of_birth", "2000-01-01T00:00:00.000Z", false},
		{"date with spaces", "patient", "date_of_birth", " 2000-01-01", false},
		{"timestamp at midnight", "visit", "visited_at", "2026-12-04T00:00:00.000Z", true},
		{"timestamp with lower-case z", "visit", "visited_at", "2026-12-04T00:00:00.000z", false},
		{"timestamp with microseconds", "visit", "visited_at", "2026-12-04T00:00:00.000000Z", false},
		{"timestamp with minute 60", "visit", "visited_at", "2026-12-04T00:60:00.000Z", false},
		{"timestamp in 1899", "visit", "visited_at", "1899-12-31T23:59:59.999Z", false},
		{"timestamp as a number", "visit", "visited_at", 1796342400000, false},
		{"decimal at lower bound", "vitals", "weight_kg", 0.2, true},
		{"decimal below lower bound", "vitals", "weight_kg", 0.19, false},
		{"integer below lower bound", "vitals", "pulse_bpm", 19, false},
		{"integer in exponent form", "vitals", "pulse_bpm", 7.2e1, true},
		{"enum is case-sensitive", "patient", "sex", "Female", false},
		{"enum as a number", "patient", "sex", 1, false},
		{"string of exactly 30 characters", "patient", "phone", strings.Repeat("9", 30), true},
		{"string with a combining mark counts code points", "patient", "phone", strings.Repeat("é", 15), true},
		{"string with 16 combining pairs", "patient", "phone", strings.Repeat("é", 16), false},
		{"set of exactly 50 items", "patient", "allergies", setOf(50), true},
		{"set item of 101 characters", "patient", "allergies", []string{strings.Repeat("a", 101)}, false},
		{"set items differing only in case", "patient", "allergies", []string{"Latex", "latex"}, true},
		{"timestamp with milliseconds", "vitals", "recorded_at", "2026-12-04T08:35:00.999Z", true},
		{"optional field cleared", "patient", "phone", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseMutation(updateMutation(t, tt.entity, map[string]any{tt.field: tt.value}))
			if tt.valid && err != nil {
				t.Fatalf("ParseMutation() error = %v, want valid", err)
			}
			if !tt.valid {
				var verr *ValidationError
				if !errors.As(err, &verr) || verr.Code != CodeInvalidField || verr.Field != tt.field {
					t.Fatalf("ParseMutation() error = %v, want invalid_field for %s", err, tt.field)
				}
			}
		})
	}
}

func TestParseMutationRejectsBadNumbersAndJSON(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		code Code
	}{
		{"number out of float64 range", `{"pulse_bpm":1e400}`, CodeInvalidField},
		{"fields is null", `null`, CodeInvalidMutation},
		{"fields is a string", `"pulse_bpm"`, CodeInvalidMutation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := `{"id":"01a23e59-c400-7000-8000-000000000999","entity":"vitals","entity_id":"` + testPatient +
				`","op":"update","hlc":"` + testHLC + `","fields":` + tt.raw + `}`
			_, err := ParseMutation([]byte(raw))
			var verr *ValidationError
			if !errors.As(err, &verr) || verr.Code != tt.code {
				t.Fatalf("ParseMutation() error = %v, want %s", err, tt.code)
			}
		})
	}
}

func TestParseMutationRejectsNonObjects(t *testing.T) {
	for _, raw := range []string{``, `null`, `[]`, `42`, `{`, `{"id":}`} {
		_, err := ParseMutation([]byte(raw))
		var verr *ValidationError
		if !errors.As(err, &verr) || verr.Code != CodeInvalidMutation || verr.Field != "" {
			t.Errorf("ParseMutation(%q) error = %v, want invalid_mutation without a field", raw, err)
		}
	}
}

func TestMutationIDRejectsInvalid(t *testing.T) {
	for _, raw := range []string{`{}`, `{"id":42}`, `{"id":"ABC"}`, `[]`, `not json`} {
		if id, ok := MutationID([]byte(raw)); ok {
			t.Errorf("MutationID(%q) = %q, true; want false", raw, id)
		}
	}
}

func TestValidationErrorMessage(t *testing.T) {
	withField := &ValidationError{Code: CodeInvalidField, Field: "sex", Message: "must be one of female, male"}
	if got := withField.Error(); got != "invalid_field: sex must be one of female, male" {
		t.Errorf("Error() = %q", got)
	}
	without := &ValidationError{Code: CodeInvalidMutation, Message: "must be a JSON object"}
	if got := without.Error(); got != "invalid_mutation: must be a JSON object" {
		t.Errorf("Error() = %q", got)
	}
}

func TestValidUUID(t *testing.T) {
	tests := map[string]bool{
		"01a23e22-d580-7000-8000-000000000001":   true,
		"00000000-0000-0000-0000-000000000000":   true,
		"01A23E22-D580-7000-8000-000000000001":   false,
		"01a23e22d580700080000000000000000001":   false,
		"01a23e22-d580-7000-8000-00000000000g":   false,
		"{01a23e22-d580-7000-8000-000000000001}": false,
		"01a23e22-d580-7000-8000_000000000001":   false,
		"":                                       false,
	}
	for s, want := range tests {
		if got := ValidUUID(s); got != want {
			t.Errorf("ValidUUID(%q) = %v, want %v", s, got, want)
		}
	}
}

func setOf(n int) []string {
	items := make([]string, n)
	for i := range items {
		items[i] = "allergen " + strings.Repeat("x", i)
	}
	return items
}

func FuzzParseMutation(f *testing.F) {
	for _, tc := range loadVectors(f).Valid {
		f.Add([]byte(tc.Mutation))
	}
	f.Add([]byte(`{"fields":{"a":1}}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		m, err := ParseMutation(raw)
		if err != nil {
			var verr *ValidationError
			if !errors.As(err, &verr) {
				t.Fatalf("error %v is not a *ValidationError", err)
			}
			return
		}
		// A valid mutation re-encodes to an equivalent valid mutation.
		encoded := map[string]any{
			"id": m.ID, "entity": m.Entity.Name, "entity_id": m.EntityID,
			"op": m.Op, "hlc": m.HLC.String(), "fields": m.Fields,
		}
		if m.Base != nil {
			encoded["base"] = m.Base
		}
		again, err := json.Marshal(encoded)
		if err != nil {
			t.Fatalf("re-encode: %v", err)
		}
		m2, err := ParseMutation(again)
		if err != nil {
			t.Fatalf("re-encoded mutation is invalid: %v", err)
		}
		if !reflect.DeepEqual(m, m2) {
			t.Fatalf("re-encoded mutation differs:\n%#v\n%#v", m, m2)
		}
	})
}

func TestMutationHLC(t *testing.T) {
	ts, ok := MutationHLC(updateMutation(t, "patient", map[string]any{"phone": "1"}))
	if !ok || ts.String() != testHLC {
		t.Errorf("MutationHLC() = %v, %v; want %s", ts, ok, testHLC)
	}
	for _, raw := range []string{`{}`, `{"hlc":42}`, `{"hlc":"1796342400000:0:a"}`, `[]`} {
		if _, ok := MutationHLC([]byte(raw)); ok {
			t.Errorf("MutationHLC(%s) reported a valid HLC", raw)
		}
	}
}
