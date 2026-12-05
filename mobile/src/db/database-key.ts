/**
 * The key that encrypts the local database. It is generated on first launch
 * and kept in the platform keystore, never in the database or in files.
 */
import type { SecretStore } from '../sync/device-auth';

export const DATABASE_KEY = 'fieldsync.database_key';

/** Returns the database key, creating and storing it the first time. */
export async function getOrCreateDatabaseKey(
  secrets: SecretStore,
  randomBytes: (length: number) => Uint8Array,
): Promise<string> {
  const existing = await secrets.get(DATABASE_KEY);
  if (existing !== null) {
    return existing;
  }
  const key = [...randomBytes(32)].map((b) => b.toString(16).padStart(2, '0')).join('');
  await secrets.set(DATABASE_KEY, key);
  return key;
}
