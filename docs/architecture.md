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

- **Local database**: SQLite on the device via `expo-sqlite`, behind a small
  `SqlDatabase` interface so the storage logic is tested against real SQLite
  (`node:sqlite`) in Jest
  ([ADR 0004](adr/0004-sqlite-interface-tested-with-node-sqlite.md)).
  Versioned migrations create one table per entity, the outbox and the sync
  state. The UI only ever reads from here.
- **Repository layer**: each write validates the mutation with the shared
  protocol rules, updates the local tables and appends the mutation to the
  outbox in the same SQLite transaction, so the two can never disagree. Each
  row stores the HLC of the write that set each field (`field_hlcs`), and
  local writes and pulled changes go through the same last-writer-wins
  function. The device ID and the last HLC are saved in `sync_state`, so the
  clock never repeats a timestamp after a restart.
- **Screens**: a patient list and a registration form. They read and write
  only through the repository, so they work the same with or without a
  network. Form input is checked with the same field rules the server
  applies.
- **Sync client**: framework-free TypeScript behind a `SyncTransport`
  interface (HTTP in the app, an in-memory server in tests). It pushes outbox
  mutations in batches, removes acknowledged ones and moves rejected ones to
  a `rejected_mutations` table, then pulls server changes page by page. Each
  page is applied in one transaction that also saves the cursor and the
  clock. The "Sync now" button runs it when `EXPO_PUBLIC_SYNC_URL` is set;
  automatic background sync is future work.

### Sync server (`server/`)

- **HTTP API**: standard library `net/http` with method-based routing:
  `GET /healthz`, `POST /v1/sync/push` and `GET /v1/sync/pull`. Request
  envelopes, size limits and clock drift are checked before anything is
  applied. Pull pages through the change log with opaque cursors (the
  sequence number of the last change returned).
- **Mutation applier**: validates mutations, drops duplicates by mutation
  ID, runs the server-side checks (record exists, references exist), applies
  field-level last-writer-wins and appends accepted changes to the change
  log, all in one PostgreSQL transaction. A transaction-level advisory lock
  serializes pushes so the change log commits in sequence order
  ([ADR 0006](adr/0006-serialize-pushes-with-an-advisory-lock.md)).
- **Storage**: PostgreSQL through pgx, with SQL migrations embedded in the
  binary and applied by goose
  ([ADR 0005](adr/0005-postgresql-access-with-pgx-and-goose-migrations.md)).
  Each entity has a table with typed columns, `NOT NULL` required fields and
  foreign keys, plus `field_hlcs`; a `mutations` table records applied
  mutation IDs.
- **Change log**: an append-only `changes` table with an increasing sequence
  number. Clients ask for "everything after cursor N".

## Data model

| Entity | Key fields | Notes |
|---|---|---|
| Clinic | id, name | Tenant boundary *(planned, Phase 5)* |
| Patient | id, given_name, family_name, sex, date_of_birth, phone, village, allergies | `allergies` needs review on conflict |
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

- **Push** (`POST /v1/sync/push`): the device sends up to 200 outbox
  mutations, oldest first. Each mutation names one record, the fields that
  changed and an HLC timestamp such as
  `1796342400000:00042:01a23e59-c400-7000-8000-00000000000a`. The server
  answers `applied`, `duplicate` or `rejected` for each one.
- **Pull** (`GET /v1/sync/pull?cursor=...&limit=100`): the device fetches the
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
| Review required | Allergies | Both values are kept and the record is flagged for a health worker | Declared; behaves as last writer wins until Phase 3 |
| Add-wins set | Tags and lists | Additions from both sides are kept | *(planned, Phase 3)* |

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
| Unit | Handlers, configuration, conflict policies, HLC | `go test`, Jest |
| Integration | Storage, push and pull against a real PostgreSQL (`FIELDSYNC_TEST_DATABASE_URL`, a fresh schema per test) | `go test`, PostgreSQL service in CI |
| Simulation | Many simulated devices making random offline edits over a flaky network, with a fixed random seed; asserts that every replica converges to the highest-HLC value of every field | In Jest against an in-memory server; a server-backed version is planned for Phase 4 |
| Load | k6 scenarios with thousands of devices syncing | *(planned)* |
