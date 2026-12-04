/**
 * Merging writes into a record with each field's conflict policy, as
 * specified in docs/sync-protocol.md#merging-writes. The server implements
 * the same rules in server/internal/domain; the shared merge vectors keep the
 * two in step.
 */
import type { FieldClocks } from './lww';
import type { EntityDef } from './schema';
import type { Base, Candidate, Change, FieldValue, MutationValue, SetOperation } from './types';
import { compareCodePoints } from './validation';

/**
 * Addition tags of an `add_wins` set: every item mapped to the HLCs of the
 * writes that added it and that no removal has cancelled, in order. Items are
 * user input, so they are kept in a `Map`, never as object keys.
 */
export type ItemTags = Map<string, string[]>;

/** What a replica keeps about one record in order to merge writes into it. */
export interface RecordState {
  /**
   * Current field values. Merging reads the values of `review_required`
   * fields and updates every value a write changes; the value of an
   * `add_wins` field is its list of items.
   */
  values: Record<string, FieldValue>;
  /** HLC of the write that set each `lww`, `immutable` and `review_required` field. */
  clocks: FieldClocks;
  /** Item tags of each `add_wins` field that has items. */
  itemTags: Record<string, ItemTags>;
  /** Candidates of each `review_required` field with an open conflict, in HLC order. */
  conflicts: Record<string, Candidate[]>;
}

/** A write to merge: the HLC, fields and base of a validated mutation. */
export interface Write {
  hlc: string;
  fields: Record<string, MutationValue>;
  base?: Base;
}

/**
 * What applying a write changed: the content of the change the server
 * appends to its change log (docs/sync-protocol.md#changes).
 */
export interface Effect {
  /** Fields that won by last-writer-wins, and the effective set operations. */
  fields: Record<string, MutationValue>;
  /** Addition tags cancelled by removals, per `add_wins` field, in order. */
  base: Base;
  /** Conflicts the write opened, changed or closed (an empty list). */
  conflicts: Record<string, Candidate[]>;
}

/** Returns the state of a record that does not exist yet. */
export function emptyState(): RecordState {
  return { values: {}, clocks: {}, itemTags: {}, conflicts: {} };
}

/** Reports whether a write changed nothing. */
export function isEmptyEffect(effect: Effect): boolean {
  return Object.keys(effect.fields).length === 0 && Object.keys(effect.conflicts).length === 0;
}

/** The items of a set, in code point order. */
export function setItems(tags: ItemTags | undefined): string[] {
  return [...(tags?.keys() ?? [])].sort(compareCodePoints);
}

/**
 * Reports whether two field values are equal: both null, the same scalar, or
 * sets with the same items in any order.
 */
export function sameValue(a: FieldValue, b: FieldValue): boolean {
  if (Array.isArray(a) || Array.isArray(b)) {
    if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) {
      return false;
    }
    const x = [...a].sort();
    const y = [...b].sort();
    return x.every((item, i) => item === y[i]);
  }
  return a === b;
}

/**
 * Merges a write into a record field by field and returns what changed.
 * Fields that are not part of the entity are ignored. The server applies
 * every pushed mutation this way, and a device applies its own writes this
 * way. Applying the same write twice changes nothing the second time.
 */
export function applyWrite(entity: EntityDef, state: RecordState, write: Write): Effect {
  const effect: Effect = { fields: {}, base: {}, conflicts: {} };
  for (const field of entity.fields) {
    if (!Object.hasOwn(write.fields, field.name)) {
      continue;
    }
    const seen = write.base?.[field.name] ?? [];
    const value = write.fields[field.name];
    if (field.policy === 'add_wins') {
      applySetOperation(state, effect, field.name, value as SetOperation, write.hlc, seen);
      continue;
    }
    if (field.policy === 'review_required') {
      applyReview(state, effect, field.name, value as FieldValue, write.hlc, seen);
    }
    applyLastWriter(state, effect, field.name, value as FieldValue, write.hlc);
  }
  return effect;
}

/**
 * Applies a pulled change (docs/sync-protocol.md#applying-changes): fields
 * by last-writer-wins, set operations with the tags the change cancelled,
 * and the server's conflict states as they are. Returns the fields that
 * changed and the conflict states that were taken over.
 */
