import { openDatabaseAsync, type SQLiteDatabase } from 'expo-sqlite';

import type { RunResult, SqlDatabase, SqlExecutor, SqlValue } from './database';

function executor(db: SQLiteDatabase): SqlExecutor {
  return {
    async run(sql, params = []) {
      const result = await db.runAsync(sql, [...params]);
      return {
        changes: result.changes,
        lastInsertRowId: result.lastInsertRowId,
      } satisfies RunResult;
    },
    all<T>(sql: string, params: readonly SqlValue[] = []) {
      return db.getAllAsync<T>(sql, [...params]);
    },
    first<T>(sql: string, params: readonly SqlValue[] = []) {
      return db.getFirstAsync<T>(sql, [...params]);
    },
    exec(sql) {
      return db.execAsync(sql);
    },
  };
}

/**
 * Wraps an open expo-sqlite database in the `SqlDatabase` interface.
 *
 * Transactions run on the same connection as everything else, because only
 * that connection knows the encryption key (expo-sqlite's exclusive
 * transactions open a new connection, which would not be keyed). A lock in
 * JavaScript keeps them exclusive instead: while a transaction runs, every
 * other statement on the database waits for it to finish.
 */
export function wrapExpoDatabase(db: SQLiteDatabase): SqlDatabase {
  const direct = executor(db);
  let tail: Promise<unknown> = Promise.resolve();
  const exclusive = <T>(work: () => Promise<T>): Promise<T> => {
    const run = tail.then(work, work);
    tail = run.catch(() => undefined);
    return run;
  };

  return {
    run: (sql, params) => exclusive(() => direct.run(sql, params)),
    all: <T>(sql: string, params?: readonly SqlValue[]) =>
      exclusive(() => direct.all<T>(sql, params)),
    first: <T>(sql: string, params?: readonly SqlValue[]) =>
      exclusive(() => direct.first<T>(sql, params)),
    exec: (sql) => exclusive(() => direct.exec(sql)),
    transaction<T>(task: (tx: SqlExecutor) => Promise<T>): Promise<T> {
      return exclusive(async () => {
        await db.execAsync('BEGIN IMMEDIATE');
        try {
          const result = await task(direct);
          await db.execAsync('COMMIT');
          return result;
        } catch (error) {
          await db.execAsync('ROLLBACK');
          throw error;
        }
      });
    },
    close: () => exclusive(() => db.closeAsync()),
  };
}

/** The app binary was built without SQLCipher, so it cannot encrypt. */
export class EncryptionUnavailableError extends Error {
  constructor() {
    super('this build of the app has no SQLCipher, so the database cannot be encrypted');
    this.name = 'EncryptionUnavailableError';
  }
}

export interface OpenOptions {
  /** File name of the database. */
  name?: string;
  /**
   * 64 hex characters (256 bits). When given, the database is encrypted
   * with SQLCipher using this raw key, and opening fails with
   * `EncryptionUnavailableError` if the binary has no SQLCipher.
   */
  key?: string;
}

/** Opens (or creates) the app database with recommended settings. */
export async function openExpoDatabase(options: OpenOptions = {}): Promise<SqlDatabase> {
  const { name = 'fieldsync.db', key } = options;
  if (key !== undefined && !/^[0-9a-f]{64}$/.test(key)) {
    throw new Error('the database key must be 64 lower-case hex characters');
  }
  const db = await openDatabaseAsync(name);
  if (key !== undefined) {
    // Without SQLCipher, PRAGMA key is silently ignored and the file would
    // be written in plain text, so check for SQLCipher first.
    const cipher = await db.getFirstAsync<{ cipher_version: string }>('PRAGMA cipher_version');
    if (cipher === null) {
      await db.closeAsync();
      throw new EncryptionUnavailableError();
    }
    // A raw 256-bit key: random, so it needs no key derivation.
    await db.execAsync(`PRAGMA key = "x'${key}'"`);
    // Fails with "file is not a database" if the key is wrong.
    await db.getFirstAsync('SELECT count(*) FROM sqlite_master');
  }
  // WAL lets readers continue while a sync transaction writes.
  await db.execAsync('PRAGMA journal_mode = WAL;');
  return wrapExpoDatabase(db);
}
