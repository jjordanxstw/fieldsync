import rawVectors from '../../../testdata/merge-vectors.json';
import { applyWrite, type Effect, isEmptyEffect, type RecordState } from './merge';
import { entity, type EntityName } from './schema';
import type { Base, Candidate, FieldValue, MutationValue } from './types';

interface StateJson {
  values: Record<string, FieldValue>;
  clocks: Record<string, string>;
  item_tags: Record<string, Record<string, string[]>>;
  conflicts: Record<string, Candidate[]>;
}

interface MergeVectors {
  entity: EntityName;
  cases: {
    name: string;
    state: StateJson;
    steps: {
      write: { hlc: string; fields: Record<string, MutationValue>; base?: Base };
      change: unknown;
    }[];
    final: StateJson;
  }[];
}

// Shared with the Go implementation in server/internal/domain.
const vectors = rawVectors as unknown as MergeVectors;

function decodeState(json: StateJson): RecordState {
  const copy = structuredClone(json);
  return {
    values: copy.values,
    clocks: copy.clocks,
    itemTags: Object.fromEntries(
      Object.entries(copy.item_tags).map(([field, items]) => [
        field,
        new Map(Object.entries(items)),
      ]),
    ),
    conflicts: copy.conflicts,
  };
}

function encodeState(state: RecordState): StateJson {
  return {
    values: state.values,
    clocks: state.clocks,
    item_tags: Object.fromEntries(
      Object.entries(state.itemTags).map(([field, tags]) => [field, Object.fromEntries(tags)]),
    ),
    conflicts: state.conflicts,
  };
}

/** The change a write produces, as it appears in the vectors and on the wire. */
function changeOf(effect: Effect): unknown {
  if (isEmptyEffect(effect)) {
    return null;
  }
  return {
    fields: effect.fields,
    ...(Object.keys(effect.base).length > 0 ? { base: effect.base } : {}),
    ...(Object.keys(effect.conflicts).length > 0 ? { conflicts: effect.conflicts } : {}),
  };
}

describe('shared merge vectors', () => {
  const def = entity(vectors.entity);

  it('has cases', () => {
    expect(vectors.cases.length).toBeGreaterThan(0);
  });

  it.each(vectors.cases)('$name', ({ state, steps, final }) => {
    const replica = decodeState(state);
    for (const step of steps) {
      expect(changeOf(applyWrite(def, replica, structuredClone(step.write)))).toEqual(step.change);
    }
    expect(encodeState(replica)).toEqual(final);
  });
});
