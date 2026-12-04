# Sync protocol v1

This document is the single source of truth for how the fieldsync app and
server exchange data. The Go server and the TypeScript app both implement it,
and both run the shared test vectors in [`testdata/`](../testdata/) to prove
that they agree. If the code and this document disagree, the code has a bug.

The design behind the protocol is explained in
[ADR 0002](adr/0002-change-based-sync-with-field-level-conflict-policies.md).
The key words MUST, MUST NOT, SHOULD and MAY are used as described in
[RFC 2119](https://www.rfc-editor.org/rfc/rfc2119).

- [Overview](#overview)
- [Conventions](#conventions)
- [Hybrid logical clock](#hybrid-logical-clock)
- [Data model](#data-model)
- [Mutations](#mutations)
- [Validation](#validation)
- [Changes](#changes)
- [Endpoints](#endpoints)
- [Errors](#errors)
- [Limits](#limits)
- [Client behaviour](#client-behaviour)
- [Server behaviour](#server-behaviour)
- [Test vectors](#test-vectors)
- [Versioning](#versioning)

## Overview

1. Every local write on a device creates a **mutation**: one record, the
   fields that changed, and a hybrid logical clock (HLC) timestamp. The app
   stores the write and the mutation in the same SQLite transaction.
2. **Push:** the device sends its pending mutations, oldest first. The server
   applies each one at most once, keyed by its mutation ID.
3. For every field, the write with the highest HLC wins
   (field-level last-writer-wins). Each accepted mutation appends a
   **change** to the server's change log. A change holds only the fields
   that won.
4. **Pull:** the device asks for the changes after its **cursor**, applies
   them with the same last-writer-wins rule, and saves the new cursor.

Because every replica applies the same rule to the same set of writes, all
replicas converge, whatever order the writes arrive in.

## Conventions

- Request and response bodies are JSON encoded as UTF-8, with
  `Content-Type: application/json`. Member names use `snake_case`.
- **UUIDs** are written in lower-case canonical form,
  `xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx`. Upper-case or brace-wrapped forms
  are invalid. Clients SHOULD generate UUIDv7 values for record and mutation
  IDs, so IDs sort roughly by creation time, but the server accepts any
  version.
- A **device ID** is a UUID that the app generates once, on first launch, and
  keeps for the lifetime of the installation.
- **String lengths** are counted in Unicode code points, not bytes or UTF-16
  code units. `"ก"` and `"😀"` each have length 1.

## Hybrid logical clock

An HLC timestamp combines a physical time with a logical counter. It orders
events like wall-clock time, but it never goes backwards and it respects
causality: an edit made after seeing another edit always gets a larger
timestamp, even when the device's clock is wrong.

### Format

```text
1796342400000:00042:01a23e59-c400-7000-8000-00000000000a
└─── wall ──┘ └ctr┘ └──────────────── node ────────────┘
```

| Part | Format | Meaning |
|---|---|---|
| wall | exactly 13 ASCII digits, `0000000000000` to `9999999999999` | Milliseconds since the Unix epoch |
| counter | exactly 5 ASCII digits, `00000` to `99999` | Logical counter |
| node | 1 to 64 characters from `A-Z a-z 0-9 _ -` | ID of the clock; devices use their device ID |

The parts are joined with `:`. Nothing else is allowed: no signs, spaces,
non-ASCII digits or extra separators.

### Ordering

Timestamps are ordered by wall, then counter, then node, where nodes are
compared byte by byte (so `device-B` < `device-a`). Because wall and counter
have a fixed width, **comparing two HLC strings byte by byte gives the same
order**. Implementations MUST NOT use locale-aware comparison.

The node makes every timestamp unique, so two different writes never tie.

### Clock algorithm

A clock holds the last timestamp it issued, `(l, c)`, and its node. A new
clock starts at `(0, 0)`. A restored clock starts at the last timestamp it
issued before it was stopped, so it never repeats a timestamp. `pt` is the
current physical time in milliseconds.

**now** (a local event, such as a write):

```text
if pt > l:  l' = pt, c' = 0
else:       l' = l,  c' = c + 1
if c' > 99999: fail with counter_overflow (the state is unchanged)
l, c = l', c'
return (l, c, node)
```

**recv(r)** (a timestamp `r` received from elsewhere):

```text
if max_drift > 0 and r.wall > pt + max_drift: fail with clock_drift (the state is unchanged)
l' = max(l, r.wall, pt)
if   l' == l and l' == r.wall: c' = max(c, r.counter) + 1
elif l' == l:                  c' = c + 1
elif l' == r.wall:             c' = r.counter + 1
else:                          c' = 0
if c' > 99999: fail with counter_overflow (the state is unchanged)
l, c = l', c'
return (l, c, node)
```

### Clock drift

A device whose clock runs far ahead would win every conflict. The server
therefore runs `recv` with a drift bound (`FIELDSYNC_MAX_CLOCK_DRIFT`,
default 5 minutes) on the HLC of every pushed mutation, and rejects the push
with `clock_drift` if any HLC is too far ahead of the server's clock.

Clients run `recv` with the drift check disabled (`max_drift = 0`): every
timestamp they receive was already checked by the server, and a device with a
slow clock must be able to catch up.

A clock that ran ahead keeps its high timestamp after the device's time is
fixed, because an HLC never goes backwards. Its pushes are rejected until real
time catches up. The app keeps the mutations and reports the error.

## Data model

Phase 2 syncs four entity types. Every record has an `id` (a UUID chosen by
the device that created it). The record ID is not a field and never appears
in `fields`.

### Field types

| Type | JSON value | Rules |
|---|---|---|
| `string` | string | Length within the field's bounds |
| `enum` | string | One of the listed values |
| `integer` | number | Integral (`72` and `72.0` are both valid) and within bounds |
| `decimal` | number | Finite and within bounds |
| `date` | string | `YYYY-MM-DD`, a real calendar date, years 1900 to 2100 |
| `timestamp` | string | `YYYY-MM-DDTHH:MM:SS.sssZ` exactly (UTC, milliseconds), a real date and time, years 1900 to 2100 |
| `string_set` | array of strings | At most 50 items, each 1 to 100 code points, no duplicates; order carries no meaning |
| `ref` | string | UUID of a record of the referenced entity |

Optional fields MAY be `null`, which clears the value. Required fields MUST
NOT be `null`.

### Conflict policies

| Policy | Phase 2 behaviour | Phase 3 plan |
|---|---|---|
| `lww` | Field-level last-writer-wins by HLC | Unchanged |
| `immutable` | Set when the record is created; an `update` that includes it is rejected | Unchanged |
| `review_required` | Same as `lww` | Concurrent edits keep both values and flag the record for review |

A record whose fields are all `immutable` is append-only: it can be created
but never changed. Notes work this way.

### Entities

**`patient`**

| Field | Type | Required | Bounds | Policy |
|---|---|---|---|---|
| `given_name` | string | yes | 1 to 100 | lww |
| `family_name` | string | yes | 1 to 100 | lww |
| `sex` | enum: `female`, `male`, `other`, `unknown` | yes | | lww |
| `date_of_birth` | date | no | | lww |
| `phone` | string | no | 1 to 30 | lww |
| `village` | string | no | 1 to 100 | lww |
| `allergies` | string_set | no | | review_required |

**`visit`**

| Field | Type | Required | Bounds | Policy |
|---|---|---|---|---|
| `patient_id` | ref to `patient` | yes | | immutable |
| `visited_at` | timestamp | yes | | lww |
| `location` | string | no | 1 to 200 | lww |
| `reason` | string | no | 1 to 500 | lww |

**`vitals`**

| Field | Type | Required | Bounds | Policy |
|---|---|---|---|---|
| `visit_id` | ref to `visit` | yes | | immutable |
| `recorded_at` | timestamp | yes | | lww |
| `systolic_mmhg` | integer | no | 40 to 300 | lww |
| `diastolic_mmhg` | integer | no | 20 to 200 | lww |
| `pulse_bpm` | integer | no | 20 to 250 | lww |
| `temperature_c` | decimal | no | 25 to 45 | lww |
| `weight_kg` | decimal | no | 0.2 to 500 | lww |

**`note`** (append-only)

| Field | Type | Required | Bounds | Policy |
|---|---|---|---|---|
| `visit_id` | ref to `visit` | yes | | immutable |
| `author` | string | yes | 1 to 100 | immutable |
| `body` | string | yes | 1 to 5000 | immutable |
| `written_at` | timestamp | yes | | immutable |

All values in this repository, including the test vectors, are synthetic.

## Mutations

```json
{
  "id": "01a23e59-c400-7000-8000-000000000101",
  "entity": "patient",
  "entity_id": "01a23e22-d580-7000-8000-000000000001",
  "op": "update",
  "hlc": "1796342400000:00000:01a23933-6800-7000-8000-0000000000d1",
  "fields": { "phone": "+15550199", "village": null }
}
```

| Member | Type | Meaning |
|---|---|---|
| `id` | UUID | Mutation ID. The server applies a mutation ID at most once. |
| `entity` | string | Entity type, from [Entities](#entities) |
| `entity_id` | UUID | ID of the record |
| `op` | `"create"` or `"update"` | See below |
| `hlc` | HLC string | When the write happened. One timestamp covers every field in the mutation. |
| `fields` | object | Field names mapped to new values. Not empty. |

- **`create`** makes a new record. `fields` MUST contain every required
  field. Optional fields that are left out start as `null`.
- **`update`** changes fields of a record that already exists. `fields`
  MUST NOT contain `immutable` fields.

Records cannot be deleted in v1.

## Validation

The server validates every pushed mutation, and the app validates every
mutation before it writes it to the outbox, using the same rules. Validation
stops at the first error, checked in this order:

1. The mutation is a JSON object, else `invalid_mutation`.
2. It has no members other than the six above, else `invalid_mutation` for
   the first unknown member in byte order.
3. `id` is a UUID, else `invalid_mutation`.
4. `entity` is a known entity type, else `unknown_entity` (or
   `invalid_mutation` if it is not a string).
5. `entity_id` is a UUID, else `invalid_mutation`.
6. `op` is `create` or `update`, else `invalid_mutation`.
7. `hlc` is a valid HLC string, else `invalid_hlc`.
8. `fields` is a non-empty object, else `invalid_mutation`.
9. Each field, in byte order of field name: it exists on the entity
   (`unknown_field`), it is not immutable when `op` is `update`
   (`immutable_field`), and its value is valid for its type (`invalid_field`).
10. When `op` is `create`, every required field is present, checked in the
    order of the entity table above (`missing_field`).

The `field` member of the error names the member or field that failed
(`id`, `entity`, `entity_id`, `op`, `hlc`, `fields`, or a field name). Error
messages are for people and are not part of the protocol.

The server also checks things that the app cannot check on its own:

| Check | Error code |
|---|---|
| The HLC node equals the request's `device_id` | `invalid_hlc` |
| `create`: no record with this ID exists | `already_exists` |
| `update`: the record exists | `not_found` |
| `create`: every `ref` field points to an existing record of the right entity | `invalid_reference` |

## Changes

A change is what the server's change log stores for an applied mutation, and
what pull returns.

```json
{
  "mutation_id": "01a23e59-c400-7000-8000-000000000101",
  "entity": "patient",
  "entity_id": "01a23e22-d580-7000-8000-000000000001",
  "op": "update",
  "hlc": "1796342400000:00000:01a23933-6800-7000-8000-0000000000d1",
  "fields": { "phone": "+15550199" }
}
```

`fields` holds only the fields that won when the server applied the
mutation. A mutation in which no field won (every field had already been
written with a higher HLC) is still recorded as applied, but it adds no
change. The first change for a record is always its `create`.

## Endpoints

There is no authentication in v1. Device authentication arrives in Phase 5.

### `POST /v1/sync/push`

Request:

```json
{
  "device_id": "01a23933-6800-7000-8000-0000000000d1",
  "mutations": [ { "...": "mutation" } ]
}
```

`mutations` holds 1 to 200 mutations, oldest first. The server processes
them in order, so a later mutation can update a record that an earlier one
in the same batch created.

Response `200 OK`:

```json
{
  "results": [
    { "mutation_id": "01a23e59-c400-7000-8000-000000000101", "status": "applied" },
    { "mutation_id": "01a23e59-c400-7000-8000-000000000102", "status": "duplicate" },
    {
      "mutation_id": "01a23e59-c400-7000-8000-000000000103",
      "status": "rejected",
      "error": { "code": "invalid_field", "field": "sex", "message": "must be one of female, male, other, unknown" }
    }
  ],
  "server_hlc": "1796342400123:00000:server"
}
```

- `results` has one entry per mutation, in request order. `mutation_id` is
  omitted when the mutation had no valid `id`.
- `applied`: the mutation was accepted now.
- `duplicate`: a mutation with this ID was applied earlier. Nothing changed.
- `rejected`: the mutation is invalid and was not applied. Retrying it
  unchanged will fail again (except for `not_found` and `invalid_reference`,
  whose outcome depends on the server's state).
- `server_hlc` is a fresh timestamp from the server's clock. The client
  passes it to `recv` so its clock catches up.

All accepted mutations of a request are committed in one transaction. If the
request fails with an error status, nothing was applied and the client can
retry the same batch.

### `GET /v1/sync/pull`

| Query parameter | Default | Meaning |
|---|---|---|
| `cursor` | empty | Value of `next_cursor` from the previous pull. Empty or absent means "from the beginning". |
| `limit` | 100 | Maximum number of changes, 1 to 500 |

Response `200 OK`:

```json
{
  "changes": [ { "...": "change" } ],
  "next_cursor": "1240",
  "has_more": true,
  "server_hlc": "1796342400123:00001:server"
}
```

- `changes` are in the order the server applied them.
- `next_cursor` is the cursor for the next pull. It equals the request's
  cursor when `changes` is empty.
- `has_more` is `true` when more changes are already available.
- Cursors are opaque strings. Clients MUST NOT parse or construct them.

## Errors

Requests that fail as a whole return an error status and this body:

```json
{ "error": { "code": "invalid_request", "message": "mutations must contain 1 to 200 items" } }
```

| Status | Code | When |
|---|---|---|
| 400 | `invalid_request` | The body is not valid JSON, has unknown members, or breaks a rule for `device_id` or `mutations` |
| 400 | `invalid_cursor` | The cursor is malformed, or is ahead of the server's change log |
| 400 | `invalid_limit` | `limit` is not an integer from 1 to 500 |
| 413 | `payload_too_large` | The body is larger than 1 MiB |
| 415 | `unsupported_media_type` | `Content-Type` is not `application/json` |
| 422 | `clock_drift` | An HLC in the batch is too far ahead of the server's clock |
| 500 | `internal` | Unexpected server error; retry later |

Mutation-level error codes, returned inside `results`:

| Code | Meaning |
|---|---|
| `invalid_mutation` | The mutation's structure is wrong |
| `unknown_entity` | `entity` is not a known entity type |
| `invalid_hlc` | `hlc` is malformed, or its node is not the device ID |
| `unknown_field` | A field does not exist on the entity |
| `immutable_field` | An `update` includes an immutable field |
| `invalid_field` | A field value is invalid for its type |
| `missing_field` | A `create` lacks a required field |
| `already_exists` | A `create` targets an existing record |
| `not_found` | An `update` targets a record that does not exist |
| `invalid_reference` | A `ref` field points to a missing record |

## Limits

| Limit | Value |
|---|---|
| Mutations per push | 1 to 200 |
| Push body size | 1 MiB |
| Changes per pull | 1 to 500, default 100 |
| Accepted clock drift | 5 minutes by default (`FIELDSYNC_MAX_CLOCK_DRIFT`) |

## Client behaviour

**Writes.** In one SQLite transaction the app:

1. takes `hlc = clock.now()` and saves the clock state,
2. validates the mutation,
3. writes the fields to the record with the
   [last-writer-wins rule](#applying-fields) (a local write always wins, since
   its HLC is the newest the device has seen),
4. appends the mutation to the outbox.

**Sync.** When the device is online:

1. **Push** the outbox in batches, oldest first. Remove `applied` and
   `duplicate` mutations from the outbox. Move `rejected` mutations to a
   rejected-mutations table, so a person can look at them. Pass `server_hlc`
   to `clock.recv`. On a network error, a 5xx status or `clock_drift`, stop
   and retry later; the outbox is unchanged.
2. **Pull** pages until `has_more` is `false`. Apply each page in one SQLite
   transaction: apply every change with the last-writer-wins rule, pass every
   change's HLC to `clock.recv`, save the clock state and save
   `next_cursor`. The cursor is saved only together with the page it
   belongs to, so an interrupted pull resumes where it stopped.

Pushing before pulling means the server already has the device's writes when
the device pulls, so the device sees the merged result.

### Applying fields

Every replica stores, next to each record, the HLC of the write that set each
field. To apply a mutation or change with timestamp `h`:

```text
for each (field, value) in fields:
    if the record has no HLC for field, or h > its HLC:
        set field = value and its HLC = h
```

A device also receives its own changes back in pulls. Applying them again
changes nothing, because `h` is not greater than the stored HLC.

## Server behaviour

A push request runs in one PostgreSQL transaction:

1. Check every mutation's HLC against the drift bound. If one fails, roll
   back and return `422 clock_drift`.
2. Take a transaction-level advisory lock that serializes change-log writers
   (see [Why pushes are serialized](#why-pushes-are-serialized)).
3. For each mutation, in order:
   1. If its ID is valid and already recorded, the result is `duplicate`.
   2. Validate it, then run the server-side checks. On failure the result is
      `rejected`.
   3. Apply the fields with the last-writer-wins rule, record the mutation
      ID, and append a change if any field won. The result is `applied`.
4. Commit.

### Why pushes are serialized

Pull pages through the change log by sequence number. If two transactions
took sequence numbers 10 and 11 and number 11 committed first, a client could
pull 11, save it as its cursor, and never see 10. Holding a transaction-level
advisory lock while appending to the change log makes commits happen in
sequence order, so a cursor never skips a change. This limits push
throughput, which the Phase 4 load tests will measure.

## Test vectors

| File | Contents |
|---|---|
| [`testdata/hlc-vectors.json`](../testdata/hlc-vectors.json) | Valid and invalid HLC strings, ordering cases, and clock scenarios (`now` and `recv` steps with given physical times and expected results or errors) |
| [`testdata/mutation-vectors.json`](../testdata/mutation-vectors.json) | Valid mutations, and invalid mutations with the expected error `code` and `field` |

The Go tests (`server/internal/hlc`, `server/internal/domain`) and the Jest
tests (`mobile/src/sync`, `mobile/src/domain`) read these files directly.
Any change to the rules above starts with a change to the vectors.

## Versioning

The protocol version is part of the URL (`/v1/`). Adding optional response
members or new entity types is backwards compatible. Changing the meaning of
an existing member, the HLC format or a validation rule needs a new version.
