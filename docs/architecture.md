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

- **Local database** *(planned)*: SQLite on the device via `expo-sqlite`.
  The UI only ever reads from here.
- **Repository layer** *(planned)*: each write updates the local tables and
  appends a mutation to the outbox in the same SQLite transaction, so the two
  can never disagree.
- **Sync worker** *(planned)*: when the device is online, it pushes outbox
  mutations in batches, then pulls server changes since its last cursor and
  applies them locally.

### Sync server (`server/`)

- **HTTP API**: standard library `net/http` with method-based routing.
  Today it serves `GET /healthz` only.
- **Mutation applier** *(planned)*: validates mutations, drops duplicates by
  mutation ID, applies each field's conflict policy and appends accepted
  changes to the change log, all in one PostgreSQL transaction.
- **Change log** *(planned)*: an append-only table with an increasing
  sequence number. Clients ask for "everything after cursor N".

## Data model (first sketch)

| Entity | Key fields | Notes |
|---|---|---|
| Clinic | id, name | Tenant boundary |
| Patient | id, clinic_id, name, date_of_birth, sex, allergies | `allergies` needs review on conflict |
| Visit | id, patient_id, visited_at, location | |
| Vitals | id, visit_id, blood_pressure, pulse, temperature, weight | |
| Note | id, visit_id, author_id, body | Append-only: notes are added, never merged |

IDs are UUIDv7 values generated on the device, so records can be created
offline without asking the server for an ID.

## Sync protocol (draft)

The design is described in
[ADR 0002](adr/0002-change-based-sync-with-field-level-conflict-policies.md).

**Push:** `POST /v1/sync/push`

```jsonc
{
  "device_id": "0193a6f2-...",
  "mutations": [
    {
      "id": "0193a6f3-...",          // UUIDv7, used for idempotency
      "entity": "patient",
      "entity_id": "0193a6f1-...",
      "op": "upsert",
      "fields": { "name": "...", "allergies": ["penicillin"] },
      "hlc": "1764806400000:0003:device-a"
    }
  ]
}
```

The response says which mutations were applied, which had already been seen,
and which produced conflicts.

**Pull:** `GET /v1/sync/pull?cursor=1234&limit=500`

Returns changes with a sequence number greater than the cursor, plus the next
cursor. The client saves the new cursor only after it has applied the whole
page.

## Conflict resolution (draft)

Every field change carries a hybrid logical clock (HLC) timestamp. An HLC
orders events like wall-clock time but stays correct when a device's clock is
wrong.

| Policy | Used for | Behaviour |
|---|---|---|
| Last writer wins, per field | Most fields | The change with the higher HLC wins; other fields of the same record are untouched |
| Add-wins set | Tags and lists | Additions from both sides are kept |
| Append-only | Notes | Records are only created, so there is nothing to merge |
| Review required | Allergies, medications | Both values are kept and the record is flagged for a health worker |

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
| Integration | Push and pull against a real PostgreSQL (Testcontainers) | *(planned)* |
| Simulation | Many simulated devices making random offline edits over a flaky network, with a fixed random seed; asserts that every replica converges | *(planned)* |
| Load | k6 scenarios with thousands of devices syncing | *(planned)* |
