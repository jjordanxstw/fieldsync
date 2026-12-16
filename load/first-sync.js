// k6 test of syncing over a slow network (docs/load-testing.md#slow-networks).
//
// setup() fills the change log of a clinic with SEED_PATIENTS patients,
// talking to the server directly (SEED_URL). Then each iteration is a new
// device that talks to BASE_URL, usually a proxy that adds latency and
// limits bandwidth:
//
//   1. "first sync": it enrolls and pulls the whole change log from an
//      empty cursor, as a newly installed app does;
//   2. "sync cycle": it pushes one new patient and edits of three others,
//      then pulls what is new, as the app does every minute.
//
// Requests ask for gzip, as the app's HTTP client does. Whether the answer
// is compressed depends on what serves BASE_URL (the Caddy proxy of the TLS
// deployment compresses; the server alone does not).
//
//   k6 run -e BASE_URL=http://slow-proxy:8666 -e SEED_URL=http://fieldsync-server:8080 \
//     -e ENROLLMENT_CODE=... -e SEED_PATIENTS=2000 load/first-sync.js
import { check, group } from 'k6';
import http from 'k6/http';
import { Counter, Trend } from 'k6/metrics';

const BASE_URL = (__ENV.BASE_URL || 'http://localhost:8080').replace(/\/+$/, '');
const SEED_URL = (__ENV.SEED_URL || BASE_URL).replace(/\/+$/, '');
const ENROLLMENT_CODE = __ENV.ENROLLMENT_CODE || '';
const SEED_PATIENTS = Number(__ENV.SEED_PATIENTS || 2000);
const DEVICES = Number(__ENV.DEVICES || 3);
const CYCLES = Number(__ENV.CYCLES || 5);
const PAGE = 500;
const SEED_BATCH = 100;

if (ENROLLMENT_CODE === '') {
  throw new Error(
    'set ENROLLMENT_CODE to an enrollment code with enough uses (see docs/load-testing.md)',
  );
}

export const options = {
  scenarios: {
    devices: { executor: 'per-vu-iterations', vus: 1, iterations: DEVICES, maxDuration: '2h' },
  },
  setupTimeout: '30m',
  thresholds: {
    http_req_failed: ['rate<0.01'],
    checks: ['rate>0.99'],
    // Listed so that the summary shows them; the test has no time limit.
    fieldsync_first_sync_duration: ['max>=0'],
    fieldsync_first_sync_body_bytes: ['max>=0'],
    fieldsync_cycle_duration: ['max>=0'],
    'data_received{group:::first sync}': ['count>=0'],
    'data_received{group:::sync cycle}': ['count>=0'],
  },
  summaryTrendStats: ['min', 'med', 'max', 'p(95)'],
};

const firstSyncDuration = new Trend('fieldsync_first_sync_duration', true);
const firstSyncBodyBytes = new Trend('fieldsync_first_sync_body_bytes');
const firstSyncChanges = new Counter('fieldsync_first_sync_changes');
const cycleDuration = new Trend('fieldsync_cycle_duration', true);

const hex = (n) =>
  Array.from({ length: n }, () => Math.floor(Math.random() * 16).toString(16)).join('');

/** A random UUID (version 4) in lower-case canonical form. */
function uuid() {
  const variant = '89ab'[Math.floor(Math.random() * 4)];
  return `${hex(8)}-${hex(4)}-4${hex(3)}-${variant}${hex(3)}-${hex(12)}`;
}

/** A hybrid logical clock for one simulated device. */
function newClock(node) {
  let wall = 0;
  let counter = 0;
  return () => {
    const now = Date.now();
    if (now > wall) {
      wall = now;
      counter = 0;
    } else {
      counter += 1;
    }
    return `${String(wall).padStart(13, '0')}:${String(counter).padStart(5, '0')}:${node}`;
  };
}

const headers = (token) => ({
  'Content-Type': 'application/json',
  'Accept-Encoding': 'gzip',
  ...(token ? { Authorization: `Bearer ${token}` } : {}),
});

