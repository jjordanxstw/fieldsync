# 7. Detect concurrent edits with base clocks

- Status: Proposed
- Date: 2026-12-04

## Context

[ADR 0002](0002-change-based-sync-with-field-level-conflict-policies.md)
gives every field a conflict policy and promises that edits to clinically
sensitive fields (`review_required`, today `patient.allergies`) are never
silently overwritten. Phase 2 resolved them by last-writer-wins.

To flag a conflict, a replica has to know whether a write was made by
someone who had seen the value it replaces. Hybrid logical clocks cannot
answer that: when device B writes after device A, B's HLC is higher whether
or not B ever received A's write. A higher timestamp means "later", not
"aware of".

The solution has to:

- detect concurrent edits per field, so unrelated edits to the same patient
  never collide,
- keep every competing value until a person decides,
- let a person resolve a conflict offline, with the resolution syncing like
  any other edit,
- converge: every replica ends up with the same values and the same open
  conflicts,
- keep the value of the field usable while a conflict is open.

## Decision

- A mutation carries a **base**: for each `review_required` field it sets,
  the HLCs of the writes it replaces. For an ordinary edit, that is the HLC
  of the value the device showed (its `field_hlcs` entry). For a resolution,
  it is the HLC of every competing value.
- Each `review_required` field behaves as a **multi-value register**. Its
  competing values (candidates) are the writes that no later write has
  replaced. A new write replaces the candidates whose HLCs are in its base
  and adds itself. Two or more remaining candidates form an open
  **conflict**; candidates with equal values collapse into one.
- The **value** of the field still follows last-writer-wins. Every HLC in a
  base must be lower than the write's own HLC (a validation rule), so the
  newest candidate is never replaced and the shown value is always the
  newest candidate. Values converge exactly as before; the conflict is
  extra state that says what a person must review.
- **Resolving** a conflict is an ordinary update whose base lists every
  candidate. There is no separate resolve endpoint, and a resolution made
  offline syncs like any other edit. If two people resolve at the same time,
  neither saw the other's resolution, so the conflict stays open with both.
- The **server decides** which writes conflict, because only it sees every
  write in one order. Each change in the change log carries the new state of
  every conflict the mutation opened, changed or closed. Devices adopt those
  states when they pull, and run the rule only on their own writes, so a
  resolution closes the conflict on the device at once.
- A missing base entry counts as an empty list, so a client that sends no
  base gets a conflict whenever the field already had a value. This errs on
  the side of review instead of rejecting the write.
- The server keeps every conflict, open or closed, in a `conflicts` table
  with the mutations that opened and closed it, for auditing.
- These are wire format changes, so the protocol becomes v2 (`/v2/`). v1 was
  never released, so the server does not keep serving it.

## Alternatives considered

- **Version vectors per field.** Precise causality, but every field needs a
  vector with an entry per device, which grows with the number of devices
  and is hard to garbage-collect. The base only names the writes a device
  replaces, which is usually one HLC.
- **A device-wide cursor ("I have pulled up to change N") with each push.**
  Cheaper on the wire, but too coarse: an edit made between two pages of a
  pull, or before the last pull, would be judged against the wrong
  snapshot.
- **Compare old and new values on the server (three-way merge).** The
  server would have to know the value the device started from, which is
  what the base names, only less precisely.
- **Keep the stored value and park the incoming one** instead of following
  last-writer-wins for the shown value. The shown value would then depend on
  arrival order, and devices could only converge by taking the server's
  value for every field.
- **Devices detect conflicts themselves from pulled changes.** Possible
  only with tombstones for replaced writes; without them, replaying a
  device's own earlier writes reopens conflicts that were already closed.
  Taking the server's decision is simpler and cannot diverge.
- **A separate resolve endpoint.** It would not work offline and would need
  its own idempotency and ordering rules. A resolution as a mutation gets
  both for free.

## Consequences

- Mutations and changes grow optional `base` and `conflicts` members, and
  the shared test vectors gain merge scenarios that both implementations
  must pass.
- Clients must send correct bases. A wrong base can only cause extra
  conflicts or close one the user meant to resolve anyway, never lose a
  value without a candidate having been shown.
- Collapsing equal values avoids reviews for identical edits. The price is
  that which candidates remain can depend on the order in which the server
  receives writes, when two of them set the same value. No value is dropped
  unseen either way, and devices adopt the server's decision, so replicas
  still agree. Without equal values the rule is a plain multi-value
  register and independent of order; a property test in
  `server/internal/domain` checks that over random histories.
- A device that edits a field during a sync may briefly show the server's
  older conflict state until its next sync.
- The app needs a review screen that lists open conflicts and writes the
  resolution.
