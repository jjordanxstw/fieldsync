import { getRandomBytes } from 'expo-crypto';
import * as SecureStore from 'expo-secure-store';

import { openExpoDatabase } from '../db/expo-database';
import { migrate } from '../db/migrations';
import { createIdGenerator } from '../domain/ids';
import { DeviceAuth, type Enrollment, type SecretStore } from '../sync/device-auth';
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
  /**
   * Enrolls the device with the server. Sync needs an enrolled device; when
   * absent, the device needs no enrollment (tests and previews).
   */
  enrollment?: Enrollment;
}

/** How often the app syncs on its own while it is open. */
export const AUTO_SYNC_INTERVAL_MS = 60_000;

/**
 * The platform keystore: the iOS keychain or the Android keystore. The
 * secret never leaves this device, not even in backups.
 */
export const secureStore: SecretStore = {
  get: (key) => SecureStore.getItemAsync(key),
  set: (key, value) =>
    SecureStore.setItemAsync(key, value, {
      keychainAccessible: SecureStore.WHEN_UNLOCKED_THIS_DEVICE_ONLY,
    }),
};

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
  const repo = new Repository({ db, clock, newId });
  if (syncUrl === undefined || syncUrl === '') {
    return { repo, deviceId, sync: null };
  }
  const auth = new DeviceAuth({ baseUrl: syncUrl, deviceId, secrets: secureStore });
  const transport = createHttpTransport(syncUrl, fetch, auth);
  return {
    repo,
    deviceId,
    sync: new SyncClient({ db, clock, deviceId, transport }),
    autoSyncIntervalMs: AUTO_SYNC_INTERVAL_MS,
    enrollment: auth,
  };
}
