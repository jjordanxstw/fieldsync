package domain

import "github.com/jjordanxstw/fieldsync/server/internal/hlc"

// FieldClocks maps field names to the HLC of the write that last set them.
type FieldClocks map[string]hlc.Timestamp

// ApplyLWW applies a write with timestamp ts to a record, using field-level
// last-writer-wins: a field takes the new value only if the record has no
// clock for it yet or ts is greater than that clock. It updates clocks in
// place and returns the fields that won, which is empty if every field had
// already been written with a higher timestamp.
//
// Applying the same set of writes in any order, any number of times, gives
// the same final values and clocks, which is what makes replicas converge.
func ApplyLWW(clocks FieldClocks, fields map[string]any, ts hlc.Timestamp) map[string]any {
	won := make(map[string]any, len(fields))
	for name, value := range fields {
		if current, ok := clocks[name]; ok && !ts.After(current) {
			continue
		}
		clocks[name] = ts
		won[name] = value
	}
	return won
}
