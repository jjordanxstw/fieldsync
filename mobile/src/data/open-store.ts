import { getRandomBytes } from 'expo-crypto';

import { openExpoDatabase } from '../db/expo-database';
import { migrate } from '../db/migrations';
import { createIdGenerator } from '../domain/ids';
import { createHttpTransport } from '../sync/http-transport';
import { SyncClient } from '../sync/sync-client';
import { loadDevice } from './device';
import { Repository } from './repository';

/** Everything the UI needs to read and write local data. */
export interface AppStore {
  repo: Repository;
  deviceId: string;
  /** Syncs with the server, or `null` if no server is configured. */
  sync: Pick<SyncClient, 'sync'> | null;
  /** Syncs automatically this often while the app is open; off when absent. */
  autoSyncIntervalMs?: number;
}

/** How often the app syncs on its own while it is open. */
export const AUTO_SYNC_INTERVAL_MS = 60_000;

/**
 * Opens the on-device database, applies migrations, restores the device
 * identity and clock, and returns a repository on top. Sync is enabled when
 * `syncUrl` (by default the `EXPO_PUBLIC_SYNC_URL` build variable) is set.
 */
export async function openAppStore(
  syncUrl: string | undefined = process.env.EXPO_PUBLIC_SYNC_URL,
): Promise<AppStore> {
  const db = await openExpoDatabase();
  await migrate(db);
  const newId = createIdGenerator(getRandomBytes);
  const { deviceId, clock } = await loadDevice(db, newId);
  const sync =
    syncUrl === undefined || syncUrl === ''
      ? null
      : new SyncClient({ db, clock, deviceId, transport: createHttpTransport(syncUrl) });
  return {
    repo: new Repository({ db, clock, newId }),
    deviceId,
    sync,
    autoSyncIntervalMs: sync === null ? undefined : AUTO_SYNC_INTERVAL_MS,
  };
}
