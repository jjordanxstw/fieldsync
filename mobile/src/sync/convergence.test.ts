/**
 * Simulation: several devices edit patients offline with skewed clocks and
 * sync over a network that loses requests and responses. After everyone has
 * synced twice with a working network, every device must hold exactly the
 * server's data. The random seed is fixed, so failures are reproducible.
 */
import { listRejected } from '../data/outbox';
import type { FieldValue, Patient } from '../domain/types';
import { FakeSyncServer } from '../testing/fake-server';
import { type Random, seededRandom } from '../testing/random';
import { BASE_TIME, openTestStore, sequentialIds, type TestStore } from '../testing/store';
import { SyncClient } from './sync-client';
import type { SyncTransport } from './transport';

const villages = ['Riverside', 'Hilltop', 'Lakeside', null];
const allergyOptions = [[], ['penicillin'], ['latex', 'peanuts'], null];
const names = ['Amara', 'Somchai', 'Lee', 'Nadia', 'Tomas'];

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
  const target = random.pick(known);
  const edits: Partial<Patient>[] = [
    { given_name: random.pick(names) },
    { village: random.pick(villages) },
    { allergies: random.pick(allergyOptions) },
    { phone: random.int(2) === 0 ? null : `+1555010${random.int(10)}` },
    { date_of_birth: random.pick(['1980-01-31', '1995-07-04', null]) },
  ];
  await device.store.repo.update('patient', target.id, random.pick(edits));
}

/**
 * The state that field-level last-writer-wins must produce: for every field,
 * the value from the applied write with the highest HLC, whatever order the
 * writes arrived in.
 */
function highestWriterState(server: FakeSyncServer): Map<string, Record<string, FieldValue>> {
  const state = new Map<
    string,
    { values: Record<string, FieldValue>; hlcs: Record<string, string> }
  >();
  for (const m of server.appliedMutations) {
    const record = state.get(m.entity_id) ?? { values: {}, hlcs: {} };
    for (const [name, value] of Object.entries(m.fields)) {
      if (!(name in record.hlcs) || m.hlc > record.hlcs[name]) {
        record.hlcs[name] = m.hlc;
        record.values[name] = value as FieldValue;
      }
    }
    state.set(m.entity_id, record);
  }
  return new Map([...state].map(([id, r]) => [id, r.values]));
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
      // Late pushes from devices with skewed clocks must not beat newer writes.
      expect(server.snapshot('patient')).toEqual(highestWriterState(server));
      for (const device of devices) {
        expect(await device.store.repo.pendingCount()).toBe(0);
        expect(await listRejected(device.store.db)).toEqual([]);
        expect(asComparable(await device.store.repo.list('patient'))).toEqual(expected);
      }
      await Promise.all(devices.map((d) => d.store.db.close()));
    },
  );
});
