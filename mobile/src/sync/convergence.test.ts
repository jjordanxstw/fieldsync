/**
 * Simulation: several devices edit patients offline with skewed clocks,
 * resolve the conflicts they see, and sync over a network that loses
 * requests and responses. After everyone has synced twice with a working
 * network, every device must hold exactly the server's data and open
 * conflicts. The random seed is fixed, so failures are reproducible.
 */
import { listConflicts } from '../data/conflicts';
import { listRejected } from '../data/outbox';
import { lookupField } from '../domain/schema';
import type { Candidate, FieldValue, Patient, SetOperation } from '../domain/types';
import { FakeSyncServer } from '../testing/fake-server';
import { type Random, seededRandom } from '../testing/random';
import { BASE_TIME, openTestStore, sequentialIds, type TestStore } from '../testing/store';
import { SyncClient } from './sync-client';
import type { SyncTransport } from './transport';

const villages = ['Riverside', 'Hilltop', 'Lakeside', null];
const allergyOptions = [[], ['penicillin'], ['latex', 'peanuts'], null];
const names = ['Amara', 'Somchai', 'Lee', 'Nadia', 'Tomas'];
const tagOptions = [[], ['follow-up'], ['follow-up', 'home-visit'], ['home-visit', 'pregnant']];

/** Loses a request before it reaches the server, or the reply after. */
function lossy(server: FakeSyncServer, random: Random, lossRate: number): SyncTransport {
  const maybeLose = async <T>(call: () => Promise<T>): Promise<T> => {
    if (random.next() < lossRate / 2) {
      throw new TypeError('request lost');
    }
    const result = await call();
    if (random.next() < lossRate / 2) {
      throw new TypeError('reply lost');
    }
    return result;
  };
  return {
    push: (req) => maybeLose(() => server.push(req)),
    pull: (cursor, limit) => maybeLose(() => server.pull(cursor, limit)),
  };
}

interface Device {
  store: TestStore;
  flaky: SyncClient;
  reliable: SyncClient;
}

const stats = { resolutions: 0, openConflicts: 0 };

async function randomEdit(device: Device, random: Random): Promise<void> {
  const known = await device.store.repo.list('patient');
  if (known.length === 0 || random.int(4) === 0) {
    await device.store.repo.create('patient', {
      given_name: random.pick(names),
      family_name: 'Test',
      sex: random.pick(['female', 'male', 'other', 'unknown'] as const),
    });
    return;
  }
  const conflicts = await device.store.repo.conflicts();
  if (conflicts.length > 0 && random.int(2) === 0) {
    // A health worker picks one of the competing values, or merges them.
    const conflict = random.pick(conflicts);
    const values = conflict.candidates.map((c) => c.value);
    const merged = [...new Set(values.flatMap((v) => (Array.isArray(v) ? v : [])))];
    const choice = random.int(4) === 0 ? merged : random.pick(values);
    await device.store.repo.resolveConflict('patient', conflict.entityId, conflict.field, choice);
    stats.resolutions++;
    return;
  }
  const target = random.pick(known);
  const edits: Partial<Patient>[] = [
    { tags: random.pick(tagOptions) },
    { allergies: random.pick(allergyOptions) },
    { given_name: random.pick(names) },
    { village: random.pick(villages) },
    { allergies: random.pick(allergyOptions) },
    { phone: random.int(2) === 0 ? null : `+1555010${random.int(10)}` },
    { date_of_birth: random.pick(['1980-01-31', '1995-07-04', null]) },
  ];
  await device.store.repo.update('patient', target.id, random.pick(edits));
}

/**
 * The state the conflict policies must produce, whatever order the writes
 * arrived in: for every last-writer-wins or review-required field, the value
 * from the applied write with the highest HLC; for every add-wins set, the
 * items with an addition that no removal cancelled.
 */
