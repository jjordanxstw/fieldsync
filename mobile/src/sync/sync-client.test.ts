import { listRejected, peekOutbox } from '../data/outbox';
import { readRecord } from '../data/records';
import type { CreateInput } from '../data/repository';
import { getSyncState } from '../data/sync-state';
import { FakeSyncServer } from '../testing/fake-server';
import { BASE_TIME, openTestStore, sequentialIds, type TestStore } from '../testing/store';
import { SyncClient, type SyncClientOptions, SyncProtocolError } from './sync-client';
import type { PullResponse, PushResponse, SyncTransport } from './transport';

const amara: CreateInput<'patient'> = { given_name: 'Amara', family_name: 'Okafor', sex: 'female' };
const patientId = '01a23e22-d580-7000-8000-000000000001';

function clientFor(
  store: TestStore,
  transport: SyncTransport,
  options: Partial<SyncClientOptions> = {},
): SyncClient {
  return new SyncClient({
    db: store.db,
    clock: store.clock,
    deviceId: store.deviceId,
    transport,
    now: () => new Date(store.time.now),
    ...options,
  });
}

/** A transport with scripted replies. */
function scripted(
  push: (req: Parameters<SyncTransport['push']>[0]) => Promise<PushResponse>,
  pull: (cursor: string, limit: number) => Promise<PullResponse> = async (cursor) => ({
    changes: [],
    next_cursor: cursor,
    has_more: false,
    server_hlc: `${BASE_TIME}:00000:server`,
  }),
): SyncTransport & { push: jest.Mock; pull: jest.Mock } {
  return { push: jest.fn(push), pull: jest.fn(pull) };
}

describe('SyncClient.push', () => {
  let store: TestStore;

  beforeEach(async () => {
    store = await openTestStore();
  });

  afterEach(async () => {
    await store.db.close();
  });

  it('clears acknowledged mutations and keeps rejected ones for review', async () => {
    await store.repo.create('patient', amara);
    await store.repo.create('patient', { ...amara, given_name: 'Somchai' });
    await store.repo.create('patient', { ...amara, given_name: 'Lee' });
    const ids = (await peekOutbox(store.db, 10)).map((e) => e.mutation.id);
    const serverHlc = `${BASE_TIME + 60_000}:00007:server`;
    const transport = scripted(async () => ({
      results: [
        { mutation_id: ids[0], status: 'applied' },
        { mutation_id: ids[1], status: 'duplicate' },
        {
          mutation_id: ids[2],
          status: 'rejected',
          error: { code: 'invalid_field', field: 'sex', message: 'nope' },
        },
      ],
      server_hlc: serverHlc,
    }));

    expect(await clientFor(store, transport).push()).toEqual({ pushed: 2, rejected: 1 });

    expect(transport.push).toHaveBeenCalledWith({
      device_id: store.deviceId,
      mutations: expect.arrayContaining([expect.objectContaining({ id: ids[0] })]),
    });
    expect(await peekOutbox(store.db, 10)).toEqual([]);
    const rejected = await listRejected(store.db);
    expect(rejected).toEqual([
      {
        mutation: expect.objectContaining({ id: ids[2] }),
        error: { code: 'invalid_field', field: 'sex', message: 'nope' },
        rejectedAt: '2026-12-04T00:00:00.000Z',
      },
    ]);
    // The clock caught up with the server and was saved.
    const last = await getSyncState(store.db, 'hlc_last');
    expect(last! > serverHlc).toBe(true);
    expect(store.clock.now() > serverHlc).toBe(true);
  });

  it('pushes in batches until the outbox is empty', async () => {
    for (let i = 0; i < 5; i++) {
      await store.repo.create('patient', { ...amara, given_name: `P${i}` });
    }
    const server = new FakeSyncServer(() => BASE_TIME);
    const push = jest.spyOn(server, 'push');

    expect(await clientFor(store, server, { pushBatchSize: 2 }).push()).toEqual({
      pushed: 5,
      rejected: 0,
    });
    expect(push.mock.calls.map(([req]) => req.mutations.length)).toEqual([2, 2, 1]);
    expect(await store.repo.pendingCount()).toBe(0);
  });

  it('leaves the outbox untouched when the request fails', async () => {
    await store.repo.create('patient', amara);
    const transport = scripted(async () => {
      throw new TypeError('Network request failed');
    });
    await expect(clientFor(store, transport).push()).rejects.toThrow('Network request failed');
    expect(await store.repo.pendingCount()).toBe(1);
  });

  it('refuses replies that do not match the request', async () => {
    await store.repo.create('patient', amara);
    const [entry] = await peekOutbox(store.db, 1);
    const replies: PushResponse[] = [
      { results: [], server_hlc: `${BASE_TIME}:00000:server` },
      {
        results: [{ mutation_id: patientId, status: 'applied' }],
        server_hlc: `${BASE_TIME}:00000:server`,
      },
      {
        results: [{ mutation_id: entry.mutation.id, status: 'maybe' as never }],
        server_hlc: `${BASE_TIME}:00000:server`,
      },
    ];
    for (const reply of replies) {
      await expect(
        clientFor(
          store,
          scripted(async () => reply),
        ).push(),
      ).rejects.toThrow(SyncProtocolError);
    }
    expect(await store.repo.pendingCount()).toBe(1);
  });
});

