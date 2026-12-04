/**
 * A minimal async SQLite interface. The app implements it with expo-sqlite
 * (`openExpoDatabase`), and the tests implement it with Node's built-in
 * `node:sqlite`, so the storage and sync logic runs against a real SQLite
 * engine in Jest without native modules.
 */

/** Values that can be bound to statement parameters or read from columns. */
export type SqlValue = string | number | null;

export interface RunResult {
  /** Number of rows inserted, updated or deleted. */
  changes: number;
  /** Row ID of the last inserted row. */
  lastInsertRowId: number;
}

/** Runs statements. Parameters are positional (`?`). */
export interface SqlExecutor {
  /** Runs one statement that returns no rows. */
  run(sql: string, params?: readonly SqlValue[]): Promise<RunResult>;
  /** Runs one query and returns every row. */
  all<T>(sql: string, params?: readonly SqlValue[]): Promise<T[]>;
  /** Runs one query and returns its first row, or `null`. */
  first<T>(sql: string, params?: readonly SqlValue[]): Promise<T | null>;
  /** Runs one or more statements without parameters. */
  exec(sql: string): Promise<void>;
}

export interface SqlDatabase extends SqlExecutor {
  /**
   * Runs `task` in an exclusive transaction. Other work on the database waits
   * until it finishes. The transaction commits when `task` resolves and rolls
   * back when it rejects; the result or error is passed through. Inside
   * `task`, use only `tx`: the database itself is locked until it finishes.
   */
  transaction<T>(task: (tx: SqlExecutor) => Promise<T>): Promise<T>;
  /** Closes the database. */
  close(): Promise<void>;
}