function expectedState(server: FakeSyncServer): Map<string, Record<string, FieldValue>> {
  const state = new Map<
    string,
    { values: Record<string, FieldValue>; hlcs: Record<string, string> }
  >();
  const additions = new Map<string, Map<string, Set<string>>>();
  for (const m of server.appliedMutations) {
    const record = state.get(m.entity_id) ?? { values: {}, hlcs: {} };
    for (const [name, value] of Object.entries(m.fields)) {
      if (lookupField(m.entity, name)?.policy === 'add_wins') {
        const items = additions.get(m.entity_id) ?? new Map<string, Set<string>>();
        const operation = value as SetOperation;
        for (const item of operation.remove ?? []) {
          for (const tag of m.base?.[name] ?? []) {
            items.get(item)?.delete(tag);
          }
        }
        for (const item of operation.add ?? []) {
          items.set(item, (items.get(item) ?? new Set()).add(m.hlc));
        }
        additions.set(m.entity_id, items);
        continue;
      }
      if (!(name in record.hlcs) || m.hlc > record.hlcs[name]) {
        record.hlcs[name] = m.hlc;
        record.values[name] = value as FieldValue;
      }
    }
    state.set(m.entity_id, record);
  }
  for (const [id, items] of additions) {
    state.get(id)!.values.tags = [...items]
      .filter(([, tags]) => tags.size > 0)
      .map(([item]) => item)
      .sort();
  }
  return new Map([...state].map(([id, r]) => [id, r.values]));
}

async function deviceConflicts(
  store: TestStore,
): Promise<Map<string, Record<string, Candidate[]>>> {
  const out = new Map<string, Record<string, Candidate[]>>();
  for (const c of await listConflicts(store.db)) {
    out.set(c.entityId, { ...out.get(c.entityId), [c.field]: c.candidates });
  }
  return out;
}

function asComparable(patients: Patient[]): Record<string, Patient> {
  return Object.fromEntries(patients.map((p) => [p.id, p]));
}

describe('convergence', () => {
  it.each([1, 2, 3, 4, 5])(
    'devices converge after random offline edits (seed %i)',
    async (seed) => {
      const random = seededRandom(seed);
      let serverTime = BASE_TIME;
      const server = new FakeSyncServer(() => serverTime);

      const devices: Device[] = [];
      for (let i = 0; i < 4; i++) {
        // Device clocks are skewed by up to two minutes either way.
        const store = await openTestStore({
          newId: sequentialIds(1 + i * 100_000),
          time: { now: BASE_TIME + (random.int(240) - 120) * 1000 },
        });
        const options = { db: store.db, clock: store.clock, deviceId: store.deviceId };
        devices.push({
          store,
          flaky: new SyncClient({
            ...options,
            transport: lossy(server, random, 0.3),
            pushBatchSize: 3,
          }),
          reliable: new SyncClient({ ...options, transport: server, pullPageSize: 7 }),
        });
      }

      for (let step = 0; step < 200; step++) {
        const device = random.pick(devices);
        const elapsed = random.int(3000);
        device.store.time.now += elapsed;
        serverTime += elapsed;
        if (random.int(3) === 0) {
          await device.flaky.sync().catch(() => undefined);
        } else {
          await randomEdit(device, random);
        }
      }

      for (let round = 0; round < 2; round++) {
        for (const device of devices) {
          await device.reliable.sync();
        }
      }

      const expected = asComparable(
        [...server.snapshot('patient')].map(
          ([id, values]) =>
            ({
              id,
              given_name: null,
              family_name: null,
              sex: null,
              date_of_birth: null,
              phone: null,
              village: null,
              allergies: null,
              tags: [],
              ...values,
            }) as unknown as Patient,
        ),
      );
      expect(Object.keys(expected).length).toBeGreaterThan(0);
      // Late pushes from devices with skewed clocks must not beat newer
      // writes, and concurrent tag additions must survive removals.
      expect(server.snapshot('patient')).toEqual(expectedState(server));
      const conflicts = server.conflictSnapshot('patient');
      stats.openConflicts += conflicts.size;
      for (const device of devices) {
        expect(await device.store.repo.pendingCount()).toBe(0);
        expect(await listRejected(device.store.db)).toEqual([]);
        expect(asComparable(await device.store.repo.list('patient'))).toEqual(expected);
        expect(await deviceConflicts(device.store)).toEqual(conflicts);
      }
      await Promise.all(devices.map((d) => d.store.db.close()));
    },
  );

  // Guards against a simulation that never reaches the interesting cases.
  it('opened and resolved conflicts along the way', () => {
    expect(stats.resolutions).toBeGreaterThan(10);
    expect(stats.openConflicts).toBeGreaterThan(0);
  });
});
