/** Test fixtures: a migrated in-memory database with a repository on top. */
import { loadDevice } from '../data/device';
import { Repository } from '../data/repository';
import type { SqlDatabase } from '../db/database';
import { migrate } from '../db/migrations';
import { uuidv7 } from '../domain/ids';
import type { Enrollment } from '../sync/device-auth';
import type { HybridLogicalClock } from '../sync/hlc';
import { openNodeDatabase } from './node-database';

/** 2026-12-04T00:00:00.000Z */
export const BASE_TIME = 1_796_342_400_000;

/** Returns a generator of predictable, valid UUIDv7 values. */
export function sequentialIds(start = 1): () => string {
  let n = start;
  return () => {
    const random = new Uint8Array(10);
    let v = n++;
    for (let i = 9; i >= 3 && v > 0; i--) {
      random[i] = v % 256;
      v = Math.floor(v / 256);
    }
    return uuidv7(BASE_TIME, random);
  };
}

export interface TestStore {
  db: SqlDatabase;
  repo: Repository;
  /** Sync is off unless a test sets it. */
  sync: { sync(): Promise<{ pushed: number; rejected: number; pulled: number }> } | null;
  /** Automatic sync is off unless a test sets it. */
  autoSyncIntervalMs?: number;
  /** No enrollment step unless a test sets one. */
  enrollment?: Enrollment;
  /** Unset, so no encryption warning, unless a test sets it. */
  encrypted?: boolean;
  clock: HybridLogicalClock;
  deviceId: string;
  /** Physical time seen by the clock; tests may change it. */
  time: { now: number };
}

export interface TestStoreOptions {
  db?: SqlDatabase;
  newId?: () => string;
  time?: { now: number };
}

/** Opens (or reuses) a database, migrates it and builds a repository. */
export async function openTestStore(options: TestStoreOptions = {}): Promise<TestStore> {
  const db = options.db ?? openNodeDatabase();
  await migrate(db);
  const newId = options.newId ?? sequentialIds();
  const time = options.time ?? { now: BASE_TIME };
  const { deviceId, clock } = await loadDevice(db, newId, () => time.now);
  const repo = new Repository({ db, clock, newId, now: () => new Date(time.now) });
  return { db, repo, clock, deviceId, time, sync: null };
}
