/**
 * Device credentials (docs/sync-protocol.md#authentication): the device
 * enrolls once with a code a person types in, keeps the device secret in
 * secure storage, and exchanges it for short-lived access tokens.
 */
import type { Fetch } from './http-transport';

/** Secure key-value storage; expo-secure-store in the app, memory in tests. */
export interface SecretStore {
  get(key: string): Promise<string | null>;
  set(key: string, value: string): Promise<void>;
}

/** Why enrollment failed. */
export type EnrollmentErrorCode =
  'invalid_enrollment_code' | 'device_exists' | 'rate_limited' | 'unreachable' | 'server_error';

export class EnrollmentError extends Error {
  readonly code: EnrollmentErrorCode;

  constructor(code: EnrollmentErrorCode, message: string) {
    super(message);
    this.name = 'EnrollmentError';
    this.code = code;
  }
}

/** The device has no secret yet, or the server no longer accepts it. */
export class NotEnrolledError extends Error {
  constructor(message = 'this device is not enrolled') {
    super(message);
    this.name = 'NotEnrolledError';
  }
}

/** Gives the sync transport access tokens. */
export interface TokenSource {
  /** A valid access token, fetched with the device secret if needed. */
  accessToken(): Promise<string>;
  /** Forgets the cached token, after the server refused it. */
  invalidate(): void;
}

/** What the UI needs to enroll the device. */
export interface Enrollment {
  isEnrolled(): Promise<boolean>;
  enroll(code: string): Promise<void>;
}

export const SECRET_KEY = 'fieldsync.device_secret';

/** Tokens are renewed this long before they expire. */
const RENEW_MARGIN_MS = 30_000;

export interface DeviceAuthOptions {
  /** Server URL without a trailing slash. */
  baseUrl: string;
  deviceId: string;
  secrets: SecretStore;
  fetchFn?: Fetch;
  now?: () => number;
}

interface TokenReply {
  access_token: string;
  expires_in: number;
  device_secret?: string;
}

export class DeviceAuth implements TokenSource, Enrollment {
  private readonly root: string;
  private readonly deviceId: string;
  private readonly secrets: SecretStore;
  private readonly fetchFn: Fetch;
  private readonly now: () => number;
  private token: { value: string; expiresAt: number } | null = null;

  constructor(options: DeviceAuthOptions) {
    this.root = options.baseUrl.replace(/\/+$/, '');
    this.deviceId = options.deviceId;
    this.secrets = options.secrets;
    this.fetchFn = options.fetchFn ?? fetch;
    this.now = options.now ?? Date.now;
  }

  async isEnrolled(): Promise<boolean> {
    return (await this.secrets.get(SECRET_KEY)) !== null;
  }

  /** Registers the device with an enrollment code and keeps its secret. */
  async enroll(code: string): Promise<void> {
    let response: Response;
    try {
      response = await this.post('/v2/devices/register', {
        device_id: this.deviceId,
        enrollment_code: code,
      });
    } catch {
      throw new EnrollmentError('unreachable', 'the server could not be reached');
    }
    const body = await readJson(response);
    if (response.status !== 201) {
      const errorCode = (body as { error?: { code?: string } }).error?.code;
      if (
        errorCode === 'invalid_enrollment_code' ||
        errorCode === 'device_exists' ||
        errorCode === 'rate_limited'
      ) {
        throw new EnrollmentError(errorCode, `enrollment failed: ${errorCode}`);
      }
      throw new EnrollmentError('server_error', `enrollment failed with status ${response.status}`);
    }
    const reply = body as TokenReply;
    if (typeof reply.device_secret !== 'string' || typeof reply.access_token !== 'string') {
      throw new EnrollmentError('server_error', 'the server sent no device secret');
    }
    await this.secrets.set(SECRET_KEY, reply.device_secret);
    this.keep(reply);
  }

  async accessToken(): Promise<string> {
    if (this.token !== null && this.now() < this.token.expiresAt - RENEW_MARGIN_MS) {
      return this.token.value;
    }
    const secret = await this.secrets.get(SECRET_KEY);
    if (secret === null) {
      throw new NotEnrolledError();
    }
    const response = await this.post('/v2/devices/token', {
      device_id: this.deviceId,
      device_secret: secret,
    });
    const body = await readJson(response);
    if (response.status === 401) {
      throw new NotEnrolledError('the server no longer accepts this device; enroll it again');
    }
    if (response.status !== 200 || typeof (body as TokenReply).access_token !== 'string') {
      throw new Error(`could not get an access token: status ${response.status}`);
    }
    return this.keep(body as TokenReply);
  }

  invalidate(): void {
    this.token = null;
  }

  private keep(reply: TokenReply): string {
    this.token = { value: reply.access_token, expiresAt: this.now() + reply.expires_in * 1000 };
    return reply.access_token;
  }

  private post(path: string, body: object): Promise<Response> {
    return this.fetchFn(`${this.root}${path}`, {
      method: 'POST',
      headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
  }
}

async function readJson(response: Response): Promise<unknown> {
  try {
    return JSON.parse(await response.text()) as unknown;
  } catch {
    return {};
  }
}

/** A secret store in memory, for tests and previews. */
export function memorySecretStore(initial: Record<string, string> = {}): SecretStore {
  const values = new Map(Object.entries(initial));
  return {
    get: async (key) => values.get(key) ?? null,
    set: async (key, value) => {
      values.set(key, value);
    },
  };
}
