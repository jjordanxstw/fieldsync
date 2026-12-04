/** The outbox: mutations made on this device that the server has not acknowledged yet. */
import type { SqlExecutor } from '../db/database';
import type { EntityName } from '../domain/schema';
import type { Mutation, Op } from '../domain/types';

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
  created_at: string;
}

/** Appends a mutation to the outbox. Call it in the transaction that made the write. */
export async function appendToOutbox(
  db: SqlExecutor,
  mutation: Mutation,
  createdAt: string,
): Promise<void> {
  await db.run(
    `INSERT INTO outbox (mutation_id, entity, entity_id, op, hlc, fields, created_at)
     VALUES (?, ?, ?, ?, ?, ?, ?)`,
    [
      mutation.id,
      mutation.entity,
      mutation.entity_id,
      mutation.op,
      mutation.hlc,
      JSON.stringify(mutation.fields),
      createdAt,
    ],
  );
}

/** Returns up to `limit` of the oldest outbox entries, oldest first. */
export async function peekOutbox(db: SqlExecutor, limit: number): Promise<OutboxEntry[]> {
  const rows = await db.all<OutboxRow>(
    `SELECT seq, mutation_id, entity, entity_id, op, hlc, fields, created_at
     FROM outbox ORDER BY seq LIMIT ?`,
    [limit],
  );
  return rows.map((row) => ({
    seq: row.seq,
    createdAt: row.created_at,
    mutation: {
      id: row.mutation_id,
      entity: row.entity,
      entity_id: row.entity_id,
      op: row.op,
      hlc: row.hlc,
      fields: JSON.parse(row.fields) as Mutation['fields'],
    },
  }));
}

/** Number of mutations waiting to be pushed. */
export async function countOutbox(db: SqlExecutor): Promise<number> {
  const row = await db.first<{ count: number }>('SELECT count(*) AS count FROM outbox');
  return row?.count ?? 0;
}
