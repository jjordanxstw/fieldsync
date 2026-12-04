/**
 * Hybrid logical clock (HLC), as specified in docs/sync-protocol.md.
 *
 * A timestamp string looks like `1796342400000:00042:device-a`: a 13-digit
 * wall time in milliseconds, a 5-digit logical counter and the node ID of the
 * clock that issued it. The fixed width means that comparing two timestamp
 * strings with `<` gives the same order as comparing the timestamps.
 */

/** Largest wall time that fits in the 13-digit wall field. */
export const MAX_WALL = 9_999_999_999_999;
/** Largest value of the 5-digit logical counter. */
export const MAX_COUNTER = 99_999;
/** Maximum length of a node ID. */
export const MAX_NODE_LENGTH = 64;

const HLC_PATTERN = /^([0-9]{13}):([0-9]{5}):([A-Za-z0-9_-]{1,64})$/;
const NODE_PATTERN = /^[A-Za-z0-9_-]{1,64}$/;

/** The parts of an HLC timestamp. */
export interface HlcTimestamp {
  /** Physical time, in milliseconds since the Unix epoch. */
  readonly wall: number;
  /** Orders events that share the same wall time. */
  readonly counter: number;
  /** ID of the clock that issued the timestamp. */
  readonly node: string;
}

export type HlcErrorCode = 'invalid_timestamp' | 'clock_drift' | 'counter_overflow';

/** Error thrown by HLC parsing and clock operations. */
export class HlcError extends Error {
  readonly code: HlcErrorCode;

  constructor(code: HlcErrorCode, message: string) {
    super(message);
    this.name = 'HlcError';
    this.code = code;
  }
}

/** Reports whether `node` is a valid node ID: 1 to 64 of `A-Z a-z 0-9 _ -`. */
export function isValidNode(node: string): boolean {
  return NODE_PATTERN.test(node);
}

/** Parses an HLC string, or returns `null` if it is not valid. */
export function tryParseHlc(value: string): HlcTimestamp | null {
  const match = HLC_PATTERN.exec(value);
  if (match === null) {
    return null;
  }
  return { wall: Number(match[1]), counter: Number(match[2]), node: match[3] };
}

/** Parses an HLC string. Throws an `HlcError` if it is not valid. */
export function parseHlc(value: string): HlcTimestamp {
  const ts = tryParseHlc(value);
  if (ts === null) {
    throw new HlcError('invalid_timestamp', `invalid HLC timestamp: ${JSON.stringify(value)}`);
  }
  return ts;
}

/** Reports whether every part of `ts` is within its allowed range. */
export function isValidTimestamp(ts: HlcTimestamp): boolean {
  return (
    Number.isInteger(ts.wall) &&
    ts.wall >= 0 &&
    ts.wall <= MAX_WALL &&
    Number.isInteger(ts.counter) &&
    ts.counter >= 0 &&
    ts.counter <= MAX_COUNTER &&
    isValidNode(ts.node)
  );
}

/** Returns the fixed-width string form of a timestamp. */
export function formatHlc(ts: HlcTimestamp): string {
  if (!isValidTimestamp(ts)) {
    throw new HlcError('invalid_timestamp', `invalid HLC timestamp: ${JSON.stringify(ts)}`);
  }
  return `${String(ts.wall).padStart(13, '0')}:${String(ts.counter).padStart(5, '0')}:${ts.node}`;
}

/**
 * Compares two timestamps by wall time, then counter, then node (code unit
 * order, never locale order). Returns -1, 0 or 1.
 */
export function compareHlc(a: HlcTimestamp, b: HlcTimestamp): -1 | 0 | 1 {
  if (a.wall !== b.wall) {
    return a.wall < b.wall ? -1 : 1;
  }
  if (a.counter !== b.counter) {
    return a.counter < b.counter ? -1 : 1;
  }
  if (a.node !== b.node) {
    return a.node < b.node ? -1 : 1;
  }
  return 0;
}

/** Options for a `HybridLogicalClock`. */
export interface ClockOptions {
  /**
   * Reject received timestamps whose wall time is more than this many
   * milliseconds ahead of the physical clock. 0, the default, disables the
   * check; clients use 0 because the server already checked every timestamp
   * they receive.
   */
  maxDriftMs?: number;
  /** Physical time source in milliseconds since the Unix epoch. */
  physicalClock?: () => number;
  /** The last timestamp this clock issued, to restore it after a restart. */
  last?: string;
}

/** A hybrid logical clock for one node. */
export class HybridLogicalClock {
  readonly node: string;
  private readonly maxDriftMs: number;
  private readonly physicalClock: () => number;
  private wall = 0;
  private counter = 0;

  constructor(node: string, options: ClockOptions = {}) {
    if (!isValidNode(node)) {
      throw new HlcError('invalid_timestamp', `invalid node ID: ${JSON.stringify(node)}`);
    }
    const maxDriftMs = options.maxDriftMs ?? 0;
    if (!Number.isFinite(maxDriftMs) || maxDriftMs < 0) {
      throw new RangeError(`maxDriftMs must be zero or positive, got ${maxDriftMs}`);
    }
    this.node = node;
    this.maxDriftMs = maxDriftMs;
    this.physicalClock = options.physicalClock ?? Date.now;
    if (options.last !== undefined) {
      const last = parseHlc(options.last);
      if (last.node !== node) {
        throw new HlcError(
          'invalid_timestamp',
          `last timestamp belongs to node ${last.node}, not ${node}`,
        );
      }
      this.wall = last.wall;
      this.counter = last.counter;
    }
  }

  /** The last timestamp the clock issued (wall and counter are 0 if none). */
  last(): string {
    return formatHlc({ wall: this.wall, counter: this.counter, node: this.node });
  }

  /** Returns a new timestamp for a local event. */
  now(): string {
    const pt = this.physicalClock();
    if (pt > this.wall) {
      return this.commit(pt, 0);
    }
    return this.commit(this.wall, this.counter + 1);
  }

  /**
   * Merges a timestamp received from elsewhere and returns a new timestamp
   * that is greater than both `remote` and every timestamp issued before.
   * Throws `clock_drift`, leaving the clock unchanged, if a drift bound is set
   * and `remote` is too far ahead of the physical clock.
   */
  recv(remote: string): string {
    const r = parseHlc(remote);
    const pt = this.physicalClock();
    if (this.maxDriftMs > 0 && r.wall > pt + this.maxDriftMs) {
      throw new HlcError(
        'clock_drift',
        `remote wall time ${r.wall} is ${r.wall - pt} ms ahead, the limit is ${this.maxDriftMs} ms`,
      );
    }
    const wall = Math.max(this.wall, r.wall, pt);
    const fromLocal = wall === this.wall;
    const fromRemote = wall === r.wall;
    let counter = 0;
    if (fromLocal && fromRemote) {
      counter = Math.max(this.counter, r.counter) + 1;
    } else if (fromLocal) {
      counter = this.counter + 1;
    } else if (fromRemote) {
      counter = r.counter + 1;
    }
    return this.commit(wall, counter);
  }

  private commit(wall: number, counter: number): string {
    if (counter > MAX_COUNTER) {
      throw new HlcError('counter_overflow', `logical counter overflow at wall time ${wall}`);
    }
    if (!Number.isInteger(wall) || wall < 0 || wall > MAX_WALL) {
      throw new HlcError('invalid_timestamp', `wall time ${wall} is out of range`);
    }
    this.wall = wall;
    this.counter = counter;
    return formatHlc({ wall, counter, node: this.node });
  }
}
