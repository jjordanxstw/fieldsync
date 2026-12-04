import { ENTITIES, entity, lookupEntity, lookupField } from './schema';

const identifier = /^[a-z][a-z0-9_]*$/;

describe('schema', () => {
  it('only uses safe SQL identifiers and refers to earlier entities', () => {
    const seen = new Set<string>();
    for (const e of ENTITIES) {
      expect(e.name).toMatch(identifier);
      expect(e.table).toMatch(identifier);
      for (const f of e.fields) {
        expect(f.name).toMatch(identifier);
        expect(['id', 'field_hlcs']).not.toContain(f.name);
        if (f.policy === 'immutable') {
          expect({ field: f.name, required: f.required }).toEqual({
            field: f.name,
            required: true,
          });
        }
        if (f.type === 'ref') {
          expect(seen.has(f.ref ?? '')).toBe(true);
          expect(f.policy).toBe('immutable');
        }
      }
      seen.add(e.name);
    }
  });

  it('looks up entities and fields without touching Object.prototype', () => {
    expect(lookupEntity('patient')?.table).toBe('patients');
    expect(lookupEntity('constructor')).toBeUndefined();
    expect(lookupField('patient', 'sex')?.type).toBe('enum');
    expect(lookupField('patient', 'toString')).toBeUndefined();
    expect(lookupField('clinic', 'name')).toBeUndefined();
  });

  it('throws for an unknown entity name', () => {
    expect(() => entity('clinic' as never)).toThrow('unknown entity clinic');
  });
});
