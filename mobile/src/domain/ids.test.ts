import { createIdGenerator, uuidv7 } from './ids';
import { isUuid } from './validation';

const zeros = new Uint8Array(10);
const ones = new Uint8Array(10).fill(0xff);

describe('uuidv7', () => {
  it('encodes the time in the first 48 bits', () => {
    expect(uuidv7(1_796_342_400_000, zeros)).toBe('01a23e59-c400-7000-8000-000000000000');
  });

  it('sets the version and variant bits whatever the random bytes', () => {
    expect(uuidv7(0, ones)).toBe('00000000-0000-7fff-bfff-ffffffffffff');
  });

  it('produces valid protocol UUIDs that sort by time', () => {
    const a = uuidv7(1_796_342_400_000, ones);
    const b = uuidv7(1_796_342_400_001, zeros);
    expect(isUuid(a) && isUuid(b)).toBe(true);
    expect(a < b).toBe(true);
  });

  it('rejects times outside 48 bits and short random input', () => {
    expect(() => uuidv7(-1, zeros)).toThrow(RangeError);
    expect(() => uuidv7(2 ** 48, zeros)).toThrow(RangeError);
    expect(() => uuidv7(1.5, zeros)).toThrow(RangeError);
    expect(() => uuidv7(0, new Uint8Array(9))).toThrow(RangeError);
  });
});

describe('createIdGenerator', () => {
  it('combines the clock and the random source', () => {
    let counter = 0;
    const next = createIdGenerator(
      (n) => new Uint8Array(n).fill(++counter),
      () => 1_796_342_400_000,
    );
    expect(next()).toBe('01a23e59-c400-7101-8101-010101010101');
    expect(next()).toBe('01a23e59-c400-7202-8202-020202020202');
  });
});
