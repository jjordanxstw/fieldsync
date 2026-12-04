/**
 * Local schema migrations. The database's `PRAGMA user_version` records the
 * last migration applied. Each migration runs in its own transaction together
 * with the version bump, so a crash never leaves a half-applied migration.
 *
 * A migration that has been released must never change; add a new one
 * instead.
 */
import type { SqlDatabase } from './database';

export interface Migration {
  /** Consecutive version numbers, starting at 1. */
  readonly version: number;
  readonly name: string;
  readonly sql: string;
}

/**
 * Record tables have a nullable column per synced field, plus `field_hlcs`:
 * a JSON object mapping each field to the HLC of the write that set it.
 * Columns are nullable and there are no foreign keys, because replicas apply
 * changes field by field (docs/sync-protocol.md#applying-fields); the server
 * enforces required fields and references.
 */
const initialSchema = `
CREATE TABLE patients (
  id            TEXT PRIMARY KEY NOT NULL,
  given_name    TEXT,
  family_name   TEXT,
  sex           TEXT,
  date_of_birth TEXT,
  phone         TEXT,
  village       TEXT,
  allergies     TEXT, -- JSON array of strings
  field_hlcs    TEXT NOT NULL DEFAULT '{}'
) STRICT;
CREATE INDEX patients_by_name ON patients (family_name, given_name);

CREATE TABLE visits (
  id         TEXT PRIMARY KEY NOT NULL,
  patient_id TEXT,
  visited_at TEXT,
  location   TEXT,
  reason     TEXT,
  field_hlcs TEXT NOT NULL DEFAULT '{}'
) STRICT;
CREATE INDEX visits_by_patient ON visits (patient_id, visited_at);

CREATE TABLE vitals (
  id             TEXT PRIMARY KEY NOT NULL,
  visit_id       TEXT,
  recorded_at    TEXT,
  systolic_mmhg  INTEGER,
  diastolic_mmhg INTEGER,
  pulse_bpm      INTEGER,
  temperature_c  REAL,
  weight_kg      REAL,
  field_hlcs     TEXT NOT NULL DEFAULT '{}'
) STRICT;
CREATE INDEX vitals_by_visit ON vitals (visit_id, recorded_at);

CREATE TABLE notes (
  id         TEXT PRIMARY KEY NOT NULL,
  visit_id   TEXT,
  author     TEXT,
  body       TEXT,
  written_at TEXT,
  field_hlcs TEXT NOT NULL DEFAULT '{}'
) STRICT;
CREATE INDEX notes_by_visit ON notes (visit_id, written_at);

-- Mutations waiting to be pushed, in the order they were made.
CREATE TABLE outbox (
  seq         INTEGER PRIMARY KEY AUTOINCREMENT,
  mutation_id TEXT NOT NULL UNIQUE,
  entity      TEXT NOT NULL,
  entity_id   TEXT NOT NULL,
  op          TEXT NOT NULL CHECK (op IN ('create', 'update')),
  hlc         TEXT NOT NULL,
  fields      TEXT NOT NULL, -- JSON object
  created_at  TEXT NOT NULL
) STRICT;

-- Device identity, clock state and sync cursor.
CREATE TABLE sync_state (
  key   TEXT PRIMARY KEY NOT NULL,
  value TEXT NOT NULL
) STRICT;
`;

/**
 * Mutations the server rejected. They leave the outbox so later mutations can
 * sync, and wait here for a person to review them.
 */
const rejectedMutations = `
CREATE TABLE rejected_mutations (
  mutation_id   TEXT PRIMARY KEY NOT NULL,
  entity        TEXT NOT NULL,
  entity_id     TEXT NOT NULL,
  op            TEXT NOT NULL,
  hlc           TEXT NOT NULL,
  fields        TEXT NOT NULL, -- JSON object
  error_code    TEXT NOT NULL,
  error_field   TEXT,
  error_message TEXT NOT NULL,
  rejected_at   TEXT NOT NULL
) STRICT;
`;

/**
 * Protocol v2 (docs/sync-protocol.md#merging-writes): the add-wins
 * `patient.tags` set, the addition tags of every add-wins item
 * (`item_tags`: a JSON object mapping each field to an object of item to
 * HLCs), the base clocks of queued and rejected mutations, and the open
 * conflicts of review-required fields.
 */
const conflictPolicies = `
ALTER TABLE outbox ADD COLUMN base TEXT; -- JSON object, or NULL
ALTER TABLE rejected_mutations ADD COLUMN base TEXT; -- JSON object, or NULL
ALTER TABLE patients ADD COLUMN tags TEXT; -- JSON array of strings
ALTER TABLE patients ADD COLUMN item_tags TEXT NOT NULL DEFAULT '{}';
ALTER TABLE visits ADD COLUMN item_tags TEXT NOT NULL DEFAULT '{}';
ALTER TABLE vitals ADD COLUMN item_tags TEXT NOT NULL DEFAULT '{}';
ALTER TABLE notes ADD COLUMN item_tags TEXT NOT NULL DEFAULT '{}';

-- Open conflicts of review-required fields, as this device last knew them.
CREATE TABLE conflicts (
  entity     TEXT NOT NULL,
  entity_id  TEXT NOT NULL,
  field      TEXT NOT NULL,
  candidates TEXT NOT NULL, -- JSON array of {hlc, value}, in HLC order
  PRIMARY KEY (entity, entity_id, field)
) STRICT;
`;

/** Every migration, in order. */
export const MIGRATIONS: readonly Migration[] = [
  { version: 1, name: 'records, outbox and sync state', sql: initialSchema },
  { version: 2, name: 'rejected mutations', sql: rejectedMutations },
  { version: 3, name: 'conflict policies', sql: conflictPolicies },
];

/** Returns the database's current schema version. */
export async function schemaVersion(db: SqlDatabase): Promise<number> {
  const row = await db.first<{ user_version: number }>('PRAGMA user_version');
  return row?.user_version ?? 0;
}

/**
 * Applies every migration newer than the database's version and returns the
 * new version. Throws if the database was written by a newer app version.
 */
export async function migrate(
  db: SqlDatabase,
  migrations: readonly Migration[] = MIGRATIONS,
): Promise<number> {
  migrations.forEach((m, i) => {
    if (m.version !== i + 1) {
      throw new Error(`migration ${m.name} has version ${m.version}, expected ${i + 1}`);
    }
  });
  const latest = migrations.length;
  let current = await schemaVersion(db);
  if (current > latest) {
    throw new Error(
      `database schema version ${current} is newer than this app supports (${latest})`,
    );
  }
  for (const migration of migrations.slice(current)) {
    await db.transaction(async (tx) => {
      await tx.exec(migration.sql);
      // PRAGMA does not accept bound parameters; the version is an integer.
      await tx.exec(`PRAGMA user_version = ${migration.version}`);
    });
    current = migration.version;
  }
  return current;
}