describe('SyncClient.pull', () => {
  let store: TestStore;
  let server: FakeSyncServer;

  beforeEach(async () => {
    store = await openTestStore();
    server = new FakeSyncServer(() => BASE_TIME);
  });

  afterEach(async () => {
    await store.db.close();
  });

  /** Lets another device create patients on the server. */
  async function seedFromOtherDevice(count: number): Promise<string[]> {
    const other = await openTestStore({ newId: sequentialIds(5000) });
    const ids: string[] = [];
    for (let i = 0; i < count; i++) {
      ids.push((await other.repo.create('patient', { ...amara, given_name: `P${i}` })).id);
    }
    await clientFor(other, server).push();
    await other.db.close();
    return ids;
  }

  it('applies every page and saves the cursor', async () => {
    const ids = await seedFromOtherDevice(5);
    expect(await clientFor(store, server, { pullPageSize: 2 }).pull()).toBe(5);
    expect(server.pullCount).toBe(3);
    expect((await store.repo.list('patient')).map((p) => p.id).sort()).toEqual([...ids].sort());
    expect(await getSyncState(store.db, 'pull_cursor')).toBe('5');
    // Nothing new: one request, same cursor.
    expect(await clientFor(store, server).pull()).toBe(0);
    expect(await getSyncState(store.db, 'pull_cursor')).toBe('5');
  });

  it('resumes after the last fully applied page when a pull is interrupted', async () => {
    await seedFromOtherDevice(4);
    let calls = 0;
    const flaky: SyncTransport = {
      push: (req) => server.push(req),
      pull: async (cursor, limit) => {
        if (++calls === 2) {
          throw new TypeError('Network request failed');
        }
        return server.pull(cursor, limit);
      },
    };
    await expect(clientFor(store, flaky, { pullPageSize: 2 }).pull()).rejects.toThrow();
    expect(await getSyncState(store.db, 'pull_cursor')).toBe('2');
    expect(await store.repo.list('patient')).toHaveLength(2);

    expect(await clientFor(store, flaky, { pullPageSize: 2 }).pull()).toBe(2);
    expect(await store.repo.list('patient')).toHaveLength(4);
  });

  it('does not save the cursor when a page cannot be applied', async () => {
    const page: PullResponse = {
      changes: [
        {
          mutation_id: '01a23e59-c400-7000-8000-000000000101',
          entity: 'patient',
          entity_id: patientId,
          op: 'create',
          hlc: `${BASE_TIME}:00000:device-b`,
          fields: { given_name: 'Amara', family_name: 'Okafor', sex: 'female' },
        },
        {
          mutation_id: '01a23e59-c400-7000-8000-000000000102',
          entity: 'vitals',
          entity_id: patientId,
          op: 'create',
          hlc: `${BASE_TIME}:00001:device-b`,
          // The local STRICT table refuses text in an INTEGER column.
          fields: { pulse_bpm: 'fast' as never },
        },
      ],
      next_cursor: '2',
      has_more: false,
      server_hlc: `${BASE_TIME}:00002:server`,
    };
    const transport = scripted(
      async () => ({ results: [], server_hlc: '' }),
      async () => page,
    );
    await expect(clientFor(store, transport).pull()).rejects.toThrow();
    expect(await getSyncState(store.db, 'pull_cursor')).toBeNull();
    expect(await store.repo.list('patient')).toEqual([]);
  });

  it('skips entity types it does not know but still moves the cursor', async () => {
    const transport = scripted(
      async () => ({ results: [], server_hlc: '' }),
      async () => ({
        changes: [
          {
            mutation_id: '01a23e59-c400-7000-8000-000000000101',
            entity: 'clinic' as never,
            entity_id: patientId,
            op: 'create',
            hlc: `${BASE_TIME}:00000:device-b`,
            fields: { name: 'North' },
          },
        ],
        next_cursor: '1',
        has_more: false,
        server_hlc: `${BASE_TIME}:00001:server`,
      }),
    );
    expect(await clientFor(store, transport).pull()).toBe(1);
    expect(await getSyncState(store.db, 'pull_cursor')).toBe('1');
  });

  it('refuses a malformed page', async () => {
    const transport = scripted(
      async () => ({ results: [], server_hlc: '' }),
      async () => ({ next_cursor: '1' }) as never,
    );
    await expect(clientFor(store, transport).pull()).rejects.toThrow(SyncProtocolError);
  });

  it('keeps a newer local edit and orders later edits after pulled ones', async () => {
    // This device edits offline at a later time than the other device.
    const [id] = await seedFromOtherDevice(1);
    await clientFor(store, server).pull();
    store.time.now = BASE_TIME + 10_000;
    await store.repo.update('patient', id, { village: 'Local' });

    // The other device's older edit arrives afterwards.
    const other = await openTestStore({ newId: sequentialIds(7000) });
    await clientFor(other, server).pull();
    other.time.now = BASE_TIME + 5_000;
    await other.repo.update('patient', id, { village: 'Remote', phone: '+15550100' });
    await clientFor(other, server).push();

    await clientFor(store, server).pull();
    expect(await readRecord(store.db, 'patient', id)).toMatchObject({
      village: 'Local',
      phone: '+15550100',
    });

    // A device with a slow clock still orders its next edit after what it saw,
    // including this device's edit from ten seconds "later".
    await clientFor(store, server).push();
    other.time.now = BASE_TIME;
    await clientFor(other, server).sync();
    await other.repo.update('patient', id, { phone: '+15550199' });
    const [entry] = await peekOutbox(other.db, 1);
    expect(server.log.every((c) => entry.mutation.hlc > c.hlc)).toBe(true);
    await other.db.close();
  });
});

