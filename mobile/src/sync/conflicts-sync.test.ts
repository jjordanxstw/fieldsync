/**
 * Two devices edit the same patient through the in-memory server and must
 * end with the same values and the same open conflicts as the server.
 */
import { listConflicts } from '../data/conflicts';
import type { CreateInput } from '../data/repository';
import { FakeSyncServer } from '../testing/fake-server';
import { BASE_TIME, openTestStore, sequentialIds, type TestStore } from '../testing/store';
import { SyncClient } from './sync-client';

const amara: CreateInput<'patient'> = {
  given_name: 'Amara',
  family_name: 'Okafor',
  sex: 'female',
  allergies: ['penicillin'],
  tags: ['follow-up'],
};

describe('conflicts through sync', () => {
  let server: FakeSyncServer;
  let a: TestStore;
  let b: TestStore;
  let patientId: string;

  const sync = (store: TestStore) =>
    new SyncClient({
      db: store.db,
      clock: store.clock,
      deviceId: store.deviceId,
      transport: server,
    }).sync();

  beforeEach(async () => {
    server = new FakeSyncServer(() => BASE_TIME + 60_000);
    a = await openTestStore({ newId: sequentialIds(1) });
    b = await openTestStore({ newId: sequentialIds(9000) });
    patientId = (await a.repo.create('patient', amara)).id;
    await sync(a);
    await sync(b);
  });

  afterEach(async () => {
    await a.db.close();
    await b.db.close();
  });

  /** Both devices edit allergies and tags without seeing each other. */
  async function concurrentEdits() {
    a.time.now += 1000;
    await a.repo.update('patient', patientId, {
      allergies: ['penicillin', 'latex'],
      tags: ['follow-up', 'home-visit'],
    });
    b.time.now += 2000;
    await b.repo.update('patient', patientId, { allergies: [], tags: [] });
    await sync(a);
    await sync(b);
    await sync(a);
  }

  it('shows the same conflict on both devices and merges the tags', async () => {
    await concurrentEdits();

    const expected = [...server.conflictSnapshot('patient')].map(([id, fields]) => ({
      entity: 'patient',
      entityId: id,
      field: 'allergies',
      candidates: fields.allergies,
    }));
    expect(expected).toHaveLength(1);
    expect(expected[0].candidates.map((c) => c.value)).toEqual([['penicillin', 'latex'], []]);
    for (const device of [a, b]) {
      expect(await listConflicts(device.db)).toEqual(expected);
      // B's edit is newer, so its value is shown meanwhile. A's addition of
      // home-visit survives B's removal of every tag it had seen.
      expect(await device.repo.get('patient', patientId)).toMatchObject({
        allergies: [],
        tags: ['home-visit'],
      });
    }
  });

  it('closes the conflict offline and on the other device after syncing', async () => {
    await concurrentEdits();
    a.time.now += 1000;

    await a.repo.resolveConflict('patient', patientId, 'allergies', ['penicillin', 'latex']);
    expect(await a.repo.conflictCount()).toBe(0);

    await sync(a);
    await sync(b);
    expect(server.conflictSnapshot('patient').size).toBe(0);
    for (const device of [a, b]) {
      expect(await device.repo.conflictCount()).toBe(0);
      expect((await device.repo.get('patient', patientId))?.allergies).toEqual([
        'penicillin',
        'latex',
      ]);
    }
  });

  it('keeps the conflict open when both devices resolve it at the same time', async () => {
    await concurrentEdits();
    a.time.now += 1000;
    b.time.now += 1000;

    await a.repo.resolveConflict('patient', patientId, 'allergies', ['penicillin', 'latex']);
    await b.repo.resolveConflict('patient', patientId, 'allergies', ['penicillin']);
    await sync(a);
    await sync(b);
    await sync(a);

    const [conflict] = await listConflicts(a.db);
    expect(conflict.candidates.map((c) => c.value)).toEqual([
      ['penicillin', 'latex'],
      ['penicillin'],
    ]);
    expect(await listConflicts(b.db)).toEqual(await listConflicts(a.db));
  });
});
