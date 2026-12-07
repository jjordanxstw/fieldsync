# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Go sync server skeleton: configuration from environment variables,
  `GET /healthz`, graceful shutdown and a distroless container image.
- Expo (React Native, TypeScript) app skeleton with ESLint, Prettier and Jest.
- CI workflows for the server and the mobile app, plus Dependabot.
- README, architecture overview, decision records and contributing guide.
- Sync protocol v1 specification (`docs/sync-protocol.md`) with shared HLC
  and mutation validation test vectors in `testdata/`.
- Server: hybrid logical clock package with a bound on accepted clock drift.
- Server: domain schema (patients, visits, vitals, notes) with per-field
  conflict policies, mutation validation and the field-level
  last-writer-wins rule.
- App: hybrid logical clock, domain schema and types, mutation validation,
  field-level last-writer-wins and UUIDv7 IDs, tested against the same
  shared vectors as the server.
- App: local SQLite database (expo-sqlite) behind a small interface, with
  versioned schema migrations; tests run against `node:sqlite`.
- App: repository layer that writes each record and its outbox mutation in
  one transaction, with a persisted device ID and clock.
- App: patient list and registration form that work offline and show how
  many changes are waiting to sync.
- Server: PostgreSQL storage (pgx) with embedded goose migrations, and
  integration tests that run against PostgreSQL in CI.
- Server: `POST /v1/sync/push`, which applies mutations idempotently in one
  transaction with field-level last-writer-wins, rejects clocks that run too
  far ahead, and serializes pushes so pull cursors never skip a change.
- Server: `GET /v1/sync/pull`, which pages through the change log after a
  cursor.
- App: sync client that pushes the outbox, keeps rejected mutations for
  review and pulls changes page by page, with a "Sync now" button and a
  multi-device convergence simulation in the tests.
- Sync protocol v2 specification: base clocks that let the server detect
  concurrent edits of review-required fields and keep every competing value
  as an open conflict, conflict resolution as an ordinary mutation, and an
  add-wins set policy for the new `patient.tags` field (ADRs 0007 and 0008),
  with shared merge test vectors.
- Server: protocol v2 endpoints (`/v2/sync/push`, `/v2/sync/pull`). Pushes
  detect concurrent edits of review-required fields and keep every
  competing value as an open conflict, store every conflict with the
  mutations that opened and closed it, and merge `patient.tags` as an
  add-wins set. Changes carry the conflicts they changed and the tags their
  removals cancelled.
- App: local writes and pulled changes use the same merge rules as the
  server, the device keeps open conflicts, edits send base clocks and set
  operations, conflicts can be resolved offline, and rejected changes can be
  queued again or discarded.
- App: patients can be edited, including their tags; an edit only sends
  the fields that changed.
- App: a conflict review screen that shows the competing values of each
  open conflict and where they came from, and keeps one value or every item
  of competing sets.
- App: a review screen for changes the server rejected, which can be sent
  again or discarded.
- App: automatic sync every minute while the app is in the foreground, and
  when it returns to the foreground.
- Server: a seeded simulation that runs devices with skewed clocks against
  the real handlers and PostgreSQL over a lossy network, and checks
  convergence and every conflict policy invariant (`docs/simulation.md`).
- k6 load tests (`load/sync.js`) with a smoke profile that runs in CI, and
  example results in `docs/load-testing.md`.
- Device authentication: admin commands create clinics and enrollment
  codes and revoke devices; devices register with a code, keep a device
  secret and use 15-minute HMAC-signed access tokens, which push and pull
  require (ADR 0010). The app asks for the enrollment code and keeps the
  secret in expo-secure-store.
- Server: clinic tenancy. Records, mutations, changes and conflicts belong
  to the clinic of the device's token, with the clinic in every key, and
  pushes are serialized per clinic instead of server-wide (ADR 0011).
- App: the device database is encrypted with SQLCipher and a 256-bit key
  kept in the platform keystore; release builds refuse to run without
  SQLCipher, and development builds without it (Expo Go) warn that data is
  not encrypted (ADR 0012).
- Server: optional OpenTelemetry tracing over OTLP/HTTP
  (`FIELDSYNC_OTEL_ENABLED`), with spans for sync requests, store pushes and
  pulls and the push lock wait, carrying IDs and counts only (ADR 0013).
- Deployment: a Docker Compose stack with the server, PostgreSQL and
  Jaeger (`deploy/`), a deployment guide (`docs/deployment.md`), and a CI
  job that starts it, enrolls a device, runs the k6 smoke profile and
  checks the traces (ADR 0014).
- Server: `GET /readyz`, which answers 503 when the database cannot be
  reached, for load balancers and orchestrators.
- Deployment: `deploy/docker-compose.tls.yml` puts Caddy in front of the
  server for HTTPS with an automatic certificate, publishes the server's
  port on localhost only, and is tested in CI (ADR 0015).
- Server: enrollment and token requests are rate-limited per client address
  (`FIELDSYNC_AUTH_RATE`, `429 rate_limited` with `Retry-After`), with
  `X-Forwarded-For` believed only from `FIELDSYNC_TRUSTED_PROXIES`; the app
  explains a rate-limited enrollment (ADR 0015).
- `load/first-sync.js`, a k6 test of first syncs and sync cycles over slow
  links emulated with toxiproxy, with results for 3G and 2G in
  `docs/load-testing.md`.
- Response compression (gzip or zstd) in the Caddy proxy of the TLS
  deployment: on an emulated 2G link a new device's first sync of 2,000
  patients takes 7.5 seconds instead of 28.8
  ([ADR 0016](docs/adr/0016-compress-responses-at-the-proxy.md)).

### Removed

- The `/v1/` sync endpoints. Protocol v1 was never released.
