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

/** Wraps an open expo-sqlite database in the `SqlDatabase` interface. */
export function wrapExpoDatabase(db: SQLiteDatabase): SqlDatabase {
  return {
    ...executor(db),
    async transaction<T>(task: (tx: SqlExecutor) => Promise<T>): Promise<T> {
      let result: T | undefined;
      // An exclusive transaction runs on its own connection, so queries made
      // elsewhere in the app cannot interleave with it.
      await db.withExclusiveTransactionAsync(async (txn) => {
        result = await task(executor(txn));
      });
      return result as T;
    },
    close() {
      return db.closeAsync();
    },
  };
}

/** Opens (or creates) the app database with recommended settings. */
export async function openExpoDatabase(name = 'fieldsync.db'): Promise<SqlDatabase> {
  const db = await openDatabaseAsync(name);
  // WAL lets readers continue while a sync transaction writes.
  await db.execAsync('PRAGMA journal_mode = WAL;');
  return wrapExpoDatabase(db);
}
