import * as SecureStore from 'expo-secure-store';

import { EncryptionUnavailableError, openExpoDatabase } from '../db/expo-database';
import { openNodeDatabase } from '../testing/node-database';
import { openAppStore } from './open-store';

jest.mock('../db/expo-database', () => {
  const actual = jest.requireActual('../db/expo-database');
  return { ...actual, openExpoDatabase: jest.fn() };
});
jest.mock('expo-secure-store', () => {
  const values = new Map<string, string>();
  return {
    WHEN_UNLOCKED_THIS_DEVICE_ONLY: 'WHEN_UNLOCKED_THIS_DEVICE_ONLY',
    getItemAsync: jest.fn(async (key: string) => values.get(key) ?? null),
    setItemAsync: jest.fn(async (key: string, value: string) => {
      values.set(key, value);
    }),
  };
});
jest.mock('expo-crypto', () => ({
  getRandomBytes: (n: number) => Uint8Array.from({ length: n }, (_, i) => (i * 31 + 7) % 256),
}));

const open = jest.mocked(openExpoDatabase);

describe('openAppStore', () => {
  beforeEach(() => {
    open.mockReset();
  });

  it('opens the encrypted database with the key from the keystore', async () => {
    open.mockImplementation(async () => openNodeDatabase());

    const store = await openAppStore('', false);

    expect(store.encrypted).toBe(true);
    expect(store.sync).toBeNull();
    const [options] = open.mock.calls[0];
    expect(options).toMatchObject({ name: 'fieldsync-encrypted.db' });
    expect(options?.key).toMatch(/^[0-9a-f]{64}$/);
    expect(SecureStore.setItemAsync).toHaveBeenCalledWith('fieldsync.database_key', options?.key, {
      keychainAccessible: 'WHEN_UNLOCKED_THIS_DEVICE_ONLY',
    });
    expect(await store.repo.list('patient')).toEqual([]);
  });

  it('falls back to an unencrypted file only when allowed', async () => {
    open.mockImplementation(async (options) => {
      if (options?.key !== undefined) {
        throw new EncryptionUnavailableError();
      }
      return openNodeDatabase();
    });

    const dev = await openAppStore('https://sync.example.test', true);
    expect(dev.encrypted).toBe(false);
    expect(open.mock.calls[1][0]).toEqual({ name: 'fieldsync.db' });
    expect(dev.sync).not.toBeNull();
    expect(dev.enrollment).toBeDefined();

    await expect(openAppStore('', false)).rejects.toBeInstanceOf(EncryptionUnavailableError);
  });

  it('does not hide other failures behind the fallback', async () => {
    open.mockRejectedValue(new Error('disk full'));
    await expect(openAppStore('', true)).rejects.toThrow('disk full');
  });
});
