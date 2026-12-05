import { memorySecretStore } from '../sync/device-auth';
import { DATABASE_KEY, getOrCreateDatabaseKey } from './database-key';

describe('getOrCreateDatabaseKey', () => {
  it('creates a 256-bit hex key once and keeps it in the secret store', async () => {
    const secrets = memorySecretStore();
    const randomBytes = jest.fn((n: number) => Uint8Array.from({ length: n }, (_, i) => i * 7));

    const key = await getOrCreateDatabaseKey(secrets, randomBytes);

    expect(key).toMatch(/^[0-9a-f]{64}$/);
    expect(key.slice(0, 6)).toBe('00070e');
    expect(await secrets.get(DATABASE_KEY)).toBe(key);
    expect(await getOrCreateDatabaseKey(secrets, randomBytes)).toBe(key);
    expect(randomBytes).toHaveBeenCalledTimes(1);
  });
});
