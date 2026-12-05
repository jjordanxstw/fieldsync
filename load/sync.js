// k6 load test for the fieldsync sync API (docs/load-testing.md).
//
// Every virtual user acts as one device: it enrolls with ENROLLMENT_CODE,
// then each iteration it registers a patient, edits a few shared "hot"
// patients that every device edits (so pushes contend for the change-log
// lock and allergy edits open conflicts), pushes those mutations in one
// batch, and pulls the change log from its cursor, as the app does.
//
// The code must allow one enrollment per virtual user, plus one:
//   fieldsync-server enrollment create --clinic <id> --uses 1000
//   k6 run -e BASE_URL=http://localhost:8080 -e ENROLLMENT_CODE=... -e PROFILE=smoke load/sync.js
import { check } from 'k6';
import http from 'k6/http';
import { Counter, Trend } from 'k6/metrics';

const BASE_URL = (__ENV.BASE_URL || 'http://localhost:8080').replace(/\/+$/, '');
const PROFILE = __ENV.PROFILE || 'load';
const ENROLLMENT_CODE = __ENV.ENROLLMENT_CODE || '';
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
if (ENROLLMENT_CODE === '') {
  throw new Error('set ENROLLMENT_CODE to an enrollment code with enough uses (see docs/load-testing.md)');
}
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

const jsonHeaders = { 'Content-Type': 'application/json' };

/** Enrolls a new device and returns it with its secret and access token. */
function enroll() {
  const id = uuid();
  const res = http.post(
    `${BASE_URL}/v2/devices/register`,
    JSON.stringify({ device_id: id, enrollment_code: ENROLLMENT_CODE }),
    { headers: jsonHeaders, tags: { endpoint: 'register' } },
  );
  if (!check(res, { 'device registered': (r) => r.status === 201 })) {
    throw new Error(`could not register a device: ${res.status} ${res.body}`);
  }
  return { id, secret: res.json('device_secret'), token: res.json('access_token'), clock: newClock(id), cursor: '' };
}

/** Sends a request with the device's token, renewing it once on 401. */
function authorized(dev, send) {
  let res = send({ ...jsonHeaders, Authorization: `Bearer ${dev.token}` });
  if (res.status === 401) {
    const renewed = http.post(
      `${BASE_URL}/v2/devices/token`,
      JSON.stringify({ device_id: dev.id, device_secret: dev.secret }),
      { headers: jsonHeaders, tags: { endpoint: 'token' } },
    );
    if (renewed.status === 200) {
      dev.token = renewed.json('access_token');
      res = send({ ...jsonHeaders, Authorization: `Bearer ${dev.token}` });
    }
  }
  return res;
}

function push(dev, mutations) {
  const res = authorized(dev, (headers) =>
    http.post(`${BASE_URL}/v2/sync/push`, JSON.stringify({ device_id: dev.id, mutations }), {
      headers,
      tags: { endpoint: 'push' },
    }),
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
  const dev = enroll();
  const ids = Array.from({ length: HOT_PATIENTS }, () => uuid());
  if (!push(dev, ids.map((id, i) => patient(id, dev.clock(), `Hot ${i}`)))) {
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
    device = enroll();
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
  push(device, mutations);

  for (let page = 0; page < 5; page++) {
    const res = authorized(device, (headers) =>
      http.get(`${BASE_URL}/v2/sync/pull?cursor=${encodeURIComponent(device.cursor)}&limit=500`, {
        headers,
        tags: { endpoint: 'pull' },
      }),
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
