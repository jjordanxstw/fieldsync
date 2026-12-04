import rawVectors from '../../../testdata/hlc-vectors.json';
import { seededRandom } from '../testing/random';
import {
  compareHlc,
  formatHlc,
  HlcError,
  type HlcErrorCode,
  HybridLogicalClock,
  isValidTimestamp,
  MAX_COUNTER,
  MAX_WALL,
  parseHlc,
  tryParseHlc,
} from './hlc';

interface ClockStep {
  op: 'now' | 'recv';
  physical: number;
  remote?: string;
  expect?: string;
  error?: HlcErrorCode;
}

interface HlcVectors {
  max_wall: number;
  max_counter: number;
  valid: { hlc: string; wall: number; counter: number; node: string }[];
  invalid: { hlc: string; reason: string }[];
  compare: { a: string; b: string; result: -1 | 0 | 1 }[];
  clocks: {
    name: string;
    node: string;
    max_drift_ms: number;
    initial?: string;
    steps: ClockStep[];
  }[];
}

// Shared with the Go implementation in server/internal/hlc.
const vectors = rawVectors as unknown as HlcVectors;

function expectHlcError(fn: () => unknown, code: HlcErrorCode): void {
  let thrown: unknown;
  try {
    fn();
  } catch (e) {
    thrown = e;
  }
  expect(thrown).toBeInstanceOf(HlcError);
  expect((thrown as HlcError).code).toBe(code);
}

describe('shared HLC vectors', () => {
  it('use the same limits', () => {
    expect(MAX_WALL).toBe(vectors.max_wall);
    expect(MAX_COUNTER).toBe(vectors.max_counter);
  });

  it.each(vectors.valid)('parses and formats $hlc', ({ hlc, wall, counter, node }) => {
    expect(parseHlc(hlc)).toEqual({ wall, counter, node });
    expect(formatHlc({ wall, counter, node })).toBe(hlc);
  });

  it.each(vectors.invalid)('rejects an HLC with $reason', ({ hlc }) => {
    expect(tryParseHlc(hlc)).toBeNull();
    expectHlcError(() => parseHlc(hlc), 'invalid_timestamp');
  });

  it.each(vectors.compare)('compares $a with $b', ({ a, b, result }) => {
    expect(compareHlc(parseHlc(a), parseHlc(b))).toBe(result);
    expect(-compareHlc(parseHlc(b), parseHlc(a)) + 0).toBe(result);
    expect(a < b ? -1 : a > b ? 1 : 0).toBe(result);
  });

  it.each(vectors.clocks)('clock: $name', ({ node, max_drift_ms, initial, steps }) => {
    let physical = 0;
    const clock = new HybridLogicalClock(node, {
      maxDriftMs: max_drift_ms,
      physicalClock: () => physical,
      last: initial,
    });
    steps.forEach((step, i) => {
      physical = step.physical;
      const run = () => (step.op === 'now' ? clock.now() : clock.recv(step.remote ?? ''));
      if (step.error !== undefined) {
        expectHlcError(run, step.error);
      } else {
        expect({ step: i, result: run() }).toEqual({ step: i, result: step.expect });
      }
    });
  });
});

describe('HybridLogicalClock', () => {
  it('rejects bad options', () => {
    expect(() => new HybridLogicalClock('')).toThrow(HlcError);
    expect(() => new HybridLogicalClock('a:b')).toThrow(HlcError);
    expect(() => new HybridLogicalClock('a', { maxDriftMs: -1 })).toThrow(RangeError);
    expect(() => new HybridLogicalClock('a', { maxDriftMs: NaN })).toThrow(RangeError);
    expect(() => new HybridLogicalClock('a', { last: '1796342400000:00000:b' })).toThrow(
      /belongs to node b/,
    );
    expect(() => new HybridLogicalClock('a', { last: 'garbage' })).toThrow(HlcError);
  });

  it('uses the system clock by default', () => {
    const clock = new HybridLogicalClock('device-a');
    const before = Date.now();
    const ts = parseHlc(clock.now());
    expect(ts.wall).toBeGreaterThanOrEqual(before);
    expect(ts.wall).toBeLessThanOrEqual(Date.now());
    expect(clock.last()).toBe(formatHlc(ts));
  });

  it('reports the zero state before issuing anything', () => {
    expect(new HybridLogicalClock('device-a').last()).toBe('0000000000000:00000:device-a');
  });

  it('rejects a physical time beyond the wall range', () => {
    const clock = new HybridLogicalClock('a', { physicalClock: () => MAX_WALL + 1 });
    expectHlcError(() => clock.now(), 'invalid_timestamp');
  });

  it('rejects a malformed remote timestamp', () => {
    expectHlcError(() => new HybridLogicalClock('a').recv('nope'), 'invalid_timestamp');
  });

  // Random physical times (which may go backwards) and random received
  // timestamps; after every step the HLC guarantees must hold.
  it('keeps its guarantees under random input', () => {
    const random = seededRandom(42);
    for (let run = 0; run < 100; run++) {
      let physical = 1_796_342_400_000;
      const clock = new HybridLogicalClock('local', {
        maxDriftMs: 60_000,
        physicalClock: () => physical,
      });
      let last = '';
      for (let step = 0; step < 200; step++) {
        physical += random.int(21) - 10;
        let result: string;
        if (random.int(3) === 0) {
          const remote = formatHlc({
            wall: physical + random.int(120_000) - 30_000,
            counter: random.int(50),
            node: 'remote',
          });
          if (parseHlc(remote).wall > physical + 60_000) {
            const before = clock.last();
            expectHlcError(() => clock.recv(remote), 'clock_drift');
            expect(clock.last()).toBe(before);
            continue;
          }
          result = clock.recv(remote);
          expect(result > remote).toBe(true);
        } else {
          result = clock.now();
        }
        expect(result > last).toBe(true);
        expect(parseHlc(result).wall).toBeGreaterThanOrEqual(physical);
        last = result;
      }
    }
  });
});

describe('HLC strings', () => {
  it('sort by string comparison exactly as compareHlc orders them', () => {
    const random = seededRandom(7);
    const nodes = ['a', 'b', 'device-a', 'device-B', 'Device_A-1', 'z'];
    for (let i = 0; i < 5000; i++) {
      const make = () => ({
        wall: random.int(2) === 0 ? 1_796_342_400_000 + random.int(3) : random.int(MAX_WALL + 1),
        counter: random.int(2) === 0 ? random.int(3) : random.int(MAX_COUNTER + 1),
        node: random.pick(nodes),
      });
      const a = make();
      const b = make();
      const sa = formatHlc(a);
      const sb = formatHlc(b);
      expect(parseHlc(sa)).toEqual(a);
      expect(sa < sb ? -1 : sa > sb ? 1 : 0).toBe(compareHlc(a, b));
    }
  });

  it('refuses to format out-of-range parts', () => {
    expect(isValidTimestamp({ wall: 1.5, counter: 0, node: 'a' })).toBe(false);
    expectHlcError(() => formatHlc({ wall: -1, counter: 0, node: 'a' }), 'invalid_timestamp');
    expectHlcError(
      () => formatHlc({ wall: 0, counter: MAX_COUNTER + 1, node: 'a' }),
      'invalid_timestamp',
    );
    expectHlcError(() => formatHlc({ wall: 0, counter: 0, node: 'a b' }), 'invalid_timestamp');
  });
});
