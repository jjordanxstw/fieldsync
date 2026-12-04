import type { SqlDatabase } from '../db/database';
import { migrate } from '../db/migrations';
import { entity } from '../domain/schema';
import { openNodeDatabase } from '../testing/node-database';
import type { FieldValue } from '../domain/types';
import { applyWriteToRecord, decodeColumn, encodeColumn, readRecord } from './records';

/** Applies a plain write and returns the fields that won. */
async function applyFields(
  db: SqlDatabase,
  name: 'patient' | 'vitals',
  id: string,
  fields: Record<string, FieldValue>,
  hlc: string,
): Promise<Record<string, unknown>> {
  return (await applyWriteToRecord(db, name, id, { hlc, fields })).fields;
}

const id = '01a23e22-d580-7000-8000-000000000001';
const older = '1796342400000:00000:device-a';
const newer = '1796342400000:00001:device-b';

describe('applyFields', () => {
  let db: SqlDatabase;

  beforeEach(async () => {
    db = openNodeDatabase();
    await migrate(db);
  });

  afterEach(async () => {
    await db.close();
  });

  it('creates a missing record from whatever fields arrive', async () => {
    const won = await applyFields(db, 'patient', id, { village: 'Riverside' }, older);
    expect(won).toEqual({ village: 'Riverside' });
    expect(await readRecord(db, 'patient', id)).toMatchObject({
      id,
      village: 'Riverside',
      given_name: null,
    });
  });

  it('applies newer writes and ignores older ones, field by field', async () => {
    await applyFields(db, 'patient', id, { given_name: 'Amara', village: 'Riverside' }, newer);
    const won = await applyFields(
      db,
      'patient',
      id,
      { given_name: 'Old name', phone: '+15550100' },
      older,
    );

    expect(won).toEqual({ phone: '+15550100' });
    expect(await readRecord(db, 'patient', id)).toMatchObject({
      given_name: 'Amara',
      village: 'Riverside',
      phone: '+15550100',
    });
  });

  it('is idempotent', async () => {
    await applyFields(db, 'vitals', id, { pulse_bpm: 72 }, older);
    expect(await applyFields(db, 'vitals', id, { pulse_bpm: 72 }, older)).toEqual({});
  });

  it('ignores fields that are not in the schema', async () => {
    const won = await applyFields(
      db,
      'patient',
      id,
      // JSON.parse creates an own "__proto__" key, as a decoded change would.
      JSON.parse('{"village":"Riverside","blood_type":"O+","__proto__":"x"}'),
      older,
    );
    expect(won).toEqual({ village: 'Riverside' });
  });

  it('round-trips every field type', async () => {
    await applyFields(
      db,
      'vitals',
      id,
      {
        visit_id: '01a23e3e-4cc0-7000-8000-000000000002',
        recorded_at: '2026-12-04T08:35:00.000Z',
        pulse_bpm: 72,
        temperature_c: 36.6,
        weight_kg: null,
      },
      older,
    );
    expect(await readRecord(db, 'vitals', id)).toEqual({
      id,
      visit_id: '01a23e3e-4cc0-7000-8000-000000000002',
      recorded_at: '2026-12-04T08:35:00.000Z',
      systolic_mmhg: null,
      diastolic_mmhg: null,
      pulse_bpm: 72,
      temperature_c: 36.6,
      weight_kg: null,
    });
  });
});

describe('column encoding', () => {
  const allergies = entity('patient').fields.find((f) => f.name === 'allergies')!;
  const village = entity('patient').fields.find((f) => f.name === 'village')!;

  it('stores string sets as JSON and other values as they are', () => {
    expect(encodeColumn(allergies, ['latex'])).toBe('["latex"]');
    expect(decodeColumn(allergies, '["latex"]')).toEqual(['latex']);
    expect(encodeColumn(village, 'Riverside')).toBe('Riverside');
    expect(encodeColumn(allergies, null)).toBeNull();
    expect(decodeColumn(allergies, null)).toBeNull();
  });
});
