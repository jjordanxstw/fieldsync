import type { FieldValue } from './types';

/** Maps field names to the HLC of the write that last set them. */
export type FieldClocks = Record<string, string>;

/**
 * Applies a write with timestamp `hlc` to a record using field-level
 * last-writer-wins (docs/sync-protocol.md#applying-fields): a field takes the
 * new value only if it has no clock yet or `hlc` is greater than its clock.
 *
 * Updates `clocks` in place and returns the fields that won. HLC strings are
 * fixed-width ASCII, so `>` compares them correctly. Callers must only pass
 * field names from the schema.
 */
export function applyLww(
  clocks: FieldClocks,
  fields: Record<string, FieldValue>,
  hlc: string,
): Record<string, FieldValue> {
  const won: Record<string, FieldValue> = {};
  for (const [name, value] of Object.entries(fields)) {
    if (Object.hasOwn(clocks, name) && !(hlc > clocks[name])) {
      continue;
    }
    clocks[name] = hlc;
    won[name] = value;
  }
  return won;
}
