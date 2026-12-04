/** Returns `length` cryptographically secure random bytes. */
export type RandomBytes = (length: number) => Uint8Array;

const MAX_UUID_TIME = 2 ** 48 - 1;

/**
 * Builds a UUIDv7 (RFC 9562) from a Unix time in milliseconds and 10 random
 * bytes. UUIDv7 values sort by creation time, which keeps index inserts
 * local and makes IDs roughly chronological.
 */
export function uuidv7(timeMs: number, random: Uint8Array): string {
  if (!Number.isInteger(timeMs) || timeMs < 0 || timeMs > MAX_UUID_TIME) {
    throw new RangeError(`time ${timeMs} does not fit in 48 bits`);
  }
  if (random.length < 10) {
    throw new RangeError(`need 10 random bytes, got ${random.length}`);
  }
  const bytes = new Uint8Array(16);
  let t = timeMs;
  for (let i = 5; i >= 0; i--) {
    bytes[i] = t % 256;
    t = Math.floor(t / 256);
  }
  bytes[6] = 0x70 | (random[0] & 0x0f); // version 7
  bytes[7] = random[1];
  bytes[8] = 0x80 | (random[2] & 0x3f); // RFC 9562 variant
  bytes.set(random.subarray(3, 10), 9);

  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

/** Returns a function that generates UUIDv7 values. */
export function createIdGenerator(
  randomBytes: RandomBytes,
  now: () => number = Date.now,
): () => string {
  return () => uuidv7(now(), randomBytes(10));
}