export function applyChange(
  entity: EntityDef,
  state: RecordState,
  change: Pick<Change, 'hlc' | 'fields' | 'base' | 'conflicts'>,
): Effect {
  const effect: Effect = { fields: {}, base: {}, conflicts: {} };
  for (const field of entity.fields) {
    if (!Object.hasOwn(change.fields, field.name)) {
      continue;
    }
    const value = change.fields[field.name];
    if (field.policy === 'add_wins') {
      const seen = change.base?.[field.name] ?? [];
      applySetOperation(state, effect, field.name, value as SetOperation, change.hlc, seen);
    } else {
      applyLastWriter(state, effect, field.name, value as FieldValue, change.hlc);
    }
  }
  for (const field of entity.fields) {
    const candidates = change.conflicts?.[field.name];
    if (field.policy !== 'review_required' || candidates === undefined) {
      continue;
    }
    if (candidates.length === 0) {
      delete state.conflicts[field.name];
    } else {
      state.conflicts[field.name] = candidates;
    }
    effect.conflicts[field.name] = candidates;
  }
  return effect;
}

function applyLastWriter(
  state: RecordState,
  effect: Effect,
  name: string,
  value: FieldValue,
  hlc: string,
): void {
  // HLC strings are fixed-width ASCII, so > compares them correctly.
  if (Object.hasOwn(state.clocks, name) && !(hlc > state.clocks[name])) {
    return;
  }
  state.clocks[name] = hlc;
  state.values[name] = value;
  effect.fields[name] = value;
}

/** Updates the open conflict of a `review_required` field. */
function applyReview(
  state: RecordState,
  effect: Effect,
  name: string,
  value: FieldValue,
  hlc: string,
  seen: readonly string[],
): void {
  const open = Object.hasOwn(state.conflicts, name) ? state.conflicts[name] : undefined;
  let candidates: Candidate[] = [];
  if (open !== undefined) {
    candidates = open;
  } else if (Object.hasOwn(state.clocks, name)) {
    candidates = [{ hlc: state.clocks[name], value: state.values[name] ?? null }];
  }
  const next = collapse([...candidates.filter((c) => !seen.includes(c.hlc)), { hlc, value }]);
  const conflict = next.length >= 2 ? next : undefined;
  if (sameCandidates(open, conflict)) {
    return;
  }
  if (conflict === undefined) {
    delete state.conflicts[name];
    effect.conflicts[name] = [];
  } else {
    state.conflicts[name] = conflict;
    effect.conflicts[name] = conflict;
  }
}

/** Sorts candidates by HLC, keeping only the newest of those with equal values. */
function collapse(candidates: Candidate[]): Candidate[] {
  const sorted = [...candidates].sort((a, b) => (a.hlc < b.hlc ? -1 : a.hlc > b.hlc ? 1 : 0));
  let kept: Candidate[] = [];
  for (const c of sorted) {
    kept = kept.filter((k) => !sameValue(k.value, c.value));
    kept.push(c);
  }
  return kept;
}

/** HLCs are unique per write, so comparing them is enough. */
function sameCandidates(a: Candidate[] | undefined, b: Candidate[] | undefined): boolean {
  if (a === undefined || b === undefined) {
    return a === b;
  }
  return a.length === b.length && a.every((c, i) => c.hlc === b[i].hlc);
}

/** Applies a set operation to an `add_wins` field. */
function applySetOperation(
  state: RecordState,
  effect: Effect,
  name: string,
  operation: SetOperation,
  hlc: string,
  seen: readonly string[],
): void {
  const tags: ItemTags = Object.hasOwn(state.itemTags, name) ? state.itemTags[name] : new Map();
  const removed: string[] = [];
  const cancelled = new Set<string>();
  for (const item of operation.remove ?? []) {
    const current = tags.get(item) ?? [];
    const gone = current.filter((tag) => seen.includes(tag));
    if (gone.length === 0) {
      continue;
    }
    removed.push(item);
    gone.forEach((tag) => cancelled.add(tag));
    const rest = current.filter((tag) => !seen.includes(tag));
    if (rest.length === 0) {
      tags.delete(item);
    } else {
      tags.set(item, rest);
    }
  }
  const added: string[] = [];
  for (const item of operation.add ?? []) {
    const current = tags.get(item) ?? [];
    if (current.includes(hlc)) {
      continue;
    }
    tags.set(item, [...current, hlc].sort());
    added.push(item);
  }

  if (tags.size === 0) {
    delete state.itemTags[name];
  } else {
    state.itemTags[name] = tags;
  }
  state.values[name] = setItems(tags);
  if (added.length + removed.length > 0) {
    effect.fields[name] = {
      ...(added.length > 0 ? { add: added } : {}),
      ...(removed.length > 0 ? { remove: removed } : {}),
    };
  }
  if (cancelled.size > 0) {
    effect.base[name] = [...cancelled].sort();
  }
}
