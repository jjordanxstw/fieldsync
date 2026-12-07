# Sync protocol v2

This document is the single source of truth for how the fieldsync app and
server exchange data. The Go server and the TypeScript app both implement it,
and both run the shared test vectors in [`testdata/`](../testdata/) to prove
that they agree. If the code and this document disagree, the code has a bug.

The design behind the protocol is explained in
[ADR 0002](adr/0002-change-based-sync-with-field-level-conflict-policies.md),
and the conflict policies added in v2 in
[ADR 0007](adr/0007-detect-concurrent-edits-with-base-clocks.md) and
[ADR 0008](adr/0008-add-wins-sets-for-patient-tags.md).
The key words MUST, MUST NOT, SHOULD and MAY are used as described in
[RFC 2119](https://www.rfc-editor.org/rfc/rfc2119).

- [Overview](#overview)
- [Conventions](#conventions)
- [Hybrid logical clock](#hybrid-logical-clock)
- [Data model](#data-model)
- [Mutations](#mutations)
- [Validation](#validation)
- [Merging writes](#merging-writes)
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
3. Every field is merged with its **conflict policy**. Most fields use
   field-level last-writer-wins: the write with the highest HLC wins. Fields
   that need a person's judgement keep every concurrent value as an open
   **conflict** until someone resolves it, and set fields merge additions
   from every device. Each accepted mutation appends a **change** to the
   server's change log. A change holds only what the mutation changed.
4. **Pull:** the device asks for the changes after its **cursor**, applies
   them with the same rules, and saves the new cursor.

Because every replica applies the same rules to the same set of writes, all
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

fieldsync syncs four entity types. Every record has an `id` (a UUID chosen by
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
NOT be `null`. Fields with the `add_wins` policy are never `null`: a record
without items has the empty set, and mutations change them with
[set operations](#set-operations) instead of whole values.

### Conflict policies

| Policy | Field types | Behaviour |
|---|---|---|
| `lww` | any | Field-level last-writer-wins by HLC |
| `immutable` | any | Set when the record is created; an `update` that includes it is rejected |
| `review_required` | any | The value follows last-writer-wins, but a write made without seeing the current value opens a **conflict** that keeps every competing value until a person resolves it ([details](#review-required-fields)) |
| `add_wins` | `string_set` | Mutations add and remove items. An item stays in the set while it has an addition that no removal has seen, so concurrent additions are all kept and an addition beats a concurrent removal ([details](#add-wins-sets)) |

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
| `tags` | string_set | no | | add_wins |

`allergies` is clinically sensitive, so concurrent edits are reviewed by a
person. `tags` holds working labels such as `follow-up` or `home-visit`,
where keeping every device's additions is the right default.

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
  "fields": { "phone": "+15550199", "allergies": ["penicillin", "latex"] },
  "base": { "allergies": ["1796342300000:00002:01a23933-6800-7000-8000-0000000000d1"] }
}
```

| Member | Type | Meaning |
|---|---|---|
| `id` | UUID | Mutation ID. The server applies a mutation ID at most once. |
| `entity` | string | Entity type, from [Entities](#entities) |
| `entity_id` | UUID | ID of the record |
| `op` | `"create"` or `"update"` | See below |
| `hlc` | HLC string | When the write happened. One timestamp covers every field in the mutation. |
| `fields` | object | Field names mapped to new values, or to set operations for `add_wins` fields. Not empty. |
| `base` | object | Optional. What the device had seen of `review_required` and `add_wins` fields when it made the write: field names mapped to lists of HLCs (see [Merging writes](#merging-writes)). |

- **`create`** makes a new record. `fields` MUST contain every required
  field. Optional fields that are left out start as `null`, and `add_wins`
  fields start empty. A `create` has no `base` entries.
- **`update`** changes fields of a record that already exists. `fields`
  MUST NOT contain `immutable` fields.

Records cannot be deleted in v2.

### Base clocks

An HLC alone cannot tell whether a write was made by someone who had seen
the value it replaces: a higher timestamp only means "later", not "aware
of". So a mutation names, for the fields where this matters, the writes it
replaces. `base[field]` lists the HLCs of those writes:

- For a **`review_required`** field: the HLC of the value the device showed
  when the edit was made (the field's entry in `field_hlcs`), or an empty
  list if the field had no value. A device that resolves a conflict lists
  the HLC of every competing value instead.
- For an **`add_wins`** field: the addition tags the device had seen for the
  items it removes (see [Add-wins sets](#add-wins-sets)).

A missing entry is the same as an empty list. Clients SHOULD send an entry
for every `review_required` field they update: without one, an edit of a
field that has a value always opens a conflict, which is safe but noisy.

### Set operations

The value of an `add_wins` field in a mutation is an object:

```json
{ "add": ["follow-up"], "remove": ["home-visit"] }
```

`add` and `remove` are optional lists of items. Each list follows the
`string_set` rules (at most 50 items, each 1 to 100 code points, no
duplicates). No item may appear in both lists, and at least one item must
be listed. A `create` MUST NOT remove items.

## Validation

The server validates every pushed mutation, and the app validates every
mutation before it writes it to the outbox, using the same rules. Validation
stops at the first error, checked in this order:

1. The mutation is a JSON object, else `invalid_mutation`.
2. It has no members other than the seven above, else `invalid_mutation` for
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
   The value of an `add_wins` field must be a valid
   [set operation](#set-operations) (`invalid_field`).
10. When `op` is `create`, every required field is present, checked in the
    order of the entity table above (`missing_field`).
11. If `base` is present, it is an object, else `invalid_mutation`. Each
    entry, in byte order of field name: `op` is `update`, the field is in
    `fields`, and its policy is `review_required` or `add_wins`; its value
    is a list of at most 100 distinct HLC strings, each less than `hlc`.
    Any failure is `invalid_mutation`.

The `field` member of the error names the member or field that failed
(`id`, `entity`, `entity_id`, `op`, `hlc`, `fields`, `base`, or a field
name). Errors in `base` always name `base`. Error messages are for people
and are not part of the protocol.

The server also checks things that the app cannot check on its own:

| Check | Error code |
|---|---|
| The HLC node equals the request's `device_id` | `invalid_hlc` |
| `create`: no record with this ID exists | `already_exists` |
| `update`: the record exists | `not_found` |
| `create`: every `ref` field points to an existing record of the right entity | `invalid_reference` |

## Merging writes

Every replica (the server and each device) keeps, next to each record:

- `field_hlcs`: for `lww`, `immutable` and `review_required` fields, the HLC
  of the write that set the current value;
- `item_tags`: for `add_wins` fields, the **addition tags** of every item:
  the HLCs of the writes that added it, minus the ones that removals
  cancelled;
- **open conflicts**: for `review_required` fields, the competing values
  (**candidates**), each `{ "hlc": "...", "value": ... }`, in HLC order.

A **write** has an HLC `h`, a set of fields and a base. The server applies
every pushed mutation as a write, and a device applies every local edit as
a write, field by field, with the rules below. `seen` is `base[field]`, or
an empty list if the base has no entry for the field.

### Last-writer-wins fields

`lww` and `immutable` fields, and the value of `review_required` fields:

```text
if the record has no HLC for field, or h > its HLC:
    set field = value and its HLC = h
```

### Review-required fields

```text
candidates = the field's open conflict, if it has one,
             else [{hlc: field_hlcs[field], value: current value}] if the field has an HLC,
             else []
next = [c in candidates where c.hlc is not in seen] + [{hlc: h, value: value}]
among candidates with equal values, keep only the one with the highest HLC
sort next by HLC
the field's open conflict = next if it has two or more candidates, else none
set the value with last-writer-wins, as above
```

Two values are equal when both are `null`, both are the same string or
number, or both are sets with the same items in any order.

Collapsing equal values lets two people who made the same edit avoid a
pointless review. It also makes the outcome depend a little on the order in
which the server receives writes: a candidate that was collapsed into an
equal, newer one is later replaced together with it, while the same write
arriving after that replacement stays as a candidate. Either way no value
is dropped unseen, because a candidate only disappears for an equal value
or for a write whose author saw that value. Devices take the server's
conflicts as they are (see [Applying changes](#applying-changes)), so every
replica still agrees. When no two writes set the same value, the open
conflicts do not depend on the order at all.

Every HLC in a base is lower than the write's own HLC, so the candidate
with the highest HLC is never replaced: the field's value is always the
newest candidate. The conflict decides what a person must review, not
which value is shown in the meantime, and the values converge exactly as
last-writer-wins values do.

For example, devices A and B both show `allergies = ["penicillin"]`, set at
HLC `h0`:

1. A adds latex: it writes `["penicillin", "latex"]` at `hA` with base
   `[h0]`. The only candidate was `h0`, which A had seen, so A's value
   replaces it. No conflict.
2. B, which has not synced yet, clears the list: it writes `[]` at `hB`
   with base `[h0]`. A's value is not in B's base, so it stays, and the
   field now has an open conflict with two candidates, A's and B's.
3. A health worker reviews the conflict and keeps A's list: the device
   writes `["penicillin", "latex"]` with base `[hA, hB]`. Both candidates
   are replaced, one value remains, and the conflict closes.

**Resolving a conflict** is therefore an ordinary update of the field whose
base lists the HLC of every candidate (and the field's own HLC, if the
device has a newer local value). If another device wrote the field at the
same time, its value is not in the base, so the conflict stays open with
that value and the resolution as candidates. An ordinary edit lists only
the field's HLC, so it replaces the value that was shown and leaves the
other candidates open.

### Add-wins sets

```text
for each item in value.remove:
    remove every tag in seen from item_tags[field][item]
    if the item has no tags left, drop it
for each item in value.add:
    add h to item_tags[field][item]
the field's value = the items that have tags, sorted by code point
```

A removal cancels only the additions its writer had seen. An item that
another device added at the same time keeps that device's tag, so it stays
in the set: additions win over concurrent removals. Applying the same write
twice changes nothing. Concurrent additions can make a set larger than 50
items; the limit applies to each list of a set operation.

## Changes

A change is what the server's change log stores for an applied mutation, and
what pull returns. It describes what the mutation changed.

```json
{
  "mutation_id": "01a23e59-c400-7000-8000-000000000101",
  "entity": "patient",
  "entity_id": "01a23e22-d580-7000-8000-000000000001",
  "op": "update",
  "hlc": "1796342400000:00000:01a23933-6800-7000-8000-0000000000d1",
  "fields": { "phone": "+15550199", "tags": { "remove": ["home-visit"] } },
  "base": { "tags": ["1796342300000:00000:01a23933-6800-7000-8000-0000000000d2"] },
  "conflicts": {
    "allergies": [
      { "hlc": "1796342300000:00004:01a23933-6800-7000-8000-0000000000d2", "value": [] },
      { "hlc": "1796342400000:00000:01a23933-6800-7000-8000-0000000000d1", "value": ["penicillin", "latex"] }
    ]
  }
}
```

| Member | Meaning |
|---|---|
| `fields` | The fields that won by last-writer-wins and, for `add_wins` fields, the part of the set operation that changed something: every added item, and the removed items that lost a tag. Fields where nothing changed are left out, so `fields` may be empty. |
| `base` | Optional. For each `add_wins` field in `fields` that removes items: the addition tags that the removal cancelled, in HLC order. |
| `conflicts` | Optional. For each `review_required` field whose open conflict the mutation opened, changed or closed: the candidates after the mutation, in HLC order, or an empty list if the conflict closed. |

A mutation that changed nothing (every field had already been written with
a higher HLC and no conflict changed) is still recorded as applied, but it
adds no change. The first change for a record is always its `create`.

## Endpoints

### Authentication

Devices authenticate with short-lived access tokens
([ADR 0010](adr/0010-device-authentication-with-enrollment-codes.md)). A
device enrolls once with an enrollment code from an operator, receives a
device secret, and exchanges the secret for access tokens:

| Request | Body | Answer |
|---|---|---|
| `POST /v2/devices/register` | `{"device_id": "<uuid>", "enrollment_code": "7KQF-9M2X-T4BD"}` | `201` with `device_id`, `clinic_id`, `device_secret`, `access_token`, `token_type` (`"Bearer"`) and `expires_in` (seconds) |
| `POST /v2/devices/token` | `{"device_id": "<uuid>", "device_secret": "<secret>"}` | `200` with `access_token`, `token_type` and `expires_in` |

- An enrollment code is 12 characters of Crockford base32, usually shown in
  groups of four. The server ignores case, spaces and dashes, and reads `O`
  as `0` and `I` or `L` as `1`. A code enrolls a limited number of devices
  and expires.
- The device secret is shown only once. Clients MUST keep it in secure
  storage and MUST NOT send it anywhere else.
- `POST /v2/sync/push` and `GET /v2/sync/pull` require
  `Authorization: Bearer <access_token>`. Without a valid, unexpired token
  the server answers `401 unauthorized` with a `WWW-Authenticate: Bearer`
  header; the client then gets a new token and retries once.
- A push whose `device_id` is not the token's device is refused with
  `403 device_mismatch`.
- Access tokens are opaque to clients. They expire after `expires_in`
  seconds (15 minutes by default).
- Every device belongs to one clinic. Push and pull work on that clinic's
  data only: records, mutation IDs, conflicts and the change log of other
  clinics are invisible, and the same ID in two clinics names two different
  records ([ADR 0011](adr/0011-clinic-tenancy-in-every-table.md)).

### `POST /v2/sync/push`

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

### `GET /v2/sync/pull`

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
| 401 | `unauthorized` | The access token is missing, malformed, forged or expired |
| 401 | `invalid_enrollment_code` | Registration: the code is malformed, unknown, expired or used up |
| 401 | `invalid_credentials` | Token: the device is unknown or revoked, or the secret is wrong |
| 403 | `device_mismatch` | Push: `device_id` is not the device of the access token |
| 409 | `device_exists` | Registration: a device with this ID is already registered |
| 400 | `invalid_cursor` | The cursor is malformed, or is ahead of the server's change log |
| 400 | `invalid_limit` | `limit` is not an integer from 1 to 500 |
| 413 | `payload_too_large` | The body is larger than 1 MiB |
| 415 | `unsupported_media_type` | `Content-Type` is not `application/json` |
| 422 | `clock_drift` | An HLC in the batch is too far ahead of the server's clock |
| 429 | `rate_limited` | Registration and token: too many requests from this client address; `Retry-After` gives the seconds to wait |
| 500 | `internal` | Unexpected server error; retry later |

Mutation-level error codes, returned inside `results`:

| Code | Meaning |
|---|---|
| `invalid_mutation` | The mutation's structure is wrong |
| `unknown_entity` | `entity` is not a known entity type |
| `invalid_hlc` | `hlc` is malformed, or its node is not the device ID |
| `unknown_field` | A field does not exist on the entity |
| `immutable_field` | An `update` includes an immutable field |
| `invalid_field` | A field value is invalid for its type, or a set operation is invalid |
| `missing_field` | A `create` lacks a required field |
| `already_exists` | A `create` targets an existing record |
| `not_found` | An `update` targets a record that does not exist |
| `invalid_reference` | A `ref` field points to a missing record |

## Limits

| Limit | Value |
|---|---|
| Mutations per push | 1 to 200 |
| Push body size | 1 MiB |
| Registration and token body size | 4 KiB |
| Access token lifetime | 15 minutes by default (`FIELDSYNC_TOKEN_TTL`) |
| Changes per pull | 1 to 500, default 100 |
| Items per list of a set operation | at most 50 |
| HLCs per `base` entry | at most 100 |
| Accepted clock drift | 5 minutes by default (`FIELDSYNC_MAX_CLOCK_DRIFT`) |

## Client behaviour

**Writes.** In one SQLite transaction the app:

1. takes `hlc = clock.now()` and saves the clock state,
2. builds the mutation. For each `review_required` field it sets, the base
   entry is the field's HLC, or an empty list if the field has none; when
   the edit resolves a conflict, it is the HLC of every candidate plus the
   field's HLC. For each `add_wins` field, it compares the new set with the
   current one: new items go to `add`, missing ones to `remove`, and the
   base entry lists the addition tags of the removed items,
3. validates the mutation,
4. applies it to the record as a write, with the
   [same rules as the server](#merging-writes), including conflicts (a local
   write always wins last-writer-wins, since its HLC is the newest the
   device has seen),
5. appends the mutation to the outbox.

**Enrollment.** Before its first sync, the device registers with an
enrollment code that a person types in, and keeps the device secret in
secure storage. Each sync request carries an access token; on `401`, the
client gets a new token with its secret and retries the request once.

**Sync.** When the device is online:

1. **Push** the outbox in batches, oldest first. Remove `applied` and
   `duplicate` mutations from the outbox. Move `rejected` mutations to a
   rejected-mutations table, so a person can look at them. Pass `server_hlc`
   to `clock.recv`. On a network error, a 5xx status or `clock_drift`, stop
   and retry later; the outbox is unchanged.
2. **Pull** pages until `has_more` is `false`. Apply each page in one SQLite
   transaction: apply every change as described below, pass every change's
   HLC to `clock.recv`, save the clock state and save `next_cursor`. The
   cursor is saved only together with the page it belongs to, so an
   interrupted pull resumes where it stopped.

Pushing before pulling means the server already has the device's writes when
the device pulls, so the device sees the merged result.

### Applying changes

To apply a pulled change with timestamp `h`:

```text
for each (field, value) in change.fields:
    add_wins fields: apply the set operation as in Add-wins sets,
                     with seen = change.base[field]
    other fields:    apply last-writer-wins
for each (field, candidates) in change.conflicts:
    the field's open conflict = candidates, or none if the list is empty
```

The server decides which writes conflict, because only it sees every
write in one order. A device takes the server's conflicts as they are and
does not run the review-required rule on pulled changes. It runs that rule
only on its own writes, so a conflict that a person resolves offline closes
on the device at once.

A device also receives its own changes back in pulls. Applying them again
changes nothing: `h` is not greater than the stored HLC, an addition tag
that is already there is not added twice, and the conflict state is the
one the device already has, or a newer one from the server.

## Server behaviour

A push request runs in one PostgreSQL transaction:

1. Check every mutation's HLC against the drift bound. If one fails, roll
   back and return `422 clock_drift`.
2. Take a transaction-level advisory lock that serializes the clinic's
   change-log writers (see [Why pushes are serialized](#why-pushes-are-serialized)).
   Pushes of different clinics do not wait for each other.
3. For each mutation, in order:
   1. If its ID is valid and already recorded, the result is `duplicate`.
   2. Validate it, then run the server-side checks. On failure the result is
      `rejected`.
   3. Apply it as a write with the [merge rules](#merging-writes), record
      the mutation ID and the conflicts it opened, changed or closed, and
      append a change if it changed anything. The result is `applied`.
4. Commit.

The server keeps every conflict, open or closed, with the mutations that
opened and closed it, so a conflict and its resolution can be audited later.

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
| [`testdata/merge-vectors.json`](../testdata/merge-vectors.json) | Merge scenarios for patient records: a starting state, a sequence of writes with the change each one produces, and the final state, including open conflicts and addition tags |

The Go tests (`server/internal/hlc`, `server/internal/domain`) and the Jest
tests (`mobile/src/sync`, `mobile/src/domain`) read these files directly.
Any change to the rules above starts with a change to the vectors. New
cases are added at the end of a file, so existing cases keep their place.

## Versioning

The protocol version is part of the URL (`/v2/`). Adding optional response
members or new entity types is backwards compatible. Changing the meaning of
an existing member, the HLC format or a validation rule needs a new version.

v2 replaced v1 before any release, so the server no longer serves `/v1/`.
It added:

- the `add_wins` policy, set operations and the `patient.tags` field,
- the `base` member of mutations,
- conflict detection for `review_required` fields, and the `base` and
  `conflicts` members of changes; `fields` of a change may now be empty.

Device authentication was also added to v2 before its first release.
