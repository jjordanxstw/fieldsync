# Architecture

This document describes how fieldsync is meant to work. Parts marked
*(planned)* do not exist yet. Open decisions are tracked as proposed ADRs in
[adr/](adr/).

## Goals

1. **Fully usable offline.** Every read and write goes to the local database
   first.
2. **Replicas converge.** Once all devices have synced, they hold identical
   data.
3. **No silent loss of clinical data.** Conflicting edits to sensitive fields
   are surfaced to a person, never overwritten.
4. **Safe to retry.** Any sync request can be sent twice without changing the
   result.

## Non-goals (for now)

- Real-time collaboration (seeing other people's edits as they type)
- Peer-to-peer sync between devices without a server
- Syncing large attachments such as photos

## Components

### Mobile app (`mobile/`)

- **Local database**: SQLite on the device via `expo-sqlite`, encrypted with
  SQLCipher and a random key from the platform keystore
  ([ADR 0012](adr/0012-encrypt-the-device-database-with-sqlcipher.md)), behind a small
  `SqlDatabase` interface so the storage logic is tested against real SQLite
  (`node:sqlite`) in Jest
  ([ADR 0004](adr/0004-sqlite-interface-tested-with-node-sqlite.md)).
  Versioned migrations create one table per entity, the outbox and the sync
  state. The UI only ever reads from here.
- **Repository layer**: each write validates the mutation with the shared
  protocol rules, updates the local tables and appends the mutation to the
  outbox in the same SQLite transaction, so the two can never disagree. Each
  row stores the HLC of the write that set each field (`field_hlcs`) and the
  addition tags of add-wins sets (`item_tags`); open conflicts live in a
  `conflicts` table. Local writes run the same merge function as the server,
  and the repository adds what only the device knows: the base clocks of
  review-required edits and the set operations of tag edits. The device ID
  and the last HLC are saved in `sync_state`, so the clock never repeats a
  timestamp after a restart.
- **Screens**: a patient list, a form that registers and edits patients,
  a conflict review screen and a review screen for rejected changes. They
  read and write only through the repository, so they work the same with or
  without a network. Form input is checked with the same field rules the
  server applies, and an edit only sends the fields whose text changed.
  The conflict screen shows each competing value with the device and time
  it came from; keeping one (or every item of competing sets) writes the
  resolution at once, offline. A small state switch moves between screens
  ([ADR 0009](adr/0009-switch-screens-with-state-until-routes-are-needed.md)).
- **Device credentials**: before its first sync the app enrolls with a code
  from the clinic's coordinator and keeps the returned device secret in the
  platform keystore (expo-secure-store, this device only). The HTTP
  transport sends a short-lived access token with every request and gets a
  new one with the secret when the server answers 401
  ([ADR 0010](adr/0010-device-authentication-with-enrollment-codes.md)).
- **Sync client**: framework-free TypeScript behind a `SyncTransport`
  interface (HTTP in the app, an in-memory server in tests). It pushes outbox
  mutations in batches, removes acknowledged ones and moves rejected ones to
  a `rejected_mutations` table, then pulls server changes page by page. Each
  page is applied in one transaction that also saves the cursor and the
  clock; pulled conflict states replace the local ones. When
  `EXPO_PUBLIC_SYNC_URL` is set, the app syncs every minute while it is in
  the foreground and as soon as it returns to the foreground, and the "Sync
  now" button runs a sync at once. Syncing while the app is closed (OS
  background tasks) is future work.

### Sync server (`server/`)

- **HTTP API**: standard library `net/http` with method-based routing:
  `GET /healthz` (the process is up), `GET /readyz` (the database answers a
  ping), `POST /v2/devices/register`, `POST /v2/devices/token`,
  `POST /v2/sync/push` and `GET /v2/sync/pull`. Push and pull require an
  access token: an HMAC-signed, 15-minute token that names the device and
  its clinic, checked without a database query. Request
  envelopes, size limits and clock drift are checked before anything is
  applied. Pull pages through the change log with opaque cursors (the
  sequence number of the last change returned).
- **Mutation applier**: validates mutations, drops duplicates by mutation
  ID, runs the server-side checks (record exists, references exist), merges
  each field with its conflict policy (a pure function in
  `internal/domain`, shared in behaviour with the app through test vectors)
  and appends accepted changes to the change log, all in one PostgreSQL
  transaction. A transaction-level advisory lock
  serializes pushes so the change log commits in sequence order
  ([ADR 0006](adr/0006-serialize-pushes-with-an-advisory-lock.md)).
- **Storage**: PostgreSQL through pgx, with SQL migrations embedded in the
  binary and applied by goose
  ([ADR 0005](adr/0005-postgresql-access-with-pgx-and-goose-migrations.md)).
  Each entity has a table with typed columns, `NOT NULL` required fields and
  foreign keys, plus `field_hlcs` and `item_tags`; a `mutations` table
  records applied mutation IDs, and a `conflicts` table keeps every conflict,
  open or closed, with the mutations that opened and closed it.
- **Tenancy**: every synced row and every mutation, change and conflict
  belongs to a clinic, and the clinic is part of the keys, so the same ID in
  two clinics names two rows. The clinic comes from the access token, every
  query filters on it, and pushes are serialized per clinic
  ([ADR 0011](adr/0011-clinic-tenancy-in-every-table.md)).
