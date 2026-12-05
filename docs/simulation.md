# Simulation tests

The simulation is the main evidence that fieldsync converges. It lives in
[`server/internal/sim`](../server/internal/sim) and runs with the server's
integration tests, against the real HTTP handlers and PostgreSQL.

## What a run does

Each run is driven by one seed, so it is fully reproducible.

1. Two clinics share one server, with three simulated devices each. The
   clinics deliberately use the same record and mutation IDs, so any leak
   or collision between them breaks the checks. Devices start with skewed
   clocks: from two minutes behind
   to four minutes ahead of the server, inside the server's five-minute
   drift bound. Each enrolls with an enrollment code. Access tokens last two
   simulated minutes, so devices renew them during the run.
2. For a number of steps (250 by default), a random device either edits or
   syncs. Edits create patients and change last-writer-wins fields
   (`given_name`, `village`), the review-required `allergies` field and the
   add-wins `tags` set. A device that sees an open conflict sometimes
   resolves it, keeping one candidate or every item of all of them. Simulated
   time moves forward by up to three seconds per step.
3. Devices behave like the app: local writes are merged with the shared
   domain rules and queued with base clocks and set operations; sync pushes
   the outbox in batches of five and pulls pages of seven, applying changes
   with the client rule (docs/sync-protocol.md#applying-changes).
4. The network between devices and the server drops 15% of requests before
   the server sees them and 15% of responses after the server applied
   them, and delivers 10% of pushes twice, like a client retrying after a
   timeout. A device that loses a message stops and retries at its next
   sync.
5. Finally every device syncs twice over a reliable network.

## What it checks

- **No rejections and empty outboxes:** every mutation a device made was
  valid and is eventually acknowledged.
- **Convergence:** within each clinic, every device holds exactly the same
  records, field clocks, item tags and open conflicts as a fresh observer
  that pulls the whole change log.
- **Isolation:** every check below runs per clinic, against that clinic's
  writes only.
- **Persistence:** replaying the mutations through the domain merge
  function, in the order the server applied them, gives the same state, and
  so do the `patients` and `conflicts` tables.
- **Policy invariants**, checked against the accepted writes themselves
  rather than the merge code:
  - last-writer-wins: every field holds the value of its newest write;
  - review required: every candidate is an accepted write, candidates are
    in HLC order with distinct values, the newest write is the last
    candidate, and every write to the field is accounted for: shown, a
    candidate, replaced by a writer whose base named it, or collapsed into
    an equal, newer value that is itself accounted for. No clinical edit
    disappears without someone having seen it;
  - add-wins: an item is in the set while one of its additions has not been
    cancelled by a removal whose base named it, and the stored tags match.
- **Coverage guard:** across the runs, requests and responses were lost,
  pushes were duplicated, tokens expired and were renewed, conflicts
  appeared and were resolved.

Temporarily breaking the store (for example not saving the new candidates
of an open conflict) or the merge rules (letting a removal cancel tags it
never saw) makes the simulation fail with the first record that differs.

## Running it

The simulation needs PostgreSQL, like the other integration tests:

```bash
cd server
export FIELDSYNC_TEST_DATABASE_URL="postgres://fieldsync:fieldsync@localhost:5432/fieldsync_test?sslmode=disable"
go test -run TestSimulation -v ./internal/sim
```

| Variable | Default | Meaning |
|---|---|---|
| `FIELDSYNC_SIM_RUNS` | 6 (20 in CI) | Run seeds 1 to N |
| `FIELDSYNC_SIM_SEED` | | Run only this seed |
| `FIELDSYNC_SIM_STEPS` | 250 | Steps per run |

A failing run prints the command that reproduces it, for example:

```text
reproduce with: cd server && FIELDSYNC_SIM_SEED=17 FIELDSYNC_SIM_STEPS=250 go test -count=1 -run 'TestSimulation' ./internal/sim
```

A longer soak, such as `FIELDSYNC_SIM_RUNS=60 FIELDSYNC_SIM_STEPS=600`
(about 32,000 requests), takes under a minute on a laptop.

## Limits

- Devices run one at a time, so the order of requests is deterministic.
  Concurrent pushes are covered separately by the store's integration
  tests (ADR 0006).
- The simulation edits patients only, which have one field of every
  policy. Visits, vitals and notes use last-writer-wins and immutable
  fields, which the unit and integration tests cover.
- The app also has an in-memory simulation in Jest
  (`mobile/src/sync/convergence.test.ts`) that runs the TypeScript sync
  client against a fake server.
