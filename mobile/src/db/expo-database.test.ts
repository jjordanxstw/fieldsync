import { openDatabaseAsync, type SQLiteDatabase } from 'expo-sqlite';

import { EncryptionUnavailableError, openExpoDatabase, wrapExpoDatabase } from './expo-database';

jest.mock('expo-sqlite', () => ({ openDatabaseAsync: jest.fn() }));

// A stand-in for expo-sqlite's SQLiteDatabase that records calls.
function fakeDatabase() {
  const db = {
    runAsync: jest.fn().mockResolvedValue({ changes: 2, lastInsertRowId: 7 }),
    getAllAsync: jest.fn().mockResolvedValue([{ id: 'a' }]),
    getFirstAsync: jest.fn().mockResolvedValue({ id: 'a' }),
    execAsync: jest.fn().mockResolvedValue(undefined),
    closeAsync: jest.fn().mockResolvedValue(undefined),
    withExclusiveTransactionAsync: jest.fn(async (task: (txn: unknown) => Promise<void>) => {
      await task(db);
    }),
  };
  return db;
}

describe('wrapExpoDatabase', () => {
  it('forwards statements with a copy of the parameters', async () => {
    const fake = fakeDatabase();
    const db = wrapExpoDatabase(fake as unknown as SQLiteDatabase);
    const params = ['x', 1] as const;

    expect(await db.run('UPDATE t SET a = ? WHERE b = ?', params)).toEqual({
      changes: 2,
      lastInsertRowId: 7,
    });
    expect(await db.all('SELECT * FROM t')).toEqual([{ id: 'a' }]);
    expect(await db.first('SELECT * FROM t WHERE id = ?', ['a'])).toEqual({ id: 'a' });
    await db.exec('CREATE TABLE t (a TEXT)');
    await db.close();

    expect(fake.runAsync).toHaveBeenCalledWith('UPDATE t SET a = ? WHERE b = ?', ['x', 1]);
    expect(fake.runAsync.mock.calls[0][1]).not.toBe(params);
    expect(fake.getAllAsync).toHaveBeenCalledWith('SELECT * FROM t', []);
    expect(fake.getFirstAsync).toHaveBeenCalledWith('SELECT * FROM t WHERE id = ?', ['a']);
    expect(fake.execAsync).toHaveBeenCalledWith('CREATE TABLE t (a TEXT)');
    expect(fake.closeAsync).toHaveBeenCalled();
  });

  it('runs transactions on the same connection and returns their result', async () => {
    const fake = fakeDatabase();
    const db = wrapExpoDatabase(fake as unknown as SQLiteDatabase);

    const result = await db.transaction(async (tx) => {
      await tx.run('INSERT INTO t VALUES (?)', ['a']);
      return 'done';
    });

    expect(result).toBe('done');
    expect(fake.execAsync.mock.calls.map(([sql]) => sql)).toEqual(['BEGIN IMMEDIATE', 'COMMIT']);
    expect(fake.runAsync).toHaveBeenCalledWith('INSERT INTO t VALUES (?)', ['a']);
  });

  it('rolls back and passes transaction errors through', async () => {
    const fake = fakeDatabase();
    const db = wrapExpoDatabase(fake as unknown as SQLiteDatabase);
    await expect(
      db.transaction(async () => {
        throw new Error('boom');
      }),
    ).rejects.toThrow('boom');
    expect(fake.execAsync.mock.calls.map(([sql]) => sql)).toEqual(['BEGIN IMMEDIATE', 'ROLLBACK']);
  });

  it('makes other statements wait until a transaction ends', async () => {
    const fake = fakeDatabase();
    const db = wrapExpoDatabase(fake as unknown as SQLiteDatabase);
    const order: string[] = [];
    let finish: () => void = () => undefined;
    const holding = new Promise<void>((resolve) => (finish = resolve));

    const transaction = db.transaction(async () => {
      order.push('transaction starts');
      await holding;
      order.push('transaction ends');
    });
    const read = db.all('SELECT 1').then(() => order.push('read runs'));
    await Promise.resolve();
    finish();
    await Promise.all([transaction, read]);

    expect(order).toEqual(['transaction starts', 'transaction ends', 'read runs']);
  });

  it('keeps working after a failed statement', async () => {
    const fake = fakeDatabase();
    fake.runAsync.mockRejectedValueOnce(new Error('constraint failed'));
    const db = wrapExpoDatabase(fake as unknown as SQLiteDatabase);
    await expect(db.run('INSERT INTO t VALUES (1)')).rejects.toThrow('constraint failed');
    expect(await db.first('SELECT 1')).toEqual({ id: 'a' });
  });
});

describe('openExpoDatabase', () => {
  it('opens the named database in WAL mode', async () => {
    const fake = fakeDatabase();
    jest.mocked(openDatabaseAsync).mockResolvedValue(fake as unknown as SQLiteDatabase);

    await openExpoDatabase();

    expect(openDatabaseAsync).toHaveBeenCalledWith('fieldsync.db');
    expect(fake.execAsync).toHaveBeenCalledWith('PRAGMA journal_mode = WAL;');
  });
});

describe('openExpoDatabase with a key', () => {
  const key = 'ab'.repeat(32);

  it('checks for SQLCipher, keys the database first and verifies the key', async () => {
    const fake = fakeDatabase();
    fake.getFirstAsync.mockResolvedValueOnce({ cipher_version: '4.6.1' });
    jest.mocked(openDatabaseAsync).mockResolvedValue(fake as unknown as SQLiteDatabase);

    await openExpoDatabase({ name: 'fieldsync-encrypted.db', key });

    expect(openDatabaseAsync).toHaveBeenCalledWith('fieldsync-encrypted.db');
    expect(fake.getFirstAsync.mock.calls[0][0]).toBe('PRAGMA cipher_version');
    expect(fake.execAsync.mock.calls[0][0]).toBe(`PRAGMA key = "x'${key}'"`);
    expect(fake.getFirstAsync.mock.calls[1][0]).toBe('SELECT count(*) FROM sqlite_master');
    expect(fake.execAsync.mock.calls[1][0]).toBe('PRAGMA journal_mode = WAL;');
  });

  it('refuses to open without SQLCipher, which would store plain text', async () => {
    const fake = fakeDatabase();
    fake.getFirstAsync.mockResolvedValueOnce(null);
    jest.mocked(openDatabaseAsync).mockResolvedValue(fake as unknown as SQLiteDatabase);

    await expect(openExpoDatabase({ key })).rejects.toBeInstanceOf(EncryptionUnavailableError);
    expect(fake.closeAsync).toHaveBeenCalled();
    expect(fake.execAsync).not.toHaveBeenCalled();
  });

  it('rejects a malformed key before opening anything', async () => {
    jest.mocked(openDatabaseAsync).mockClear();
    await expect(openExpoDatabase({ key: 'secret' })).rejects.toThrow('64 lower-case hex');
    expect(openDatabaseAsync).not.toHaveBeenCalled();
  });
});
