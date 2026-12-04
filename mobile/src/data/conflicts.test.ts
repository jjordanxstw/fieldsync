import type { SqlDatabase } from '../db/database';
import { migrate } from '../db/migrations';
import { openNodeDatabase } from '../testing/node-database';
import { countConflicts, listConflicts, readConflicts, saveConflicts } from './conflicts';

const id = '01a23e22-d580-7000-8000-000000000001';
const a = { hlc: '1796342400000:00000:device-a', value: ['penicillin'] };
const b = { hlc: '1796342460000:00000:device-b', value: [] };

describe('conflicts', () => {
  let db: SqlDatabase;

  beforeEach(async () => {
    db = openNodeDatabase();
    await migrate(db);
  });

  afterEach(async () => {
    await db.close();
  });

  it('saves, replaces and deletes conflict states', async () => {
    await saveConflicts(db, 'patient', id, { allergies: [a, b] });
    expect(await readConflicts(db, 'patient', id)).toEqual({ allergies: [a, b] });
    expect(await listConflicts(db)).toEqual([
      { entity: 'patient', entityId: id, field: 'allergies', candidates: [a, b] },
    ]);

    await saveConflicts(db, 'patient', id, { allergies: [b, a] });
    expect(await readConflicts(db, 'patient', id)).toEqual({ allergies: [b, a] });
    expect(await countConflicts(db)).toBe(1);

    await saveConflicts(db, 'patient', id, { allergies: [] });
    expect(await readConflicts(db, 'patient', id)).toEqual({});
    expect(await countConflicts(db)).toBe(0);
  });

  it('skips stored states of fields this app version does not know', async () => {
    await db.run(
      "INSERT INTO conflicts (entity, entity_id, field, candidates) VALUES ('patient', ?, 'medications', '[]')",
      [id],
    );
    expect(await readConflicts(db, 'patient', id)).toEqual({});
  });
});
