import { applyChange, applyWrite, emptyState, sameValue, setItems } from './merge';
import { entity } from './schema';

const patient = entity('patient');
const h1 = '1796342400000:00000:device-a';
const h2 = '1796342460000:00000:device-b';
const h3 = '1796342520000:00000:device-c';

describe('sameValue', () => {
  it('compares sets without regard to order and scalars exactly', () => {
    expect(sameValue(['a', 'b'], ['b', 'a'])).toBe(true);
    expect(sameValue(['a'], ['a', 'a'])).toBe(false);
    expect(sameValue([], null)).toBe(false);
    expect(sameValue(null, null)).toBe(true);
    expect(sameValue('a', ['a'])).toBe(false);
    expect(sameValue(72, 72)).toBe(true);
  });
});

describe('setItems', () => {
  it('sorts by code point, not UTF-16 unit', () => {
    const tags = new Map(['😀', 'Ａ', 'b', 'B'].map((item) => [item, [h1]]));
    expect(setItems(tags)).toEqual(['B', 'b', 'Ａ', '😀']);
    expect(setItems(undefined)).toEqual([]);
  });

  it('keeps items named like Object.prototype members', () => {
    const state = emptyState();
    applyWrite(patient, state, {
      hlc: h1,
      fields: { tags: { add: ['__proto__', 'constructor'] } },
    });
    expect(state.values.tags).toEqual(['__proto__', 'constructor']);
    expect(Object.getPrototypeOf(state.itemTags)).toBe(Object.prototype);
  });
});

describe('applyChange', () => {
  it("adopts the server's conflict states and clears closed ones", () => {
    const state = emptyState();
    applyWrite(patient, state, { hlc: h1, fields: { allergies: ['penicillin'] } });
    const candidates = [
      { hlc: h1, value: ['penicillin'] },
      { hlc: h2, value: [] },
    ];

    let effect = applyChange(patient, state, {
      hlc: h2,
      fields: { allergies: [] },
      conflicts: { allergies: candidates },
    });
    expect(effect.fields).toEqual({ allergies: [] });
    expect(state.conflicts).toEqual({ allergies: candidates });

    effect = applyChange(patient, state, {
      hlc: h3,
      fields: { allergies: ['latex'] },
      conflicts: { allergies: [] },
    });
    expect(effect.conflicts).toEqual({ allergies: [] });
    expect(state.conflicts).toEqual({});
    expect(state.values.allergies).toEqual(['latex']);
  });

  it('ignores conflict states of fields that are not review-required', () => {
    const state = emptyState();
    applyChange(patient, state, {
      hlc: h1,
      fields: {},
      conflicts: { village: [{ hlc: h1, value: 'x' }], nickname: [] },
    });
    expect(state.conflicts).toEqual({});
  });

  it('cancels only the addition tags the change names', () => {
    const state = emptyState();
    applyWrite(patient, state, { hlc: h1, fields: { tags: { add: ['follow-up'] } } });
    applyWrite(patient, state, { hlc: h3, fields: { tags: { add: ['follow-up'] } } });

    applyChange(patient, state, {
      hlc: h2,
      fields: { tags: { remove: ['follow-up'] } },
      base: { tags: [h1] },
    });

    expect(state.values.tags).toEqual(['follow-up']);
    expect(state.itemTags.tags.get('follow-up')).toEqual([h3]);
  });

  it('changes nothing when a device applies its own change again', () => {
    const state = emptyState();
    const write = {
      hlc: h1,
      fields: { given_name: 'Amara', allergies: ['penicillin'], tags: { add: ['follow-up'] } },
    };
    const effect = applyWrite(patient, state, write);
    const before = structuredClone(state);

    const again = applyChange(patient, state, { hlc: h1, fields: effect.fields });

    expect(again.fields).toEqual({});
    expect(state).toEqual(before);
  });
});
