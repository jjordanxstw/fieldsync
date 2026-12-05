// k6 load test for the fieldsync sync API (docs/load-testing.md).
//
// Every virtual user acts as one device: each iteration it registers a
// patient, edits a few shared "hot" patients that every device edits (so
// pushes contend for the change-log lock and allergy edits open conflicts),
// pushes those mutations in one batch, and pulls the change log from its
// cursor, as the app does.
//
//   k6 run -e BASE_URL=http://localhost:8080 -e PROFILE=smoke load/sync.js
import { check } from 'k6';
import http from 'k6/http';
import { Counter, Trend } from 'k6/metrics';

const BASE_URL = (__ENV.BASE_URL || 'http://localhost:8080').replace(/\/+$/, '');
const PROFILE = __ENV.PROFILE || 'load';
const HOT_PATIENTS = 20;

const profiles = {
  // A few seconds of traffic, to check that the stack works (CI).
  smoke: { vus: 2, duration: '10s' },
  // A ramp to 50 devices syncing back to back.
  load: {
    stages: [
      { duration: '30s', target: 20 },
      { duration: '1m', target: 50 },
      { duration: '30s', target: 0 },
    ],
  },
};
if (!(PROFILE in profiles)) {
  throw new Error(`unknown PROFILE ${PROFILE}; use one of ${Object.keys(profiles).join(', ')}`);
}

export const options = {
  ...profiles[PROFILE],
  thresholds: {
    http_req_failed: ['rate<0.01'],
    checks: ['rate>0.99'],
    'http_req_duration{endpoint:push}': ['p(95)<1000'],
    'http_req_duration{endpoint:pull}': ['p(95)<1000'],
  },
};

const mutationsPushed = new Counter('fieldsync_mutations_pushed');
const changesPulled = new Counter('fieldsync_changes_pulled');
const syncDuration = new Trend('fieldsync_sync_duration', true);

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

const jsonHeaders = { headers: { 'Content-Type': 'application/json' } };

function push(deviceId, mutations) {
  const res = http.post(
    `${BASE_URL}/v2/sync/push`,
    JSON.stringify({ device_id: deviceId, mutations }),
    { ...jsonHeaders, tags: { endpoint: 'push' } },
  );
  const ok = check(res, {
    'push answered 200': (r) => r.status === 200,
    'no mutation rejected': (r) =>
      r.status === 200 && r.json('results').every((x) => x.status !== 'rejected'),
  });
  if (ok) {
    mutationsPushed.add(mutations.length);
  }
  return ok;
}

function patient(id, hlc, givenName) {
  return {
    id: uuid(),
    entity: 'patient',
    entity_id: id,
    op: 'create',
    hlc,
    fields: {
      given_name: givenName,
      family_name: 'Load',
      sex: 'unknown',
      allergies: ['penicillin'],
      tags: { add: ['follow-up'] },
    },
  };
}

/** Creates the shared hot patients once, before the test starts. */
export function setup() {
  const deviceId = uuid();
  const clock = newClock(deviceId);
  const ids = Array.from({ length: HOT_PATIENTS }, () => uuid());
  if (!push(deviceId, ids.map((id, i) => patient(id, clock(), `Hot ${i}`)))) {
    throw new Error(`could not create the hot patients at ${BASE_URL}`);
  }
  return { hot: ids };
}

// Per-VU state: every VU runs in its own JavaScript runtime.
let device = null;

const villages = ['Riverside', 'Hilltop', 'Lakeside', null];
const allergyOptions = [[], ['penicillin'], ['latex'], ['penicillin', 'latex']];

export default function (data) {
  if (device === null) {
    const id = uuid();
    device = { id, clock: newClock(id), cursor: '' };
  }
  const started = Date.now();
  const pick = (items) => items[Math.floor(Math.random() * items.length)];

  const mutations = [patient(uuid(), device.clock(), `Patient ${__VU}-${__ITER}`)];
  for (let i = 0; i < 3; i++) {
    const target = pick(data.hot);
    mutations.push({
      id: uuid(),
      entity: 'patient',
      entity_id: target,
      op: 'update',
      hlc: device.clock(),
      fields: { village: pick(villages), allergies: pick(allergyOptions) },
      // This device has not pulled the hot patients, so its edit is
      // concurrent with the stored value and opens or joins a conflict.
      base: { allergies: [] },
    });
  }
  push(device.id, mutations);

  for (let page = 0; page < 5; page++) {
    const res = http.get(
      `${BASE_URL}/v2/sync/pull?cursor=${encodeURIComponent(device.cursor)}&limit=500`,
      { tags: { endpoint: 'pull' } },
    );
    if (!check(res, { 'pull answered 200': (r) => r.status === 200 })) {
      break;
    }
    const body = res.json();
    changesPulled.add(body.changes.length);
    device.cursor = body.next_cursor;
    if (!body.has_more) {
      break;
    }
  }
  syncDuration.add(Date.now() - started);
}
