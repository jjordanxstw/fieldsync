# 4. SQLite behind a small interface, tested with node:sqlite

- Status: Accepted
- Date: 2026-12-04

## Context

The app's storage and sync logic (repositories, the outbox, applying pulled
changes) is where most of the risk is, so it needs thorough automated tests.
expo-sqlite is a native module: it does not run in Jest, and mocking it would
test the mocks rather than the SQL. The tests should run real SQL, with real
transactions, on every CI run and without a device or emulator.

## Decision

- The app talks to SQLite only through a small async interface,
  `SqlDatabase` in `mobile/src/db/database.ts`: `run`, `all`, `first`,
  `exec`, and `transaction`, which runs a task in an exclusive transaction.
- In the app, `openExpoDatabase` implements it with expo-sqlite, using
  `withExclusiveTransactionAsync` so no other query can interleave with a
  transaction, and WAL journaling.
- In tests, `openNodeDatabase` implements it with Node's built-in
  `node:sqlite` module (Node 22.5 and later, so no extra dependency), with
  the same exclusive-transaction behaviour.
- Schema changes are numbered migrations in `mobile/src/db/migrations.ts`.
  `PRAGMA user_version` records the applied version, and each migration
  runs in one transaction together with its version bump. Tables are
  `STRICT`, so SQLite rejects values of the wrong type.

## Alternatives considered

- **Mock expo-sqlite in Jest.** Fast, but the SQL would never run in tests.
- **sql.js or better-sqlite3 as test dependencies.** Both work, but sql.js
  adds a WebAssembly build and better-sqlite3 a native build step, while
  `node:sqlite` ships with the Node version the project already uses.
- **An ORM or query builder (Drizzle, Kysely).** Gives typed queries, but
  adds a dependency and a second abstraction layer for a schema of four
  tables. Generated SQL would also make the migration history harder to
  review.
- **On-device tests (Detox, Maestro).** Valuable later for the UI, but too
  slow and heavy for testing storage logic on every change.

## Consequences

- Storage and sync code must use only the `SqlDatabase` interface, never
  expo-sqlite directly. This keeps it framework-free and fast to test.
- Small differences between the SQLite versions bundled by Expo and by Node
  are possible. The schema avoids very new SQLite features for that reason.
- `@types/node` is a development dependency, so Node globals are visible to
  the type checker in app code too; code review has to catch accidental use
  of Node-only APIs outside tests.
