# fieldsync

[![Server](https://github.com/jjordanxstw/fieldsync/actions/workflows/server.yml/badge.svg)](https://github.com/jjordanxstw/fieldsync/actions/workflows/server.yml)
[![Mobile](https://github.com/jjordanxstw/fieldsync/actions/workflows/mobile.yml/badge.svg)](https://github.com/jjordanxstw/fieldsync/actions/workflows/mobile.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Offline-first data collection for mobile health clinics. A React Native app
that keeps working with no signal, and a Go sync server that merges everyone's
changes when devices reconnect.

> **Status:** all five roadmap phases are done. The app stores and edits
> patients offline, encrypted, and syncs them through the Go server.
> Concurrent allergy edits become conflicts that a health worker resolves on
> a review screen, and patient tags merge from every device. Seeded
> simulations and load tests back that up, and devices enroll per clinic
> with short-lived tokens. It is still a portfolio project: see
> [docs/deployment.md](docs/deployment.md) before any real use.

![Three screens of the app: registering a patient, the patient list with an allergy conflict flagged, and the review screen with both values](docs/images/app.png)

Registering a patient offline; the list after another tablet changed the
same patient's allergies; and the review screen, where a health worker keeps
one value or every item. Taken on an Android emulator syncing with the
[Docker Compose stack](docs/deployment.md); all data is synthetic.

## Why

Mobile health units visit villages where the network is slow or missing.
Health workers still need to register patients, record vitals and write visit
notes, and several workers may edit the same patient record while offline.
When they reconnect, every device has to end up with the same data, without
silently losing a clinical edit.

fieldsync is designed around that problem:

- **Offline by default.** The app reads and writes a local SQLite database.
  The network is only used to sync.
- **Sync that converges.** After syncing, every device holds the same data,
  whatever order the changes arrived in.
- **Conflicts handled per field.** Most fields merge automatically.
  Clinically sensitive fields (allergies, medications) are flagged for a
  health worker to review instead of being overwritten.

> All data in this project is synthetic. It is a portfolio and learning
> project, not a certified medical records system.

## Architecture

```text
+----------------- Device -----------------+          +----------- Server -----------+
| React Native app (Expo)                  |   push   | Go sync API                  |
|  - UI reads only from local SQLite       | -------> |  - applies mutations         |
|  - every write also appends a mutation   |          |    (idempotent, per-field    |
|    to the outbox (one transaction)       |   pull   |     conflict policies)       |
|  - sync worker pushes, then pulls        | <------- |  - append-only change log    |
+------------------------------------------+          | PostgreSQL                   |
                                                      +------------------------------+
```

Read [docs/architecture.md](docs/architecture.md) for the full design and
[docs/adr/](docs/adr/) for the decisions behind it.

## Roadmap

- [x] **Phase 0 - Foundations:** Go server and Expo app skeletons, CI, docs
- [x] **Phase 1 - Local-first data layer:** [sync protocol
      spec](docs/sync-protocol.md) with shared test vectors, hybrid logical
      clocks (moved here from Phase 3), domain model (patients, visits,
      vitals, notes), SQLite schema and migrations on the device, mutation
      outbox, patient list and registration screen
- [x] **Phase 2 - Sync protocol v1:** push and pull endpoints, idempotent
      mutations, field-level last-writer-wins, server change log with
      cursors, PostgreSQL storage, sync client in the app
- [x] **Phase 3 - Conflict resolution:** per-field policies beyond
      last-writer-wins (review required, add-wins sets) in [protocol
      v2](docs/sync-protocol.md), patient editing, conflict review screen and
      a review screen for rejected changes
- [x] **Phase 4 - Proving it works:** deterministic [simulation
      tests](docs/simulation.md) (many devices, random offline edits,
      dropped and duplicated messages, clock skew) against the real server
      and PostgreSQL that check every replica converges and every conflict
      policy holds; [k6 load tests](docs/load-testing.md)
- [x] **Phase 5 - Production concerns:** device authentication with
      enrollment codes and short-lived tokens, multi-clinic tenancy,
      SQLCipher encryption on the device, OpenTelemetry tracing, and a
      [Docker Compose deployment](docs/deployment.md) tested in CI (ADRs
      0010 to 0014)

## How well it works

- **Every replica converges, under bad networks.** Seeded
  [simulation tests](docs/simulation.md) run two clinics with three
  devices each against the real server and PostgreSQL, with clocks up to
  four minutes apart, 15% of requests and 15% of responses lost and 10% of
  pushes delivered twice. After every run, each device, a fresh observer
  and the database hold the same data, every last-writer-wins field holds
  the newest accepted write, and no allergy edit is lost without review.
  CI runs 20 seeds on every change.
- **Throughput.** On a laptop, with everything in Docker on 4 CPUs, the
  server handled 190 sync cycles and 761 mutations a second for 50
  simultaneous devices, with a median cycle of 107 ms and no failed
  requests ([load tests](docs/load-testing.md)).
- **Slow links.** A first sync of a 2,000-patient clinic takes 7.5 s over
  2G (EDGE) with compressed responses, instead of 28.8 s, and a routine
  sync cycle 1.4 s ([slow networks](docs/load-testing.md#slow-networks)).

## Repository layout

```text
server/   Go sync server (module github.com/jjordanxstw/fieldsync/server)
mobile/   React Native app (Expo, TypeScript)
docs/     Architecture overview, sync protocol spec and decision records
testdata/ Test vectors shared by the Go and TypeScript test suites
load/     k6 load test scripts
deploy/   Docker Compose stack: server, PostgreSQL and Jaeger
```

## Getting started

### Prerequisites

- Go 1.27 or newer
- Node.js 24 (see `mobile/.nvmrc`) and npm
- [golangci-lint](https://golangci-lint.run/) v2, to lint the server
- Docker (optional), to build the server image and run PostgreSQL for the
  integration tests

### Server

```bash
cd server
make test   # go test -race ./...
make lint   # golangci-lint run ./...
export FIELDSYNC_DATABASE_URL="postgres://..."
export FIELDSYNC_TOKEN_KEY="$(openssl rand -base64 32)"   # signs access tokens; never commit it
make run   # listens on :8080

curl http://localhost:8080/healthz   # the process is up
curl http://localhost:8080/readyz    # the database is reachable (503 if not)
```

Devices must enroll before they sync. Create a clinic and an enrollment
code with the admin commands of the same binary, and type the code into the
app ([ADR 0010](docs/adr/0010-device-authentication-with-enrollment-codes.md)):

```bash
go run ./cmd/fieldsync-server clinic create --name "Riverside mobile unit"   # prints the clinic ID
go run ./cmd/fieldsync-server enrollment create --clinic <clinic-id> --uses 5 --ttl 24h   # prints a code such as 7KQF-9M2X-T4BD
go run ./cmd/fieldsync-server device revoke <device-id>   # a lost tablet gets no new tokens
```

To run the server with PostgreSQL and Jaeger in containers instead, and
behind HTTPS on a host with a domain, see
[docs/deployment.md](docs/deployment.md).

Integration tests run against a real PostgreSQL and are skipped unless
`FIELDSYNC_TEST_DATABASE_URL` is set. Each test creates and drops its own
schema:

```bash
docker run -d --name fieldsync-pg -p 5432:5432 \
  -e POSTGRES_USER=fieldsync -e POSTGRES_PASSWORD=fieldsync \
  -e POSTGRES_DB=fieldsync_test postgres:17
export FIELDSYNC_TEST_DATABASE_URL="postgres://fieldsync:fieldsync@localhost:5432/fieldsync_test?sslmode=disable"
make test
```

Configuration comes from environment variables:

| Variable | Default | Description |
|---|---|---|
| `FIELDSYNC_ADDR` | `:8080` | Address the HTTP server listens on |
| `FIELDSYNC_SHUTDOWN_TIMEOUT` | `10s` | Maximum time allowed for graceful shutdown |
| `FIELDSYNC_DATABASE_URL` | *(required)* | PostgreSQL connection string; migrations run at startup |
| `FIELDSYNC_MAX_CLOCK_DRIFT` | `5m` | How far ahead of the server's clock a pushed HLC may be |
| `FIELDSYNC_TOKEN_KEY` | *(required to serve)* | Base64 key of at least 32 bytes that signs device access tokens |
| `FIELDSYNC_TOKEN_TTL` | `15m` | How long an access token is valid |
| `FIELDSYNC_OTEL_ENABLED` | `false` | Export OpenTelemetry traces over OTLP/HTTP ([ADR 0013](docs/adr/0013-opentelemetry-tracing-off-by-default.md)) |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `http://localhost:4318` | Where traces go, when tracing is on (standard OpenTelemetry variable) |
| `FIELDSYNC_AUTH_RATE` | `60` | Enrollment and token requests allowed per client address and minute; `0` turns the limit off ([ADR 0015](docs/adr/0015-https-proxy-and-rate-limits.md)) |
| `FIELDSYNC_TRUSTED_PROXIES` | *(none)* | Comma-separated addresses or CIDR prefixes of reverse proxies whose `X-Forwarded-For` header gives the client address |

### Mobile

```bash
cd mobile
npm install
npm start           # Expo dev server; open in Expo Go or a simulator
npx expo run:android   # a development build with SQLCipher, which encrypts the data
npm run lint
npm run typecheck
npm test
```

The app works fully offline. To sync with a server, set its URL when you
start Expo (use your computer's LAN address so a phone can reach it):

```bash
EXPO_PUBLIC_SYNC_URL=http://192.168.1.10:8080 npm start
```

On Windows, `npx expo run:android` can stop with `ninja: error: mkdir(...)`:
React Native's native build creates paths longer than Windows' 260
characters. Build the app on Linux or in WSL instead, for example in the
`reactnativecommunity/react-native-android` container, and install the APK
with `adb install`.

The database on the device is encrypted with SQLCipher and a key kept in
the platform keystore. Expo Go cannot load SQLCipher, so in Expo Go the app
runs unencrypted and shows a warning; release builds refuse to run without
encryption ([ADR 0012](docs/adr/0012-encrypt-the-device-database-with-sqlcipher.md)).

With a server configured, the app first asks for an enrollment code from
the clinic's coordinator, keeps the device secret in the platform keystore
(expo-secure-store), and then syncs every minute while it is open and
whenever it returns to the foreground; "Sync now" syncs at once.

## Contributing

The development workflow, branch naming and commit conventions are described
in [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[MIT](LICENSE)