function enroll(baseUrl) {
  const id = uuid();
  const res = http.post(
    `${baseUrl}/v2/devices/register`,
    JSON.stringify({ device_id: id, enrollment_code: ENROLLMENT_CODE }),
    { headers: headers(), tags: { endpoint: 'register' } },
  );
  if (!check(res, { 'device registered': (r) => r.status === 201 })) {
    throw new Error(`could not register a device: ${res.status} ${res.body}`);
  }
  return { id, token: res.json('access_token'), clock: newClock(id), cursor: '' };
}

function push(baseUrl, dev, mutations) {
  const res = http.post(
    `${baseUrl}/v2/sync/push`,
    JSON.stringify({ device_id: dev.id, mutations }),
    { headers: headers(dev.token), tags: { endpoint: 'push' }, timeout: '5m' },
  );
  return check(res, {
    'push answered 200': (r) => r.status === 200,
    'no mutation rejected': (r) =>
      r.status === 200 && r.json('results').every((x) => x.status !== 'rejected'),
  });
}

/** Pulls until the log is drained; returns the changes and body bytes read. */
function pullAll(dev) {
  let changes = 0;
  let bytes = 0;
  for (;;) {
    const res = http.get(
      `${BASE_URL}/v2/sync/pull?cursor=${encodeURIComponent(dev.cursor)}&limit=${PAGE}`,
      { headers: headers(dev.token), tags: { endpoint: 'pull' }, timeout: '10m' },
    );
    if (!check(res, { 'pull answered 200': (r) => r.status === 200 })) {
      throw new Error(`pull failed: ${res.status} ${res.body}`);
    }
    const body = res.json();
    changes += body.changes.length;
    bytes += res.body.length;
    dev.cursor = body.next_cursor;
    if (!body.has_more) {
      return { changes, bytes };
    }
  }
}

function patient(dev, givenName) {
  return {
    id: uuid(),
    entity: 'patient',
    entity_id: uuid(),
    op: 'create',
    hlc: dev.clock(),
    fields: {
      given_name: givenName,
      family_name: 'Field',
      sex: 'unknown',
      village: 'Riverside',
      allergies: ['penicillin'],
      tags: { add: ['follow-up'] },
    },
  };
}

/** Fills the clinic's change log through the direct URL. */
export function setup() {
  const seeder = enroll(SEED_URL);
  const ids = [];
  for (let done = 0; done < SEED_PATIENTS; done += SEED_BATCH) {
    const count = Math.min(SEED_BATCH, SEED_PATIENTS - done);
    const batch = Array.from({ length: count }, (_, i) => patient(seeder, `Seed ${done + i}`));
    if (!push(SEED_URL, seeder, batch)) {
      throw new Error(`could not seed patients at ${SEED_URL}`);
    }
    ids.push(...batch.map((m) => m.entity_id));
  }
  return { ids };
}

export default function (data) {
  let dev = null;
  group('first sync', () => {
    const started = Date.now();
    dev = enroll(BASE_URL);
    const pulled = pullAll(dev);
    firstSyncDuration.add(Date.now() - started);
    firstSyncBodyBytes.add(pulled.bytes);
    firstSyncChanges.add(pulled.changes);
  });
  const pick = () => data.ids[Math.floor(Math.random() * data.ids.length)];
  for (let cycle = 0; cycle < CYCLES; cycle++) {
    group('sync cycle', () => {
      const started = Date.now();
      const mutations = [patient(dev, `New ${__ITER}-${cycle}`)];
      for (let i = 0; i < 3; i++) {
        mutations.push({
          id: uuid(),
          entity: 'patient',
          entity_id: pick(),
          op: 'update',
          hlc: dev.clock(),
          fields: { village: 'Hilltop' },
        });
      }
      push(BASE_URL, dev, mutations);
      pullAll(dev);
      cycleDuration.add(Date.now() - started);
    });
  }
}
