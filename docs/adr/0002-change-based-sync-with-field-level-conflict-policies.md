# 2. Change-based sync with field-level conflict policies

- Status: Accepted
- Date: 2026-12-04

## Context

Devices work offline for hours or days and edit the same records. The sync
design must:

- let devices create and edit records with no server contact,
- converge, so that all replicas end up equal,
- never silently drop edits to clinically sensitive fields,
- keep data relational and queryable on both the device (SQLite) and the
  server (PostgreSQL).

## Decision

- Each local write is recorded as a **mutation** in an outbox: entity, record
  ID, changed fields, a UUIDv7 mutation ID and a hybrid logical clock (HLC)
  timestamp.
- **Push:** the server applies mutations idempotently (duplicates are
  detected by mutation ID) and resolves every field with that field's
  **conflict policy**: last writer wins by HLC, add-wins set, append-only, or
  review required.
- **Pull:** every accepted change is appended to a server change log with an
  increasing sequence number. Devices pull the changes after their last
  cursor.
- The server is the single ordering authority. Devices never sync directly
  with each other.

## Alternatives considered

- **Document CRDTs (Automerge, Yjs).** Strong convergence guarantees, but the
  data lives in opaque documents, which makes relational queries and
  server-side validation hard. More machinery than this domain needs.
- **Server-wins snapshot sync.** Simple, but offline edits that lose are
  dropped without anyone noticing, which is not acceptable for clinical
  data.
- **Per-record version vectors.** Detect concurrent edits precisely, but
  conflicts are per record instead of per field, so unrelated edits to the
  same patient would collide.

## Consequences

- Every synced field must declare a conflict policy as part of the domain
  model.
- HLCs tolerate device clock skew, but the server must cap how far into the
  future it accepts a timestamp, so a device with a broken clock cannot win
  every conflict.
- The app needs a conflict review screen for review-required fields.
- The simulation test suite (Phase 4) is the main evidence that the design
  converges.

## Implementation notes

Phase 2 implements this design: the outbox, idempotent push, the change log
with cursors, and HLCs with a server-side drift bound
([sync protocol](../sync-protocol.md)). Every field declares its policy.

Phase 3 (protocol v2) implements the remaining policies: review-required
fields detect concurrent edits with base clocks and keep the competing
values as an open conflict
([ADR 0007](0007-detect-concurrent-edits-with-base-clocks.md)), and the new
`patient.tags` field is an add-wins set
([ADR 0008](0008-add-wins-sets-for-patient-tags.md)).
