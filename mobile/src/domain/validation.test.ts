import rawVectors from '../../../testdata/mutation-vectors.json';
import { entity } from './schema';
import {
  codePointLength,
  compareCodePoints,
  type ErrorCode,
  isUuid,
  isValidDate,
  isValidTimestamp,
  validateFieldValue,
  validateMutation,
} from './validation';

interface MutationVectors {
  valid: { name: string; mutation: unknown }[];
  invalid: { name: string; mutation: unknown; error: { code: ErrorCode; field?: string } }[];
}

// Shared with the Go implementation in server/internal/domain.
const vectors = rawVectors as unknown as MutationVectors;

describe('shared mutation vectors', () => {
  it.each(vectors.valid)('accepts: $name', ({ mutation }) => {
    const result = validateMutation(mutation);
    if (!result.ok) {
      throw new Error(`rejected: ${JSON.stringify(result.error)}`);
    }
    expect(result.mutation).toEqual(mutation);
  });

  it.each(vectors.invalid)('rejects: $name', ({ mutation, error }) => {
    const result = validateMutation(mutation);
    if (result.ok) {
      throw new Error('accepted an invalid mutation');
    }
    expect({ code: result.error.code, field: result.error.field }).toEqual(error);
    expect(result.error.message).not.toBe('');
  });
});

describe('validateMutation', () => {
  const base = {
    id: '01a23e59-c400-7000-8000-000000000999',
    entity: 'vitals',
    entity_id: '01a23e22-d580-7000-8000-000000000001',
    op: 'update',
    hlc: '1796342400000:00000:device-a',
  };

  it('rejects values that JSON cannot carry', () => {
    for (const value of [NaN, Infinity, undefined]) {
      const result = validateMutation({ ...base, fields: { temperature_c: value } });
      expect(result).toMatchObject({
        ok: false,
        error: { code: 'invalid_field', field: 'temperature_c' },
      });
    }
  });

  it('rejects non-object fields', () => {
    for (const fields of [null, 'pulse_bpm', ['pulse_bpm'], 3]) {
      expect(validateMutation({ ...base, fields })).toMatchObject({
        ok: false,
        error: { code: 'invalid_mutation', field: 'fields' },
      });
    }
  });

  it('reports a non-string entity as invalid_mutation', () => {
    expect(validateMutation({ ...base, entity: 3, fields: { pulse_bpm: 70 } })).toMatchObject({
      ok: false,
      error: { code: 'invalid_mutation', field: 'entity' },
    });
  });

  it('reports the first unknown field in code point order', () => {
    // U+FF21 (fullwidth A) sorts before U+1F600 by code point, but after it
    // by UTF-16 code unit, so a plain sort would report the emoji first.
    const result = validateMutation({ ...base, fields: { '\u{1F600}': 1, Ａ: 1 } });
    expect(result).toMatchObject({ ok: false, error: { code: 'unknown_field', field: 'Ａ' } });
  });
});

describe('validateFieldValue', () => {
  const patient = entity('patient');
  const field = (name: string) => {
    const f = patient.fields.find((x) => x.name === name);
    if (f === undefined) {
      throw new Error(`no field ${name}`);
    }
    return f;
  };

  it('accepts valid values and null for optional fields', () => {
    expect(validateFieldValue(field('given_name'), 'Amara')).toBeNull();
    expect(validateFieldValue(field('phone'), null)).toBeNull();
    expect(validateFieldValue(field('allergies'), ['latex', 'Latex'])).toBeNull();
  });

  it('rejects null for required fields with a message for forms', () => {
    expect(validateFieldValue(field('family_name'), null)).toEqual({
      code: 'invalid_field',
      field: 'family_name',
      message: 'must not be null',
    });
  });
});

describe('helpers', () => {
  it('counts code points', () => {
    expect(codePointLength('')).toBe(0);
    expect(codePointLength('ก')).toBe(1);
    expect(codePointLength('😀')).toBe(1);
    expect(codePointLength('é')).toBe(2);
  });

  it('compares by code point', () => {
    expect(compareCodePoints('a', 'b')).toBe(-1);
    expect(compareCodePoints('b', 'a')).toBe(1);
    expect(compareCodePoints('a', 'a')).toBe(0);
    expect(compareCodePoints('a', 'ab')).toBe(-1);
    expect(compareCodePoints('ab', 'a')).toBe(1);
    expect(compareCodePoints('Ａ', '\u{1F600}')).toBe(-1);
  });

  it('checks UUIDs', () => {
    expect(isUuid('01a23e22-d580-7000-8000-000000000001')).toBe(true);
    expect(isUuid('01A23E22-D580-7000-8000-000000000001')).toBe(false);
    expect(isUuid(42)).toBe(false);
  });

  it.each([
    ['2000-02-29', true],
    ['2100-02-29', false],
    ['1900-02-28', true],
    ['2024-04-31', false],
    ['2024-00-10', false],
    ['2024-01-00', false],
    ['2101-01-01', false],
  ])('date %s is valid: %s', (value, valid) => {
    expect(isValidDate(value)).toBe(valid);
  });

  it.each([
    ['2026-12-04T23:59:59.999Z', true],
    ['2026-12-04T24:00:00.000Z', false],
    ['2026-12-04T00:60:00.000Z', false],
    ['2026-12-04T00:00:60.000Z', false],
    ['2026-02-29T00:00:00.000Z', false],
    ['2026-12-04T00:00:00.000z', false],
  ])('timestamp %s is valid: %s', (value, valid) => {
    expect(isValidTimestamp(value)).toBe(valid);
  });
});
