import { getRandomBytes } from 'expo-crypto';
import * as SecureStore from 'expo-secure-store';

import { getOrCreateDatabaseKey } from '../db/database-key';
import type { SqlDatabase } from '../db/database';
import { EncryptionUnavailableError, openExpoDatabase } from '../db/expo-database';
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
  /**
   * Whether the local database is encrypted. Only development builds
   * without SQLCipher (such as Expo Go) run unencrypted; absent in tests.
   */
  encrypted?: boolean;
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
 * Opens the encrypted database with the key from the keystore
 * (docs/adr/0012-encrypt-the-device-database-with-sqlcipher.md). A build
 * without SQLCipher refuses to store data, except a development build when
 * `allowUnencrypted` is set, which uses a separate, unencrypted file.
 */
async function openDatabase(
  allowUnencrypted: boolean,
): Promise<{ db: SqlDatabase; encrypted: boolean }> {
  const key = await getOrCreateDatabaseKey(secureStore, getRandomBytes);
  try {
    return { db: await openExpoDatabase({ name: 'fieldsync-encrypted.db', key }), encrypted: true };
  } catch (error) {
    if (error instanceof EncryptionUnavailableError && allowUnencrypted) {
      return { db: await openExpoDatabase({ name: 'fieldsync.db' }), encrypted: false };
    }
    throw error;
  }
}

/**
 * Opens the on-device database, applies migrations, restores the device
 * identity and clock, and returns a repository on top. Sync is enabled when
 * `syncUrl` (by default the `EXPO_PUBLIC_SYNC_URL` build variable) is set.
 * Development builds may run unencrypted; release builds may not.
 */
export async function openAppStore(
  syncUrl: string | undefined = process.env.EXPO_PUBLIC_SYNC_URL,
  allowUnencrypted: boolean = __DEV__,
): Promise<AppStore> {
  const { db, encrypted } = await openDatabase(allowUnencrypted);
  await migrate(db);
  const newId = createIdGenerator(getRandomBytes);
  const { deviceId, clock } = await loadDevice(db, newId);
  const repo = new Repository({ db, clock, newId });
  if (syncUrl === undefined || syncUrl === '') {
    return { repo, deviceId, sync: null, encrypted };
  }
  const auth = new DeviceAuth({ baseUrl: syncUrl, deviceId, secrets: secureStore });
  const transport = createHttpTransport(syncUrl, fetch, auth);
  return {
    repo,
    deviceId,
    sync: new SyncClient({ db, clock, deviceId, transport }),
    autoSyncIntervalMs: AUTO_SYNC_INTERVAL_MS,
    enrollment: auth,
    encrypted,
  };
}
