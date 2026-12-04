/**
 * `SqlDatabase` backed by Node's built-in `node:sqlite`, for tests only. It
 * gives Jest a real SQLite engine with the same transaction semantics as the
 * app's expo-sqlite adapter: one exclusive transaction at a time, and other
 * work waits for it.
 */
import { DatabaseSync, type SQLInputValue } from 'node:sqlite';

import type { RunResult, SqlDatabase, SqlExecutor, SqlValue } from '../db/database';

function executor(db: DatabaseSync): SqlExecutor {
  const bind = (params: readonly SqlValue[]) => params as SQLInputValue[];
  return {
    async run(sql, params = []) {
      const result = db.prepare(sql).run(...bind(params));
      return {
        changes: Number(result.changes),
        lastInsertRowId: Number(result.lastInsertRowid),
      } satisfies RunResult;
    },
    async all<T>(sql: string, params: readonly SqlValue[] = []) {
      return db.prepare(sql).all(...bind(params)) as T[];
    },
    async first<T>(sql: string, params: readonly SqlValue[] = []) {
      return (db.prepare(sql).get(...bind(params)) ?? null) as T | null;
    },
    async exec(sql) {
      db.exec(sql);
    },
  };
}

/** Opens an in-memory database (or a file, if `path` is given). */
export function openNodeDatabase(path = ':memory:'): SqlDatabase {
  const db = new DatabaseSync(path);
  const inner = executor(db);
  // Serializes access: a transaction holds the lock until it commits or
  // rolls back, and plain statements wait for it.
  let lock: Promise<unknown> = Promise.resolve();
  const exclusive = <T>(work: () => Promise<T>): Promise<T> => {
    const result = lock.then(work);
    lock = result.catch(() => undefined);
    return result;
  };

  return {
    run: (sql, params) => exclusive(() => inner.run(sql, params)),
    all: <T>(sql: string, params?: readonly SqlValue[]) =>
      exclusive(() => inner.all<T>(sql, params)),
    first: <T>(sql: string, params?: readonly SqlValue[]) =>
      exclusive(() => inner.first<T>(sql, params)),
    exec: (sql) => exclusive(() => inner.exec(sql)),
    transaction: <T>(task: (tx: SqlExecutor) => Promise<T>) =>
      exclusive(async () => {
        db.exec('BEGIN IMMEDIATE');
        try {
          const result = await task(inner);
          db.exec('COMMIT');
          return result;
        } catch (error) {
          db.exec('ROLLBACK');
          throw error;
        }
      }),
    close: () => exclusive(async () => db.close()),
  };
}
