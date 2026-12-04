import { validateMutation } from '../domain/validation';
import { openNodeDatabase } from '../testing/node-database';
import { BASE_TIME, openTestStore, sequentialIds, type TestStore } from '../testing/store';
import { peekOutbox } from './outbox';
import { type CreateInput, InvalidWriteError, RecordNotFoundError } from './repository';
import { getSyncState } from './sync-state';

const amara: CreateInput<'patient'> = {
  given_name: 'Amara',
  family_name: 'Okafor',
  sex: 'female',
  date_of_birth: '1990-05-17',
  allergies: ['penicillin'],
};

async function fieldClocks(store: TestStore, table: string, id: string) {
  const row = await store.db.first<{ field_hlcs: string }>(
    `SELECT field_hlcs FROM ${table} WHERE id = ?`,
    [id],
  );
  return JSON.parse(row?.field_hlcs ?? 'null') as Record<string, string>;
}

describe('Repository', () => {
  let store: TestStore;

  beforeEach(async () => {
    store = await openTestStore();
  });

  afterEach(async () => {
    await store.db.close();
  });

  describe('create', () => {
    it('stores the record and queues a valid create mutation', async () => {
      const patient = await store.repo.create('patient', amara);

      expect(patient).toEqual({
        id: patient.id,
        ...amara,
        phone: null,
        village: null,
        tags: [],
      });
      const [entry, ...rest] = await peekOutbox(store.db, 10);
      expect(rest).toEqual([]);
      expect(entry.mutation).toEqual({
        id: expect.any(String),
        entity: 'patient',
        entity_id: patient.id,
        op: 'create',
        hlc: `${BASE_TIME}:00000:${store.deviceId}`,
        fields: amara,
      });
      expect(validateMutation(entry.mutation).ok).toBe(true);
      expect(entry.createdAt).toBe('2026-12-04T00:00:00.000Z');
      expect(await store.repo.pendingCount()).toBe(1);
    });

    it('records the write timestamp for every field it set', async () => {
      const patient = await store.repo.create('patient', amara);
      const hlc = `${BASE_TIME}:00000:${store.deviceId}`;
      expect(await fieldClocks(store, 'patients', patient.id)).toEqual({
        given_name: hlc,
        family_name: hlc,
        sex: hlc,
        date_of_birth: hlc,
        allergies: hlc,
      });
      expect(await getSyncState(store.db, 'hlc_last')).toBe(hlc);
    });

    it('rejects invalid input without writing anything', async () => {
      await expect(
        store.repo.create('patient', { ...amara, date_of_birth: '1990-02-30' }),
      ).rejects.toMatchObject({
        name: 'InvalidWriteError',
        error: { code: 'invalid_field', field: 'date_of_birth' },
      });
      await expect(
        store.repo.create('patient', { given_name: 'Amara', sex: 'female' } as never),
      ).rejects.toThrow(InvalidWriteError);
      expect(await store.repo.list('patient')).toEqual([]);
      expect(await store.repo.pendingCount()).toBe(0);
    });

    it('rolls back the record when the outbox write fails', async () => {
      // An ID generator that repeats itself makes the second outbox insert
      // violate the unique mutation ID after the record was written.
      const db = openNodeDatabase();
      let calls = 0;
      const ids = sequentialIds(100);
      const fixed = ids();
      const repeating = () => (++calls <= 1 ? ids() : fixed);
      const s = await openTestStore({ db, newId: repeating });

      const first = await s.repo.create('patient', amara);
      await expect(s.repo.create('patient', { ...amara, given_name: 'Somchai' })).rejects.toThrow(
        /UNIQUE/,
      );
      expect(await s.repo.list('patient')).toEqual([first]);
      expect(await s.repo.pendingCount()).toBe(1);
      await db.close();
    });

    it('issues increasing timestamps even within one millisecond', async () => {
      await store.repo.create('patient', amara);
      await store.repo.create('patient', { ...amara, given_name: 'Somchai' });
      const hlcs = (await peekOutbox(store.db, 10)).map((e) => e.mutation.hlc);
      expect(hlcs).toEqual([
        `${BASE_TIME}:00000:${store.deviceId}`,
        `${BASE_TIME}:00001:${store.deviceId}`,
      ]);
    });
  });

  describe('update', () => {
    it('queues only the fields that changed', async () => {
      const patient = await store.repo.create('patient', amara);
      store.time.now += 1000;

      const updated = await store.repo.update('patient', patient.id, {
        given_name: 'Amara',
        village: 'Riverside',
        allergies: ['penicillin', 'latex'],
      });

      expect(updated).toMatchObject({ village: 'Riverside', allergies: ['penicillin', 'latex'] });
      const entries = await peekOutbox(store.db, 10);
      expect(entries).toHaveLength(2);
      const hlc = `${BASE_TIME + 1000}:00000:${store.deviceId}`;
      expect(entries[1].mutation).toMatchObject({
        op: 'update',
        entity_id: patient.id,
        hlc,
        fields: { village: 'Riverside', allergies: ['penicillin', 'latex'] },
      });
      const clocks = await fieldClocks(store, 'patients', patient.id);
      expect(clocks.village).toBe(hlc);
      expect(clocks.given_name).toBe(`${BASE_TIME}:00000:${store.deviceId}`);
    });

    it('clears optional fields with null', async () => {
      const patient = await store.repo.create('patient', amara);
      const updated = await store.repo.update('patient', patient.id, { date_of_birth: null });
      expect(updated.date_of_birth).toBeNull();
    });

    it('does nothing when no value changed', async () => {
      const patient = await store.repo.create('patient', amara);
      expect(await store.repo.update('patient', patient.id, { ...amara })).toEqual(patient);
      expect(await store.repo.pendingCount()).toBe(1);
    });

    it('rejects a record that does not exist', async () => {
      await expect(
        store.repo.update('patient', '01a23e22-d580-7000-8000-000000000999', { phone: '1' }),
      ).rejects.toThrow(RecordNotFoundError);
    });

    it('rejects a change to an immutable field', async () => {
      const patient = await store.repo.create('patient', amara);
      const visit = await store.repo.create('visit', {
        patient_id: patient.id,
        visited_at: '2026-12-04T08:30:00.000Z',
      });
      const other = await store.repo.create('patient', { ...amara, given_name: 'Somchai' });
      await expect(
        store.repo.update('visit', visit.id, { patient_id: other.id }),
      ).rejects.toMatchObject({ error: { code: 'immutable_field', field: 'patient_id' } });
      expect((await store.repo.get('visit', visit.id))?.patient_id).toBe(patient.id);
    });
  });

  describe('list', () => {
    it('filters and sorts by schema fields', async () => {
      const b = await store.repo.create('patient', { ...amara, family_name: 'Boateng' });
      const a = await store.repo.create('patient', { ...amara, family_name: 'Adeyemi' });
      await store.repo.create('visit', {
        patient_id: a.id,
        visited_at: '2026-12-04T08:30:00.000Z',
      });

      const sorted = await store.repo.list('patient', { orderBy: ['family_name', 'given_name'] });
      expect(sorted.map((p) => p.id)).toEqual([a.id, b.id]);
      expect(await store.repo.list('visit', { where: { patient_id: b.id } })).toEqual([]);
      expect(await store.repo.list('visit', { where: { patient_id: a.id } })).toHaveLength(1);
    });

    it('refuses field names that are not in the schema', async () => {
      await expect(store.repo.list('patient', { orderBy: ['name; DROP TABLE x'] })).rejects.toThrow(
        /has no field/,
      );
      await expect(store.repo.list('patient', { where: { nope: 'x' } })).rejects.toThrow(
        /has no field/,
      );
    });
  });

  it('keeps the clock monotonic across restarts', async () => {
    const db = openNodeDatabase();
    const ids = sequentialIds();
    const first = await openTestStore({ db, newId: ids, time: { now: BASE_TIME + 5000 } });
    await first.repo.create('patient', amara);

    // The device restarts with its clock set back by five seconds.
    const second = await openTestStore({ db, newId: ids, time: { now: BASE_TIME } });
    expect(second.deviceId).toBe(first.deviceId);
    await second.repo.create('patient', { ...amara, given_name: 'Somchai' });

    const hlcs = (await peekOutbox(db, 10)).map((e) => e.mutation.hlc);
    expect(hlcs[1] > hlcs[0]).toBe(true);
    expect(hlcs[1]).toBe(`${BASE_TIME + 5000}:00001:${first.deviceId}`);
    await db.close();
  });
});
