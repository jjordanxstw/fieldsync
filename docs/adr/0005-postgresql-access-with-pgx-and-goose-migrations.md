# 5. PostgreSQL access with pgx and embedded goose migrations

- Status: Accepted
- Date: 2026-12-04

## Context

Phase 2 stores records, applied mutation IDs and the change log in
PostgreSQL. The server needs a driver, a way to evolve the schema, and
integration tests against a real database. Dependencies should be few,
well maintained and justified.

## Decision

- **Driver: [pgx v5](https://github.com/jackc/pgx)** with its connection
  pool (`pgxpool`). It is the standard PostgreSQL driver for Go, supports
  savepoints, advisory locks and `jsonb`/array types directly, and returns
  structured errors (`pgconn.PgError`) for constraint violations.
- **Queries are hand-written SQL.** Record tables are generated from the
  domain schema only for column lists, using identifiers from that schema,
  never from input.
- **Migrations: [goose v3](https://github.com/pressly/goose)** with SQL files
  embedded in the binary (`server/internal/store/migrations`, `go:embed`).
  The server applies pending migrations at startup through goose's
  `Provider` API. A PostgreSQL session advisory lock serializes concurrent
  migrators, so several instances can start at once.
- **Integration tests** connect to the database in
  `FIELDSYNC_TEST_DATABASE_URL` and skip when it is unset. Each test gets a
  fresh schema (`storetest.New`), so tests are isolated and can run in
  parallel. CI provides PostgreSQL 17 as a service container.

## Alternatives considered

- **golang-migrate.** Popular, but its module pulls in many database drivers
  and cloud SDKs.
- **tern** (by the pgx author). Fits pgx well, but its migration package
  depends on a templating library that this project does not need.
- **A home-made migrator.** About a hundred lines, with no dependency, but
  locking, version bookkeeping and error handling would be ours to get
  right and maintain. goose adds three small modules.
- **An ORM (GORM, ent) or sqlc.** The push transaction is a handful of
  queries whose locking behaviour matters; plain SQL keeps that visible.
- **Testcontainers.** Starts PostgreSQL from the tests themselves, but needs
  Docker access from inside the test process. A plain connection string
  works the same locally and in CI.

## Consequences

- Schema changes are new numbered SQL files; released migrations never
  change.
- `goose` uses `database/sql`, so migrations run through
  `pgx/v5/stdlib` on top of the same pool.
- Running the full test suite locally needs a PostgreSQL server; without
  one, the integration tests are skipped and only unit tests run.
