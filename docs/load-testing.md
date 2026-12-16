# Load testing

The load tests use [k6](https://k6.io/). The script,
[`load/sync.js`](../load/sync.js), drives the sync API the way devices do.

## The scenario

Every k6 virtual user (VU) is one device. It enrolls once with
`ENROLLMENT_CODE` and renews its access token when the server answers 401.
Each iteration it:

1. pushes one batch of four mutations: a new patient, and edits of the
   village and allergies of three random "hot" patients;
2. pulls the change log from its own cursor, up to five pages of 500
   changes.

`setup()` creates 20 hot patients that every device edits. Their allergy
edits are concurrent with each other, so they open and grow conflicts, and
every push contends for the change-log lock
([ADR 0006](adr/0006-serialize-pushes-with-an-advisory-lock.md)). A new
device starts from an empty cursor and catches up on the whole log, as a
newly installed app does.

| Profile | Shape | Use |
|---|---|---|
| `smoke` | 2 VUs for 10 seconds | Checks that the stack works; runs in CI |
| `load` | Ramp to 20 VUs over 30 s, to 50 VUs over 1 min, down over 30 s | Measures throughput and latency |

Thresholds fail the run if more than 1% of requests fail, fewer than 99% of
checks pass (status 200, no rejected mutation), or the 95th percentile of
push or pull latency exceeds one second.

Besides the built-in metrics, the script reports
`fieldsync_mutations_pushed`, `fieldsync_changes_pulled` and
`fieldsync_sync_duration` (one push plus its pulls).

## Running it

Start PostgreSQL and the server, for example with Docker:

```bash
docker network create fieldsync-net
docker run -d --name fieldsync-pg --network fieldsync-net \
  -e POSTGRES_USER=fieldsync -e POSTGRES_PASSWORD=fieldsync \
  -e POSTGRES_DB=fieldsync_load postgres:17
docker build -t fieldsync-server:local server/
DB="postgres://fieldsync:fieldsync@fieldsync-pg:5432/fieldsync_load?sslmode=disable"
docker run -d --name fieldsync-server --network fieldsync-net \
  -e FIELDSYNC_DATABASE_URL="$DB" -e FIELDSYNC_TOKEN_KEY="$(openssl rand -base64 32)" \
  fieldsync-server:local
```

Every virtual user enrolls as a device, so create a clinic and an
enrollment code with enough uses (one per VU, plus one for `setup()`):

```bash
admin() { docker run --rm --network fieldsync-net -e FIELDSYNC_DATABASE_URL="$DB" fieldsync-server:local "$@"; }
CLINIC=$(admin clinic create --name "Load test")
CODE=$(admin enrollment create --clinic "$CLINIC" --uses 100)
```

Then run k6 from its Docker image on the same network:

```bash
docker run --rm --network fieldsync-net -v "$PWD/load:/load:ro" \
  -e BASE_URL=http://fieldsync-server:8080 -e PROFILE=load -e ENROLLMENT_CODE="$CODE" \
  grafana/k6:2.4.0 run /load/sync.js
```

With k6 installed locally, `k6 run -e BASE_URL=http://localhost:8080
load/sync.js` does the same. Start from an empty database for comparable
results: the pull cost grows with the size of the change log.

CI runs the `smoke` profile against a server binary and a PostgreSQL
service on every server change (the `Load smoke test` job in
`.github/workflows/server.yml`).

## Example results

Run on 2026-12-05 with the `load` profile against an empty database,
before device authentication was added (checking a token is an HMAC with
no database query, so it should not change the picture much).

**Machine:** laptop with a 12th Gen Intel Core i5-12500H (12 cores, 16
threads) and 16 GB RAM, Windows 11. Server, PostgreSQL 17 and k6 all ran
in Docker Desktop 29.9 on the same machine, in a Linux VM limited to 4 CPUs
and 5.8 GB, so k6 competed with the server for CPU. Treat the numbers as a
baseline for comparing changes, not as capacity figures for real hardware.

| Metric | Result |
|---|---|
| Iterations (sync cycles) | 23,350 (190 per second) |
| Mutations pushed | 93,420 (761 per second) |
| Changes pulled | 3.69 million (30,094 per second) |
| HTTP requests | 49,424, 0% failed |
| Push latency | median 59 ms, p95 147 ms, max 878 ms |
| Pull latency | median 50 ms, p95 127 ms, max 851 ms |
| Sync cycle (push and pulls) | median 107 ms, p95 290 ms |
| Checks | 72,775, 100% passed |

At the end the database held 23,370 patients, 93,214 changes and 20 open
conflicts, one per hot patient, as expected.

What the numbers say:

- The advisory lock serializes pushes, yet 50 devices pushing back to back
  stay well under the thresholds; push latency grows with contention
  rather than failing.
- Most bytes are pulls: devices that start from an empty cursor download
  the whole log. A snapshot for new devices would cut this, and is future
  work.

## Slow networks

[`load/first-sync.js`](../load/first-sync.js) measures what a health worker
waits for on a slow link. `setup()` fills a clinic's change log with
`SEED_PATIENTS` patients, talking to the server directly (`SEED_URL`); then
each iteration is a new device that talks to `BASE_URL`, usually a proxy
that adds latency and limits bandwidth. It enrolls and pulls the whole log
(*first sync*, as a newly installed app does), then runs `CYCLES` sync
cycles of one new patient and three edits (*sync cycle*, as the app does
every minute). Requests ask for gzip, as the app's HTTP client does.

The links are emulated with [toxiproxy](https://github.com/Shopify/toxiproxy),
with the same latency added in each direction and a bandwidth limit per
direction:

```bash
docker run -d --name toxiproxy --network fieldsync-net -p 127.0.0.1:8474:8474 ghcr.io/shopify/toxiproxy:2.12.0
curl -X POST localhost:8474/proxies -d '{"name":"fs","listen":"0.0.0.0:8666","upstream":"fieldsync-server:8080"}'
curl -X POST localhost:8474/proxies/fs/toxics -d '{"type":"latency","stream":"downstream","attributes":{"latency":300}}'
curl -X POST localhost:8474/proxies/fs/toxics -d '{"type":"latency","stream":"upstream","attributes":{"latency":300}}'
curl -X POST localhost:8474/proxies/fs/toxics -d '{"type":"bandwidth","stream":"downstream","attributes":{"rate":30}}'
curl -X POST localhost:8474/proxies/fs/toxics -d '{"type":"bandwidth","stream":"upstream","attributes":{"rate":15}}'
docker run --rm --network fieldsync-net -v "$PWD/load:/load:ro"   -e BASE_URL=http://toxiproxy:8666 -e SEED_URL=http://fieldsync-server:8080   -e ENROLLMENT_CODE="$CODE" -e SEED_PATIENTS=2000 grafana/k6:2.4.0 run /load/first-sync.js
```

For the compressed runs, toxiproxy's upstream is a Caddy container with
`encode zstd gzip` in front of the server, as in the TLS deployment
([ADR 0016](adr/0016-compress-responses-at-the-proxy.md)).

### Results

Run on 2026-12-08 on the laptop above, everything in Docker, with 2,000
patients in the clinic (2,006 changes, 716 KB of JSON for a first sync), 3
devices and 5 cycles each. Medians:

| Link | Round trip | Down / up | First sync | First sync, gzip | Sync cycle |
|---|---:|---:|---:|---:|---:|
| Direct (no proxy) | - | - | 0.02 s | - | 0.005 s |
| 3G | 300 ms | 1.6 / 0.77 Mbit/s | 5.4 s | 2.4 s | 0.64 s |
| 2G (EDGE) | 600 ms | 240 / 120 kbit/s | 28.8 s | 7.5 s | 1.4 s |

- **First syncs are limited by bandwidth, so compression matters most.** The
  change log's JSON compresses about six times; on 2G the first sync becomes
  almost four times as fast.
- **Sync cycles are limited by round trips.** A cycle is a push and a pull,
  about two round trips, and compression does not change it.
- **The change log scales.** With 100,000 patients in one clinic (110,552
  changes in the table), a sync cycle still took 5 ms directly, as with
  2,000: pulls read the `(clinic_id, seq)` index from the device's cursor. A
  new device's first sync was 35.7 MB of JSON and took 0.85 s directly.
  At the measured rates that is about 22 minutes on the 2G link, or about 5
  minutes compressed; 200 pages of 500 changes also add 2 minutes of round
  trips. A snapshot for new devices, and larger pages on slow links, are the
  next steps if clinics grow that large.

