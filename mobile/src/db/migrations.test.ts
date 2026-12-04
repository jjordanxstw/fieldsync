import { ENTITIES, type FieldType } from '../domain/schema';
import { openNodeDatabase } from '../testing/node-database';
import type { SqlDatabase } from './database';
import { migrate, MIGRATIONS, type Migration, schemaVersion } from './migrations';

const columnType: Record<FieldType, string> = {
  string: 'TEXT',
  enum: 'TEXT',
  date: 'TEXT',
  timestamp: 'TEXT',
  ref: 'TEXT',
  string_set: 'TEXT',
  integer: 'INTEGER',
  decimal: 'REAL',
};

interface ColumnInfo {
  name: string;
  type: string;
  notnull: number;
  pk: number;
}

describe('migrate', () => {
  let db: SqlDatabase;

  beforeEach(() => {
    db = openNodeDatabase();
  });

  afterEach(async () => {
    await db.close();
  });

  it('brings a new database to the latest version', async () => {
    expect(await schemaVersion(db)).toBe(0);
    expect(await migrate(db)).toBe(MIGRATIONS.length);
    expect(await schemaVersion(db)).toBe(MIGRATIONS.length);
  });

  it('does nothing when the database is up to date', async () => {
    await migrate(db);
    await db.run("INSERT INTO sync_state (key, value) VALUES ('device_id', 'x')");
    expect(await migrate(db)).toBe(MIGRATIONS.length);
    expect(await db.first('SELECT value FROM sync_state')).toEqual({ value: 'x' });
  });

  it('creates a nullable column with the right type for every schema field', async () => {
    await migrate(db);
    for (const entity of ENTITIES) {
      const columns = await db.all<ColumnInfo>(`PRAGMA table_info(${entity.table})`);
      const byName = new Map(columns.map((c) => [c.name, c]));
      expect(byName.get('id')).toMatchObject({ type: 'TEXT', pk: 1 });
      expect(byName.get('field_hlcs')).toMatchObject({ type: 'TEXT', notnull: 1 });
      for (const field of entity.fields) {
        expect({ table: entity.table, ...byName.get(field.name) }).toMatchObject({
          table: entity.table,
          name: field.name,
          type: columnType[field.type],
          notnull: 0,
        });
      }
      expect(byName.get('item_tags')).toMatchObject({ type: 'TEXT', notnull: 1 });
      // Every column is either a schema field or one of the three system columns.
      expect(columns).toHaveLength(entity.fields.length + 3);
    }
  });

  it('creates strict tables that reject values of the wrong type', async () => {
    await migrate(db);
    await expect(
      db.run("INSERT INTO vitals (id, pulse_bpm) VALUES ('v1', 'fast')"),
    ).rejects.toThrow();
    await db.run("INSERT INTO vitals (id, pulse_bpm) VALUES ('v1', 72)");
    expect(await db.first('SELECT field_hlcs FROM vitals')).toEqual({ field_hlcs: '{}' });
  });

  it('applies only the migrations that are missing', async () => {
    const first: Migration = { version: 1, name: 'a', sql: 'CREATE TABLE a (x INTEGER) STRICT' };
    const second: Migration = { version: 2, name: 'b', sql: 'CREATE TABLE b (x INTEGER) STRICT' };
    expect(await migrate(db, [first])).toBe(1);
    expect(await migrate(db, [first, second])).toBe(2);
    const tables = await db.all<{ name: string }>(
      "SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name",
    );
    expect(tables.map((t) => t.name)).toEqual(['a', 'b']);
  });

  it('rolls back a failing migration completely', async () => {
    const good: Migration = { version: 1, name: 'good', sql: 'CREATE TABLE a (x INTEGER)' };
    const bad: Migration = {
      version: 2,
      name: 'bad',
      sql: 'CREATE TABLE b (x INTEGER); INSERT INTO missing VALUES (1);',
    };
    await expect(migrate(db, [good, bad])).rejects.toThrow(/missing/);
    expect(await schemaVersion(db)).toBe(1);
    expect(await db.first("SELECT name FROM sqlite_master WHERE name = 'b'")).toBeNull();
  });

  it('refuses a database from a newer app version', async () => {
    await db.exec('PRAGMA user_version = 99');
    await expect(migrate(db)).rejects.toThrow(/newer than this app supports/);
  });

  it('refuses migrations with gaps in their versions', async () => {
    const gap: Migration = { version: 2, name: 'gap', sql: 'SELECT 1' };
    await expect(migrate(db, [gap])).rejects.toThrow(/expected 1/);
  });
});
