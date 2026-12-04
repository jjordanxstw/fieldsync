/**
 * Open conflicts of review-required fields, as this device last knew them
 * (docs/sync-protocol.md#review-required-fields). The server decides which
 * writes conflict; the device stores the states it pulls and updates them
 * with its own writes.
 */
import type { SqlExecutor } from '../db/database';
import { type EntityName, lookupField } from '../domain/schema';
import type { Candidate } from '../domain/types';

/** An open conflict: the competing values of one field of one record. */
export interface OpenConflict {
  entity: EntityName;
  entityId: string;
  field: string;
  /** The competing values, in HLC order; the last one is the value shown. */
  candidates: Candidate[];
}

interface ConflictRow {
  entity: EntityName;
  entity_id: string;
  field: string;
  candidates: string;
}

function decode(row: ConflictRow): OpenConflict {
  return {
    entity: row.entity,
    entityId: row.entity_id,
    field: row.field,
    candidates: JSON.parse(row.candidates) as Candidate[],
  };
}

/** Reads the open conflicts of one record, by field. */
export async function readConflicts(
  db: SqlExecutor,
  entity: EntityName,
  entityId: string,
): Promise<Record<string, Candidate[]>> {
  const rows = await db.all<ConflictRow>(
    'SELECT entity, entity_id, field, candidates FROM conflicts WHERE entity = ? AND entity_id = ?',
    [entity, entityId],
  );
  const out: Record<string, Candidate[]> = {};
  for (const row of rows) {
    // Field names come from the schema, so they are safe object keys; rows
    // for fields this app version does not know are skipped.
    if (lookupField(entity, row.field) !== undefined) {
      out[row.field] = decode(row).candidates;
    }
  }
  return out;
}

/**
 * Saves changed conflict states: candidates for an open conflict, or an
 * empty list for one that closed.
 */
export async function saveConflicts(
  db: SqlExecutor,
  entity: EntityName,
  entityId: string,
  changed: Record<string, Candidate[]>,
): Promise<void> {
  for (const [field, candidates] of Object.entries(changed)) {
    if (candidates.length === 0) {
      await db.run('DELETE FROM conflicts WHERE entity = ? AND entity_id = ? AND field = ?', [
        entity,
        entityId,
        field,
      ]);
    } else {
      await db.run(
        `INSERT INTO conflicts (entity, entity_id, field, candidates) VALUES (?, ?, ?, ?)
         ON CONFLICT (entity, entity_id, field) DO UPDATE SET candidates = excluded.candidates`,
        [entity, entityId, field, JSON.stringify(candidates)],
      );
    }
  }
}

/** Lists every open conflict, oldest record first. */
export async function listConflicts(db: SqlExecutor): Promise<OpenConflict[]> {
  const rows = await db.all<ConflictRow>(
    'SELECT entity, entity_id, field, candidates FROM conflicts ORDER BY entity_id, field',
  );
  return rows.map(decode);
}

/** Number of open conflicts. */
export async function countConflicts(db: SqlExecutor): Promise<number> {
  const row = await db.first<{ count: number }>('SELECT count(*) AS count FROM conflicts');
  return row?.count ?? 0;
}
