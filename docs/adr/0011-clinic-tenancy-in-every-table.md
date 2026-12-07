# 11. Clinic tenancy in every table

- Status: Accepted
- Date: 2026-12-05

## Context

One server should serve several clinics (mobile units run by different
organizations, or by one organization in different districts) without any
clinic seeing, changing or even detecting another clinic's patients. Device
authentication ([ADR 0010](0010-device-authentication-with-enrollment-codes.md))
already ties every request to a device and its clinic. The data itself was
not yet scoped.

Isolation has to hold for every path, including the edge cases: a create
with a record ID that another clinic uses, a retried mutation whose ID
another clinic used, a reference to another clinic's patient, conflicts,
and pull cursors.

## Decision

- Every synced table (`patients`, `visits`, `vitals`, `notes`) and every
  sync bookkeeping table (`mutations`, `changes`, `conflicts`) has a
  `clinic_id` column that references `clinics`.
- Keys include the clinic: the primary keys of records and mutations are
  `(clinic_id, id)`, references between records are composite foreign keys
  (`(clinic_id, patient_id)` references `patients (clinic_id, id)`), and the
  open-conflict index includes the clinic. The same UUID in two clinics is
  two unrelated rows, so nothing one clinic sends can collide with, reveal
  or overwrite another clinic's data.
- The clinic comes only from the access token, never from the request body.
  The store takes the clinic as an explicit argument of `Push` and `Pull`,
  and every query filters on it.
- Pull reads one clinic's change log with an index on `(clinic_id, seq)`.
  Sequence numbers stay global; a clinic's cursor simply skips other
  clinics' numbers.
- The push lock of [ADR 0006](0006-serialize-pushes-with-an-advisory-lock.md)
  becomes per clinic: `pg_advisory_xact_lock(space, hashtext(clinic_id))`.
  Pushes of one clinic still commit in sequence order, so its cursors never
  skip a change; different clinics push in parallel.
- Rows written before tenancy move to a clinic created by the migration.
  The migration cannot be reversed.

## Alternatives considered

- **A schema or database per clinic.** Strong isolation and easy per-clinic
  backups, but migrations, connection pools and monitoring multiply with the
  number of clinics, and cross-clinic operations (an operator's report)
  become hard.
- **PostgreSQL row-level security.** A good second line of defence, but it
  needs a session variable per transaction and a non-owner database role,
  and it hides mistakes in queries instead of making them fail loudly in
  tests. It can be added later on top of these keys.
- **A `clinic_id` column without changing the keys.** Simpler, but a
  mutation ID or record ID that collides across clinics would make one
  clinic's write a "duplicate" or "already exists" in another, which both
  leaks information and drops data.

## Consequences

- Every query in the store has to name the clinic; integration tests and the
  simulation run two clinics side by side and check that neither sees the
  other.
- Push throughput scales with the number of clinics instead of being one
  lock for the whole server.
- Devices and their data cannot move between clinics; that would need an
  explicit export and import.
