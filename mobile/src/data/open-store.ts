import { getRandomBytes } from 'expo-crypto';

import { openExpoDatabase } from '../db/expo-database';
import { migrate } from '../db/migrations';
import { createIdGenerator } from '../domain/ids';
import { loadDevice } from './device';
import { Repository } from './repository';

/** Everything the UI needs to read and write local data. */
export interface AppStore {
  repo: Repository;
  deviceId: string;
}

/**
 * Opens the on-device database, applies migrations, restores the device
 * identity and clock, and returns a repository on top.
 */
export async function openAppStore(): Promise<AppStore> {
  const db = await openExpoDatabase();
  await migrate(db);
  const newId = createIdGenerator(getRandomBytes);
  const { deviceId, clock } = await loadDevice(db, newId);
  return { repo: new Repository({ db, clock, newId }), deviceId };
}
