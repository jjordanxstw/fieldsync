package domain

import (
	"regexp"
	"testing"
)

var identifier = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// TestSchemaInvariants checks rules that the storage layer and the protocol
// rely on.
func TestSchemaInvariants(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range Entities() {
		if !identifier.MatchString(e.Name) || !identifier.MatchString(e.Table) {
			t.Errorf("entity %q or table %q is not a safe SQL identifier", e.Name, e.Table)
		}
		if len(e.Fields) == 0 {
			t.Errorf("entity %s has no fields", e.Name)
		}
		if got, ok := LookupEntity(e.Name); !ok || got != e {
			t.Errorf("LookupEntity(%q) does not return the entity", e.Name)
		}
		for i := range e.Fields {
			f := &e.Fields[i]
			if !identifier.MatchString(f.Name) || f.Name == "id" || f.Name == "field_hlcs" {
				t.Errorf("%s.%s is not a usable column name", e.Name, f.Name)
			}
			if got, ok := e.Field(f.Name); !ok || got != f {
				t.Errorf("%s.Field(%q) does not return the field", e.Name, f.Name)
			}
			switch f.Policy {
			case PolicyLWW, PolicyImmutable, PolicyReviewRequired, PolicyAddWins:
			default:
				t.Errorf("%s.%s has unknown policy %q", e.Name, f.Name, f.Policy)
			}
			if f.Immutable() && !f.Required {
				t.Errorf("%s.%s is immutable but optional, so it could never be set", e.Name, f.Name)
			}
			switch f.Type {
			case TypeString:
				if f.MinLen < 1 || f.MaxLen < f.MinLen {
					t.Errorf("%s.%s has bad length bounds", e.Name, f.Name)
				}
			case TypeInteger, TypeDecimal:
				if f.Max <= f.Min {
					t.Errorf("%s.%s has bad numeric bounds", e.Name, f.Name)
				}
			case TypeEnum:
				if len(f.Values) == 0 {
					t.Errorf("%s.%s has no enum values", e.Name, f.Name)
				}
			case TypeRef:
				if !seen[f.Ref] {
					t.Errorf("%s.%s refers to %q, which is not listed before it", e.Name, f.Name, f.Ref)
				}
				if !f.Immutable() {
					t.Errorf("%s.%s is a reference but not immutable", e.Name, f.Name)
				}
			case TypeDate, TypeTimestamp, TypeStringSet:
			default:
				t.Errorf("%s.%s has unknown type %q", e.Name, f.Name, f.Type)
			}
		}
		seen[e.Name] = true
	}
}

func TestLookupUnknown(t *testing.T) {
	if _, ok := LookupEntity("clinic"); ok {
		t.Error("LookupEntity(clinic) found an entity")
	}
	patient, _ := LookupEntity("patient")
	if _, ok := patient.Field("pulse_bpm"); ok {
		t.Error("patient.Field(pulse_bpm) found a field")
	}
}