describe('SyncClient.sync', () => {
  it('runs one sync at a time', async () => {
    const store = await openTestStore();
    await store.repo.create('patient', amara);
    const server = new FakeSyncServer(() => BASE_TIME);
    const client = clientFor(store, server);

    const [a, b] = await Promise.all([client.sync(), client.sync()]);
    expect(a).toBe(b);
    expect(a).toEqual({ pushed: 1, rejected: 0, pulled: 1 });
    expect(server.pushCount).toBe(1);
    await store.db.close();
  });

  it('shares records between devices through the server', async () => {
    const server = new FakeSyncServer(() => BASE_TIME);
    const a = await openTestStore({ newId: sequentialIds(1) });
    const b = await openTestStore({ newId: sequentialIds(9000) });

    const patient = await a.repo.create('patient', amara);
    await clientFor(a, server).sync();
    await clientFor(b, server).sync();
    expect(await b.repo.get('patient', patient.id)).toEqual(patient);

    b.time.now += 1000;
    await b.repo.update('patient', patient.id, { allergies: ['latex'] });
    await clientFor(b, server).sync();
    await clientFor(a, server).sync();
    expect((await a.repo.get('patient', patient.id))?.allergies).toEqual(['latex']);

    await a.db.close();
    await b.db.close();
  });
});