- **Administration**: the server binary also has admin commands to create
  clinics and enrollment codes and to revoke devices. Enrollment codes and
  device secrets are stored only as SHA-256 hashes.
- **Observability**: JSON logs on standard output, `GET /healthz` and
  `GET /readyz` for orchestrators, and optional OpenTelemetry tracing over
  OTLP/HTTP: a span per sync request, store spans with counts, and the wait
  for the clinic's push lock. Spans carry IDs and counts, never patient data
  ([ADR 0013](adr/0013-opentelemetry-tracing-off-by-default.md)).
- **Change log**: an append-only `changes` table with an increasing sequence
  number. Clients ask for "everything after cursor N".

## Data model

| Entity | Key fields | Notes |
|---|---|---|
| Clinic | id, name | Tenant boundary: every other row belongs to one clinic |
| Patient | id, given_name, family_name, sex, date_of_birth, phone, village, allergies, tags | `allergies` needs review on conflict; `tags` is an add-wins set |
| Visit | id, patient_id, visited_at, location, reason | |
| Vitals | id, visit_id, recorded_at, systolic_mmhg, diastolic_mmhg, pulse_bpm, temperature_c, weight_kg | |
| Note | id, visit_id, author, body, written_at | Append-only: notes are added, never merged |

IDs are UUIDv7 values generated on the device, so records can be created
offline without asking the server for an ID. Field types, bounds and
conflict policies are listed in the
[protocol spec](sync-protocol.md#data-model).

## Sync protocol

The full specification is in [sync-protocol.md](sync-protocol.md), and the
design behind it in
[ADR 0002](adr/0002-change-based-sync-with-field-level-conflict-policies.md).
In short:

- **Push** (`POST /v2/sync/push`): the device sends up to 200 outbox
  mutations, oldest first. Each mutation names one record, the fields that
  changed and an HLC timestamp such as
  `1796342400000:00042:01a23e59-c400-7000-8000-00000000000a`. The server
  answers `applied`, `duplicate` or `rejected` for each one.
- **Pull** (`GET /v2/sync/pull?cursor=...&limit=100`): the device fetches the
  changes after its cursor, applies them and saves the new cursor in the same
  transaction.
- Shared test vectors in [`testdata/`](../testdata/) keep the Go and
  TypeScript implementations in agreement
  ([ADR 0003](adr/0003-written-protocol-spec-with-shared-test-vectors.md)).

## Conflict resolution

Every field change carries a hybrid logical clock (HLC) timestamp. An HLC
orders events like wall-clock time but stays correct when a device's clock is
wrong.

| Policy | Used for | Behaviour | Status |
|---|---|---|---|
| Last writer wins, per field | Most fields | The change with the higher HLC wins; other fields of the same record are untouched | Done (Phase 2) |
| Immutable / append-only | References, notes | Set when the record is created; updates are rejected | Done (Phase 2) |
| Review required | Allergies | A write made without seeing the current value opens a conflict that keeps every competing value until a health worker picks one; the newest value is shown meanwhile ([ADR 0007](adr/0007-detect-concurrent-edits-with-base-clocks.md)) | Done (Phase 3) |
| Add-wins set | Patient tags | Additions from every device are kept; a removal only cancels the additions its writer had seen ([ADR 0008](adr/0008-add-wins-sets-for-patient-tags.md)) | Done (Phase 3) |

## Deployment

`deploy/docker-compose.yml` runs the server, PostgreSQL and Jaeger on one
host, with secrets from an ignored `deploy/.env`; CI starts it on every
server change, enrolls a device, runs the k6 smoke profile and checks that
traces arrive ([docs/deployment.md](deployment.md),
[ADR 0014](adr/0014-deploy-with-docker-compose-on-one-host.md)).

## Failure handling

- **Retries:** pushes are idempotent thanks to mutation IDs, so the client
  just retries after a timeout.
- **Interrupted pulls:** the cursor is saved only after a page is fully
  applied, so an interrupted pull resumes where it left off.
- **Server restarts:** graceful shutdown lets in-flight requests finish
  (`FIELDSYNC_SHUTDOWN_TIMEOUT`).

## Testing strategy

| Level | What it checks | Status |
|---|---|---|
| Unit | Handlers, configuration, conflict policies, HLC; shared merge vectors; a property test that random histories merge to the same state in any causal order | `go test`, Jest |
| Integration | Storage, push and pull against a real PostgreSQL (`FIELDSYNC_TEST_DATABASE_URL`, a fresh schema per test) | `go test`, PostgreSQL service in CI |
| Simulation | Simulated devices with skewed clocks making random offline edits and resolutions over a network that drops and duplicates messages, with fixed seeds; asserts convergence of every replica and the database, and each policy invariant ([docs/simulation.md](simulation.md)) | `go test` against the real handlers and PostgreSQL; also in Jest against an in-memory server |
| Load | k6 scenario where every virtual user is a device that pushes and pulls, with shared records that conflict ([docs/load-testing.md](load-testing.md)) | Smoke profile in CI; example results in the docs |
