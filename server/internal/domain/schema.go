// Package domain defines the synced entities, their fields and conflict
// policies, and the validation of mutations, as specified in
// docs/sync-protocol.md.
package domain

// FieldType is the type of a synced field.
type FieldType string

// Field types, as listed in docs/sync-protocol.md#field-types.
const (
	TypeString    FieldType = "string"
	TypeEnum      FieldType = "enum"
	TypeInteger   FieldType = "integer"
	TypeDecimal   FieldType = "decimal"
	TypeDate      FieldType = "date"
	TypeTimestamp FieldType = "timestamp"
	TypeStringSet FieldType = "string_set"
	TypeRef       FieldType = "ref"
)

// Policy is the conflict policy of a field.
type Policy string

// Conflict policies, as listed in docs/sync-protocol.md#conflict-policies.
const (
	// PolicyLWW resolves concurrent writes by the highest HLC.
	PolicyLWW Policy = "lww"
	// PolicyImmutable fields are set when a record is created and never
	// change.
	PolicyImmutable Policy = "immutable"
	// PolicyReviewRequired fields take their value by last-writer-wins, but a
	// write that did not see the current value opens a conflict that keeps
	// every competing value until a person resolves it.
	PolicyReviewRequired Policy = "review_required"
	// PolicyAddWins applies to TypeStringSet fields. Mutations add and remove
	// items; an item stays while it has an addition that no removal has seen.
	PolicyAddWins Policy = "add_wins"
)

// Field describes one synced field of an entity.
type Field struct {
	// Name is the field name in mutations and the column name in storage.
	Name     string
	Type     FieldType
	Required bool
	Policy   Policy
	// MinLen and MaxLen bound the length of TypeString values, in code
	// points.
	MinLen, MaxLen int
	// Min and Max bound TypeInteger and TypeDecimal values (inclusive).
	Min, Max float64
	// Values lists the allowed TypeEnum values.
	Values []string
	// Ref names the entity a TypeRef field points to.
	Ref string
}

// Immutable reports whether the field can only be set at creation.
func (f *Field) Immutable() bool {
	return f.Policy == PolicyImmutable
}

// HasBase reports whether a mutation may name the writes it replaces for
// this field (docs/sync-protocol.md#base-clocks).
func (f *Field) HasBase() bool {
	return f.Policy == PolicyReviewRequired || f.Policy == PolicyAddWins
}

// Entity describes a synced entity type.
type Entity struct {
	// Name is the entity name used in mutations.
	Name string
	// Table is the storage table that holds the entity's records.
	Table string
	// Fields lists the entity's fields in schema order.
	Fields []Field

	byName map[string]*Field
}

// Field returns the field with the given name.
func (e *Entity) Field(name string) (*Field, bool) {
	f, ok := e.byName[name]
	return f, ok
}

// Limits on string_set values.
const (
	maxSetItems   = 50
	maxSetItemLen = 100
)

func stringField(name string, required bool, maxLen int, policy Policy) Field {
	return Field{Name: name, Type: TypeString, Required: required, Policy: policy, MinLen: 1, MaxLen: maxLen}
}

func numberField(name string, typ FieldType, minVal, maxVal float64) Field {
	return Field{Name: name, Type: typ, Policy: PolicyLWW, Min: minVal, Max: maxVal}
}

func refField(name, target string) Field {
	return Field{Name: name, Type: TypeRef, Required: true, Policy: PolicyImmutable, Ref: target}
}

func timestampField(name string, policy Policy) Field {
	return Field{Name: name, Type: TypeTimestamp, Required: true, Policy: policy}
}

// entityList is the schema from docs/sync-protocol.md#entities, in
// dependency order: an entity only refers to entities listed before it.
var entityList = []*Entity{
	{
		Name:  "patient",
		Table: "patients",
		Fields: []Field{
			stringField("given_name", true, 100, PolicyLWW),
			stringField("family_name", true, 100, PolicyLWW),
			{Name: "sex", Type: TypeEnum, Required: true, Policy: PolicyLWW, Values: []string{"female", "male", "other", "unknown"}},
			{Name: "date_of_birth", Type: TypeDate, Policy: PolicyLWW},
			stringField("phone", false, 30, PolicyLWW),
			stringField("village", false, 100, PolicyLWW),
			{Name: "allergies", Type: TypeStringSet, Policy: PolicyReviewRequired},
			{Name: "tags", Type: TypeStringSet, Policy: PolicyAddWins},
		},
	},
	{
		Name:  "visit",
		Table: "visits",
		Fields: []Field{
			refField("patient_id", "patient"),
			timestampField("visited_at", PolicyLWW),
			stringField("location", false, 200, PolicyLWW),
			stringField("reason", false, 500, PolicyLWW),
		},
	},
	{
		Name:  "vitals",
		Table: "vitals",
		Fields: []Field{
			refField("visit_id", "visit"),
			timestampField("recorded_at", PolicyLWW),
			numberField("systolic_mmhg", TypeInteger, 40, 300),
			numberField("diastolic_mmhg", TypeInteger, 20, 200),
			numberField("pulse_bpm", TypeInteger, 20, 250),
			numberField("temperature_c", TypeDecimal, 25, 45),
			numberField("weight_kg", TypeDecimal, 0.2, 500),
		},
	},
	{
		Name:  "note",
		Table: "notes",
		Fields: []Field{
			refField("visit_id", "visit"),
			stringField("author", true, 100, PolicyImmutable),
			stringField("body", true, 5000, PolicyImmutable),
			timestampField("written_at", PolicyImmutable),
		},
	},
}

var entitiesByName = func() map[string]*Entity {
	m := make(map[string]*Entity, len(entityList))
	for _, e := range entityList {
		e.byName = make(map[string]*Field, len(e.Fields))
		for i := range e.Fields {
			e.byName[e.Fields[i].Name] = &e.Fields[i]
		}
		m[e.Name] = e
	}
	return m
}()

// LookupEntity returns the entity with the given name.
func LookupEntity(name string) (*Entity, bool) {
	e, ok := entitiesByName[name]
	return e, ok
}

// Entities returns every entity in dependency order: an entity only refers
// to entities that come before it. The caller must not modify the result.
func Entities() []*Entity {
	return entityList
}
