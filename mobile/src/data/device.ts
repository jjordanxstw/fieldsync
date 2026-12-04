import type { SqlDatabase } from '../db/database';
import { HybridLogicalClock } from '../sync/hlc';
import { getSyncState, setSyncState } from './sync-state';

/** This installation's identity and clock. */
export interface Device {
  /** UUID generated on first launch; also the node ID of the clock. */
  deviceId: string;
  /** Clock restored from the last timestamp saved in the database. */
  clock: HybridLogicalClock;
}

/**
 * Loads the device identity, creating it on first launch, and restores the
 * HLC from the last timestamp that was saved, so it never issues a timestamp
 * twice, even after a restart with a clock that went backwards.
 */
export async function loadDevice(
  db: SqlDatabase,
  newId: () => string,
  physicalClock?: () => number,
): Promise<Device> {
  const { deviceId, last } = await db.transaction(async (tx) => {
    let id = await getSyncState(tx, 'device_id');
    if (id === null) {
      id = newId();
      await setSyncState(tx, 'device_id', id);
    }
    return { deviceId: id, last: (await getSyncState(tx, 'hlc_last')) ?? undefined };
  });
  // Clients never apply a drift bound: every timestamp they receive was
  // already checked by the server (docs/sync-protocol.md#clock-drift).
  const clock = new HybridLogicalClock(deviceId, { last, physicalClock, maxDriftMs: 0 });
  return { deviceId, clock };
}
