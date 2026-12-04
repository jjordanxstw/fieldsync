import { openNodeDatabase } from './node-database';

describe('openNodeDatabase', () => {
  it('runs statements and reads rows', async () => {
    const db = openNodeDatabase();
    await db.exec('CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)');
    expect(await db.run('INSERT INTO t (name) VALUES (?)', ['a'])).toEqual({
      changes: 1,
      lastInsertRowId: 1,
    });
    expect(await db.all('SELECT * FROM t')).toEqual([{ id: 1, name: 'a' }]);
    expect(await db.first('SELECT * FROM t WHERE id = ?', [2])).toBeNull();
    await db.close();
  });

  it('commits a transaction that resolves and rolls back one that rejects', async () => {
    const db = openNodeDatabase();
    await db.exec('CREATE TABLE t (name TEXT)');

    expect(
      await db.transaction(async (tx) => {
        await tx.run("INSERT INTO t VALUES ('kept')");
        return 'ok';
      }),
    ).toBe('ok');
    await expect(
      db.transaction(async (tx) => {
        await tx.run("INSERT INTO t VALUES ('lost')");
        throw new Error('boom');
      }),
    ).rejects.toThrow('boom');

    expect(await db.all('SELECT name FROM t')).toEqual([{ name: 'kept' }]);
  });

  it('makes other work wait for a running transaction', async () => {
    const db = openNodeDatabase();
    await db.exec('CREATE TABLE t (name TEXT)');
    const events: string[] = [];

    let release: () => void = () => undefined;
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    const tx = db.transaction(async (t) => {
      await t.run("INSERT INTO t VALUES ('in transaction')");
      await gate;
      events.push('commit');
    });
    const read = db.all<{ name: string }>('SELECT name FROM t').then((rows) => {
      events.push(`read ${rows.length}`);
    });

    await Promise.resolve();
    release();
    await Promise.all([tx, read]);
    expect(events).toEqual(['commit', 'read 1']);
  });
});
