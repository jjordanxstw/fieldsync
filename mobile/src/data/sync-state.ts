import type { SqlExecutor } from '../db/database';

/** Keys of the `sync_state` table. */
export type SyncStateKey = 'device_id' | 'hlc_last' | 'pull_cursor';

/** Reads a value from `sync_state`, or `null` if it is not set. */
export async function getSyncState(db: SqlExecutor, key: SyncStateKey): Promise<string | null> {
  const row = await db.first<{ value: string }>('SELECT value FROM sync_state WHERE key = ?', [
    key,
  ]);
  return row?.value ?? null;
}

/** Writes a value to `sync_state`. */
export async function setSyncState(
  db: SqlExecutor,
  key: SyncStateKey,
  value: string,
): Promise<void> {
  await db.run(
    'INSERT INTO sync_state (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value',
    [key, value],
  );
}
