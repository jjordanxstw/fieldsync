/**
 * Generic storage of synced records. Every entity table has one column per
 * schema field, plus `field_hlcs` (the HLC of the write that last set each
 * field) and `item_tags` (the addition tags of add-wins sets). Open conflicts
 * live in the `conflicts` table. Local writes and pulled changes both go
 * through the merge functions of `domain/merge`, so every replica applies the
 * same rules (docs/sync-protocol.md#merging-writes).
 *
 * Table and column names in the SQL below come from the schema, never from
 * input, and the schema tests check that they are plain identifiers.
 */
import type { SqlExecutor, SqlValue } from '../db/database';
import {
  applyChange,
  applyWrite,
  type Effect,
  emptyState,
  type ItemTags,
  type RecordState,
  type Write,
} from '../domain/merge';
import { entity as entityDef, type EntityName, type FieldDef } from '../domain/schema';
import type { Change, EntityRecord, FieldValue } from '../domain/types';
import { readConflicts, saveConflicts } from './conflicts';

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

/** Encodes item tags as stored in `item_tags`. */
function encodeItemTags(itemTags: Record<string, ItemTags>): string {
  return JSON.stringify(
    Object.fromEntries(
      Object.entries(itemTags).map(([field, tags]) => [field, Object.fromEntries(tags)]),
    ),
  );
}

/** Decodes `item_tags`. Items are user input, so they become `Map` keys. */
function decodeItemTags(json: string): Record<string, ItemTags> {
  const parsed = JSON.parse(json) as Record<string, Record<string, string[]>>;
  return Object.fromEntries(
    Object.entries(parsed).map(([field, items]) => [field, new Map(Object.entries(items))]),
  );
}

/**
 * Reads what merging a write into a record needs: its values, field clocks,
 * item tags and open conflicts. Returns `null` if the record does not exist.
 */
export async function readState(
  db: SqlExecutor,
  name: EntityName,
  id: string,
): Promise<RecordState | null> {
  const def = entityDef(name);
  const row = await db.first<Row>(
    `SELECT ${columnList(name)}, field_hlcs, item_tags FROM ${def.table} WHERE id = ?`,
    [id],
  );
  if (row === null) {
    return null;
  }
  const values: Record<string, FieldValue> = {};
  for (const field of def.fields) {
    values[field.name] = decodeColumn(field, row[field.name] ?? null);
  }
  return {
    values,
    clocks: JSON.parse(String(row.field_hlcs)) as Record<string, string>,
    itemTags: decodeItemTags(String(row.item_tags)),
    conflicts: await readConflicts(db, name, id),
  };
}

/**
 * Saves the fields an effect changed, with the record's clocks and item
 * tags, and the conflicts it changed.
 */
async function saveEffect(
  db: SqlExecutor,
  name: EntityName,
  id: string,
  state: RecordState,
  effect: Effect,
  exists: boolean,
): Promise<void> {
  const def = entityDef(name);
  const changed = def.fields.filter((f) => Object.hasOwn(effect.fields, f.name));
  if (changed.length > 0) {
    const names = changed.map((f) => f.name);
    const values: SqlValue[] = changed.map((f) => encodeColumn(f, state.values[f.name] ?? null));
    const system = [JSON.stringify(state.clocks), encodeItemTags(state.itemTags)];
    if (exists) {
      const assignments = names.map((n) => `${n} = ?`).join(', ');
      await db.run(
        `UPDATE ${def.table} SET ${assignments}, field_hlcs = ?, item_tags = ? WHERE id = ?`,
        [...values, ...system, id],
      );
    } else {
      const placeholders = names.map(() => '?').join(', ');
      await db.run(
        `INSERT INTO ${def.table} (id, ${names.join(', ')}, field_hlcs, item_tags)
         VALUES (?, ${placeholders}, ?, ?)`,
        [id, ...values, ...system],
      );
    }
  }
  await saveConflicts(db, name, id, effect.conflicts);
}

/**
 * Merges a local write into a record with each field's conflict policy,
 * creating the record if it does not exist, and returns what changed.
 * Fields that are not in the schema are ignored.
 */
export async function applyWriteToRecord(
  db: SqlExecutor,
  name: EntityName,
  id: string,
  write: Write,
): Promise<Effect> {
  const current = await readState(db, name, id);
  const state = current ?? emptyState();
  const effect = applyWrite(entityDef(name), state, write);
  await saveEffect(db, name, id, state, effect, current !== null);
  return effect;
}

/**
 * Applies a pulled change to its record (docs/sync-protocol.md#applying-changes),
 * creating the record if it does not exist, and returns what changed.
 */
export async function applyChangeToRecord(db: SqlExecutor, change: Change): Promise<Effect> {
  const current = await readState(db, change.entity, change.entity_id);
  const state = current ?? emptyState();
  const effect = applyChange(entityDef(change.entity), state, change);
  await saveEffect(db, change.entity, change.entity_id, state, effect, current !== null);
  return effect;
}
