/** The outbox: mutations made on this device that the server has not acknowledged yet. */
import type { SqlExecutor } from '../db/database';
import type { EntityName } from '../domain/schema';
import type { Base, Mutation, Op } from '../domain/types';
import type { ValidationError } from '../domain/validation';

/** A mutation as stored in the outbox. */
export interface OutboxEntry {
  /** Position in the outbox; mutations are pushed in this order. */
  seq: number;
  mutation: Mutation;
  createdAt: string;
}

interface OutboxRow {
  seq: number;
  mutation_id: string;
  entity: EntityName;
  entity_id: string;
  op: Op;
  hlc: string;
  fields: string;
  base: string | null;
  created_at: string;
}

function encodeBase(mutation: Mutation): string | null {
  return mutation.base === undefined ? null : JSON.stringify(mutation.base);
}

function decodeMutation(row: {
  mutation_id: string;
  entity: EntityName;
  entity_id: string;
  op: Op;
  hlc: string;
  fields: string;
  base: string | null;
}): Mutation {
  return {
    id: row.mutation_id,
    entity: row.entity,
    entity_id: row.entity_id,
    op: row.op,
    hlc: row.hlc,
    fields: JSON.parse(row.fields) as Mutation['fields'],
    ...(row.base === null ? {} : { base: JSON.parse(row.base) as Base }),
  };
}

/** Appends a mutation to the outbox. Call it in the transaction that made the write. */
export async function appendToOutbox(
  db: SqlExecutor,
  mutation: Mutation,
  createdAt: string,
): Promise<void> {
  await db.run(
    `INSERT INTO outbox (mutation_id, entity, entity_id, op, hlc, fields, base, created_at)
     VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
    [
      mutation.id,
      mutation.entity,
      mutation.entity_id,
      mutation.op,
      mutation.hlc,
      JSON.stringify(mutation.fields),
      encodeBase(mutation),
      createdAt,
    ],
  );
}

/** Returns up to `limit` of the oldest outbox entries, oldest first. */
export async function peekOutbox(db: SqlExecutor, limit: number): Promise<OutboxEntry[]> {
  const rows = await db.all<OutboxRow>(
    `SELECT seq, mutation_id, entity, entity_id, op, hlc, fields, base, created_at
     FROM outbox ORDER BY seq LIMIT ?`,
    [limit],
  );
  return rows.map((row) => ({
    seq: row.seq,
    createdAt: row.created_at,
    mutation: decodeMutation(row),
  }));
}

/** Number of mutations waiting to be pushed. */
export async function countOutbox(db: SqlExecutor): Promise<number> {
  const row = await db.first<{ count: number }>('SELECT count(*) AS count FROM outbox');
  return row?.count ?? 0;
}

/** Removes acknowledged mutations from the outbox. */
export async function removeFromOutbox(db: SqlExecutor, seqs: readonly number[]): Promise<void> {
  for (const seq of seqs) {
    await db.run('DELETE FROM outbox WHERE seq = ?', [seq]);
  }
}

/** A mutation the server rejected, kept for review. */
export interface RejectedMutation {
  mutation: Mutation;
  error: ValidationError;
  rejectedAt: string;
}

/** Moves a rejected mutation from the outbox to `rejected_mutations`. */
export async function moveToRejected(
  db: SqlExecutor,
  entry: OutboxEntry,
  error: ValidationError,
  rejectedAt: string,
): Promise<void> {
  const m = entry.mutation;
  await db.run(
    `INSERT OR REPLACE INTO rejected_mutations
       (mutation_id, entity, entity_id, op, hlc, fields, base, error_code, error_field, error_message, rejected_at)
     VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
    [
      m.id,
      m.entity,
      m.entity_id,
      m.op,
      m.hlc,
      JSON.stringify(m.fields),
      encodeBase(m),
      error.code,
      error.field ?? null,
      error.message,
      rejectedAt,
    ],
  );
  await removeFromOutbox(db, [entry.seq]);
}

/** Lists rejected mutations, oldest first. */
export async function listRejected(db: SqlExecutor): Promise<RejectedMutation[]> {
  const rows = await db.all<{
    mutation_id: string;
    entity: EntityName;
    entity_id: string;
    op: Op;
    hlc: string;
    fields: string;
    base: string | null;
    error_code: ValidationError['code'];
    error_field: string | null;
    error_message: string;
    rejected_at: string;
  }>('SELECT * FROM rejected_mutations ORDER BY rejected_at, mutation_id');
  return rows.map((row) => ({
    mutation: decodeMutation(row),
    error: {
      code: row.error_code,
      message: row.error_message,
      ...(row.error_field === null ? {} : { field: row.error_field }),
    },
    rejectedAt: row.rejected_at,
  }));
}

/** Number of rejected mutations waiting for review. */
export async function countRejected(db: SqlExecutor): Promise<number> {
  const row = await db.first<{ count: number }>('SELECT count(*) AS count FROM rejected_mutations');
  return row?.count ?? 0;
}

/**
 * Moves a rejected mutation back to the end of the outbox, unchanged, so the
 * next sync pushes it again. Useful when the rejection depended on the
 * server's state (`not_found`, `invalid_reference`). Returns `false` if there
 * is no such rejected mutation.
 */
export async function requeueRejected(
  db: SqlExecutor,
  mutationId: string,
  createdAt: string,
): Promise<boolean> {
  const [entry] = (await listRejected(db)).filter((r) => r.mutation.id === mutationId);
  if (entry === undefined) {
    return false;
  }
  await db.run('DELETE FROM rejected_mutations WHERE mutation_id = ?', [mutationId]);
  await appendToOutbox(db, entry.mutation, createdAt);
  return true;
}

/** Forgets a rejected mutation. Returns `false` if there is no such mutation. */
export async function discardRejected(db: SqlExecutor, mutationId: string): Promise<boolean> {
  const result = await db.run('DELETE FROM rejected_mutations WHERE mutation_id = ?', [mutationId]);
  return result.changes > 0;
}
