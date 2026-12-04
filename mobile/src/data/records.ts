/**
 * Generic storage of synced records. Every entity table has one column per
 * schema field plus `field_hlcs`, the HLC of the write that last set each
 * field. Local writes and pulled changes both go through `applyFields`, so
 * every replica applies the same last-writer-wins rule.
 *
 * Table and column names in the SQL below come from the schema, never from
 * input, and the schema tests check that they are plain identifiers.
 */
import type { SqlExecutor, SqlValue } from '../db/database';
import { applyLww, type FieldClocks } from '../domain/lww';
import { entity as entityDef, type EntityName, type FieldDef } from '../domain/schema';
import type { EntityRecord, FieldValue } from '../domain/types';

/** Converts a field value to its column value. */
export function encodeColumn(field: FieldDef, value: FieldValue): SqlValue {
  if (value === null) {
    return null;
  }
  return field.type === 'string_set' ? JSON.stringify(value) : (value as SqlValue);
}

/** Converts a column value back to a field value. */
export function decodeColumn(field: FieldDef, value: SqlValue): FieldValue {
  if (value === null) {
    // An add-wins set is never null: without items it is empty.
    return field.policy === 'add_wins' ? [] : null;
  }
  return field.type === 'string_set' ? (JSON.parse(String(value)) as string[]) : value;
}

type Row = Record<string, SqlValue>;

function decodeRow<E extends EntityName>(name: E, row: Row): EntityRecord<E> {
  const record: Record<string, FieldValue> = { id: row.id };
  for (const field of entityDef(name).fields) {
    record[field.name] = decodeColumn(field, row[field.name] ?? null);
  }
  return record as unknown as EntityRecord<E>;
}

function columnList(name: EntityName): string {
  return ['id', ...entityDef(name).fields.map((f) => f.name)].join(', ');
}

/** Reads one record, or `null` if it does not exist. */
export async function readRecord<E extends EntityName>(
  db: SqlExecutor,
  name: E,
  id: string,
): Promise<EntityRecord<E> | null> {
  const def = entityDef(name);
  const row = await db.first<Row>(`SELECT ${columnList(name)} FROM ${def.table} WHERE id = ?`, [
    id,
  ]);
  return row === null ? null : decodeRow(name, row);
}

export interface ListOptions {
  /** Only records whose fields equal these values. */
  where?: Record<string, string>;
  /** Fields to sort by, ascending. Defaults to the ID, which follows creation time. */
  orderBy?: readonly string[];
}

/** Lists records of an entity. Field names in `options` must exist on it. */
export async function listRecords<E extends EntityName>(
  db: SqlExecutor,
  name: E,
  options: ListOptions = {},
): Promise<EntityRecord<E>[]> {
  const def = entityDef(name);
  const known = new Set(['id', ...def.fields.map((f) => f.name)]);
  const check = (field: string) => {
    if (!known.has(field)) {
      throw new Error(`${name} has no field ${field}`);
    }
    return field;
  };
  const where = Object.entries(options.where ?? {});
  const whereSql =
    where.length === 0 ? '' : ` WHERE ${where.map(([f]) => `${check(f)} = ?`).join(' AND ')}`;
  const orderSql = (options.orderBy ?? ['id']).map(check).join(', ');
  const rows = await db.all<Row>(
    `SELECT ${columnList(name)} FROM ${def.table}${whereSql} ORDER BY ${orderSql}`,
    where.map(([, value]) => value),
  );
  return rows.map((row) => decodeRow(name, row));
}

/**
 * Applies a write with timestamp `hlc` to a record with field-level
 * last-writer-wins, creating the record if it does not exist. Fields that are
 * not in the schema are ignored. Returns the fields that won.
 */
export async function applyFields(
  db: SqlExecutor,
  name: EntityName,
  id: string,
  fields: Record<string, FieldValue>,
  hlc: string,
): Promise<Record<string, FieldValue>> {
  const def = entityDef(name);
  const known: Record<string, FieldValue> = {};
  for (const field of def.fields) {
    if (Object.hasOwn(fields, field.name)) {
      known[field.name] = fields[field.name];
    }
  }

  const row = await db.first<{ field_hlcs: string }>(
    `SELECT field_hlcs FROM ${def.table} WHERE id = ?`,
    [id],
  );
  const clocks = (row === null ? {} : JSON.parse(row.field_hlcs)) as FieldClocks;
  const won = applyLww(clocks, known, hlc);
  const names = def.fields.map((f) => f.name).filter((n) => Object.hasOwn(won, n));
  if (names.length === 0) {
    return won;
  }
  const values = names.map((n) =>
    encodeColumn(
      def.fields.find((f) => f.name === n)!,
      won[n],
    ),
  );

  if (row === null) {
    const placeholders = names.map(() => '?').join(', ');
    await db.run(
      `INSERT INTO ${def.table} (id, ${names.join(', ')}, field_hlcs) VALUES (?, ${placeholders}, ?)`,
      [id, ...values, JSON.stringify(clocks)],
    );
  } else {
    const assignments = names.map((n) => `${n} = ?`).join(', ');
    await db.run(`UPDATE ${def.table} SET ${assignments}, field_hlcs = ? WHERE id = ?`, [
      ...values,
      JSON.stringify(clocks),
      id,
    ]);
  }
  return won;
}
