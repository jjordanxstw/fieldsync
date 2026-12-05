# 6. Serialize pushes with a transaction-level advisory lock

- Status: Accepted
- Date: 2026-12-04

## Context

Devices pull the change log by cursor: "every change with a sequence number
greater than N". Sequence numbers are assigned when a row is inserted, but
rows become visible when their transaction commits. If two pushes run at
once, the one that took sequence number 11 can commit before the one that
took 10. A device pulling in between sees 11, saves it as its cursor, and
never receives 10. That change is lost for that device, silently.

Concurrent pushes also race on the same mutation ID or record ID: both can
see "not applied yet" and both try to insert.

## Decision

Every push transaction first takes `pg_advisory_xact_lock` on a fixed key.
The lock is held until the transaction commits or rolls back, so pushes run
one at a time: sequence numbers are assigned and committed in the same
order, and a mutation ID or record ID check cannot race with another push.

Two integration tests guard the decision: one pages through the change log
while several writers push concurrently and fails if a cursor ever passes a
change it has not seen; the other pushes the same mutation concurrently and
fails unless exactly one push applies it. Both fail when the lock is
removed.

## Alternatives considered

- **Pull only up to a safe horizon** (for example using
  `pg_snapshot_xmin` and storing the transaction ID with each change).
  Allows concurrent pushes, but is subtle to get right and harder to test.
- **Assign sequence numbers after commit** with a separate ordering step
  (outbox relay). More moving parts for a problem the lock solves.
- **`SERIALIZABLE` isolation.** Prevents the duplicate races, but not the
  commit-order problem, and needs retry loops.
- **Row locks on a counter row.** Same effect as the advisory lock, with an
  extra table and more contention on one row.

## Consequences

- Push throughput is limited to one push transaction at a time per
  database. A push of 200 mutations is a few hundred small queries, so this
  is acceptable for clinics; the Phase 4 load tests will measure it.
- Pulls are plain reads and do not take the lock.
- If throughput becomes a problem, the safe-horizon approach can replace the
  lock without changing the protocol.
- Since [ADR 0011](0011-clinic-tenancy-in-every-table.md) the lock is per
  clinic (its second key is a hash of the clinic ID), so only pushes of the
  same clinic wait for each other.
