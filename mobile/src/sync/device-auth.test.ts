import {
  DeviceAuth,
  EnrollmentError,
  memorySecretStore,
  NotEnrolledError,
  SECRET_KEY,
} from './device-auth';
import type { Fetch } from './http-transport';

const deviceId = '01a23933-6800-7000-8000-0000000000a1';

function reply(status: number, body: object | string): Response {
  return new Response(typeof body === 'string' ? body : JSON.stringify(body), { status });
}

function setup(responses: Response[], secrets = memorySecretStore()) {
  const fetchFn = jest.fn<ReturnType<Fetch>, Parameters<Fetch>>(async () => {
    const next = responses.shift();
    if (next === undefined) {
      throw new TypeError('Network request failed');
    }
    return next;
  });
  const time = { now: 1_000_000 };
  const auth = new DeviceAuth({
    baseUrl: 'https://sync.example.test/',
    deviceId,
    secrets,
    fetchFn,
    now: () => time.now,
  });
  return { auth, fetchFn, secrets, time };
}

describe('DeviceAuth', () => {
  it('enrolls, keeps the secret and reuses the first token', async () => {
    const { auth, fetchFn, secrets } = setup([
      reply(201, { device_secret: 's3cret', access_token: 'token-1', expires_in: 900 }),
    ]);
    expect(await auth.isEnrolled()).toBe(false);

    await auth.enroll('7KQF-9M2X-T4BD');

    expect(await secrets.get(SECRET_KEY)).toBe('s3cret');
    expect(await auth.isEnrolled()).toBe(true);
    expect(await auth.accessToken()).toBe('token-1');
    const [url, init] = fetchFn.mock.calls[0];
    expect(url).toBe('https://sync.example.test/v2/devices/register');
    expect(JSON.parse(String(init?.body))).toEqual({
      device_id: deviceId,
      enrollment_code: '7KQF-9M2X-T4BD',
    });
    expect(fetchFn).toHaveBeenCalledTimes(1);
  });

  it('renews the token with the secret shortly before it expires, or after invalidate', async () => {
    const { auth, fetchFn, time } = setup(
      [
        reply(200, { access_token: 'token-2', expires_in: 900 }),
        reply(200, { access_token: 'token-3', expires_in: 900 }),
        reply(200, { access_token: 'token-4', expires_in: 900 }),
      ],
      memorySecretStore({ [SECRET_KEY]: 's3cret' }),
    );

    expect(await auth.accessToken()).toBe('token-2');
    expect(JSON.parse(String(fetchFn.mock.calls[0][1]?.body))).toEqual({
      device_id: deviceId,
      device_secret: 's3cret',
    });
    time.now += 869_000;
    expect(await auth.accessToken()).toBe('token-2');
    time.now += 2_000; // within 30 seconds of expiry
    expect(await auth.accessToken()).toBe('token-3');
    auth.invalidate();
    expect(await auth.accessToken()).toBe('token-4');
  });

  it('reports why enrollment failed', async () => {
    const cases: [Response | undefined, string][] = [
      [
        reply(401, { error: { code: 'invalid_enrollment_code', message: 'x' } }),
        'invalid_enrollment_code',
      ],
      [reply(409, { error: { code: 'device_exists', message: 'x' } }), 'device_exists'],
      [reply(429, { error: { code: 'rate_limited', message: 'x' } }), 'rate_limited'],
      [reply(500, 'oops'), 'server_error'],
      [reply(201, { access_token: 't', expires_in: 900 }), 'server_error'],
      [undefined, 'unreachable'],
    ];
    for (const [response, code] of cases) {
      const { auth } = setup(response === undefined ? [] : [response]);
      const error = await auth.enroll('7KQF-9M2X-T4BD').catch((e: unknown) => e);
      expect(error).toBeInstanceOf(EnrollmentError);
      expect((error as EnrollmentError).code).toBe(code);
      expect(await auth.isEnrolled()).toBe(false);
    }
  });

  it('needs enrolling again when there is no secret or the server refuses it', async () => {
    await expect(setup([]).auth.accessToken()).rejects.toBeInstanceOf(NotEnrolledError);
    const refused = setup(
      [reply(401, { error: { code: 'invalid_credentials', message: 'x' } })],
      memorySecretStore({ [SECRET_KEY]: 'old' }),
    );
    await expect(refused.auth.accessToken()).rejects.toBeInstanceOf(NotEnrolledError);
    const broken = setup([reply(503, 'down')], memorySecretStore({ [SECRET_KEY]: 's' }));
    await expect(broken.auth.accessToken()).rejects.toThrow('status 503');
  });
});
