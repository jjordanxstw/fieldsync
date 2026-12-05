import { createHttpTransport, type Fetch } from './http-transport';
import { SyncHttpError } from './transport';

function reply(status: number, body: string): Response {
  return new Response(body, { status, headers: { 'Content-Type': 'application/json' } });
}

describe('createHttpTransport', () => {
  it('posts pushes as JSON', async () => {
    const fetchFn = jest.fn<ReturnType<Fetch>, Parameters<Fetch>>(async () =>
      reply(200, '{"results":[],"server_hlc":"1796342400000:00000:server"}'),
    );
    const transport = createHttpTransport('https://sync.example.test/', fetchFn);

    const response = await transport.push({ device_id: 'd', mutations: [] });

    expect(response.server_hlc).toBe('1796342400000:00000:server');
    const [url, init] = fetchFn.mock.calls[0];
    expect(url).toBe('https://sync.example.test/v2/sync/push');
    expect(init).toMatchObject({
      method: 'POST',
      headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
      body: '{"device_id":"d","mutations":[]}',
    });
  });

  it('pulls with the cursor and limit in the query', async () => {
    const fetchFn = jest.fn<ReturnType<Fetch>, Parameters<Fetch>>(async () =>
      reply(200, '{"changes":[],"next_cursor":"","has_more":false,"server_hlc":"x"}'),
    );
    await createHttpTransport('https://sync.example.test', fetchFn).pull('', 100);
    expect(fetchFn.mock.calls[0][0]).toBe(
      'https://sync.example.test/v2/sync/pull?cursor=&limit=100',
    );
  });

  it('turns protocol error bodies into SyncHttpError', async () => {
    const transport = createHttpTransport('https://sync.example.test', async () =>
      reply(422, '{"error":{"code":"clock_drift","message":"too far ahead"}}'),
    );
    const error = await transport.push({ device_id: 'd', mutations: [] }).catch((e) => e);
    expect(error).toBeInstanceOf(SyncHttpError);
    expect(error).toMatchObject({ status: 422, code: 'clock_drift', message: 'too far ahead' });
  });

  it('copes with error responses that are not JSON', async () => {
    const transport = createHttpTransport('https://sync.example.test', async () =>
      reply(502, '<html>Bad gateway</html>'),
    );
    await expect(transport.pull('1', 10)).rejects.toMatchObject({
      name: 'SyncHttpError',
      status: 502,
      code: undefined,
      message: 'server answered 502',
    });
  });

  it('lets network failures through', async () => {
    const transport = createHttpTransport('https://sync.example.test', async () => {
      throw new TypeError('Network request failed');
    });
    await expect(transport.pull('', 10)).rejects.toThrow('Network request failed');
  });

  describe('with access tokens', () => {
    function tokens(values: string[]) {
      return {
        accessToken: jest.fn(async () => values[0]),
        invalidate: jest.fn(() => values.shift()),
      };
    }

    it('sends the access token with every request', async () => {
      const fetchFn = jest.fn<ReturnType<Fetch>, Parameters<Fetch>>(async () =>
        reply(200, '{"changes":[],"next_cursor":"","has_more":false,"server_hlc":"x"}'),
      );
      await createHttpTransport('https://sync.example.test', fetchFn, tokens(['t1'])).pull('', 1);
      expect(fetchFn.mock.calls[0][1]?.headers).toMatchObject({ Authorization: 'Bearer t1' });
    });

    it('retries once with a new token when the server answers 401', async () => {
      const replies = [
        reply(401, '{"error":{"code":"unauthorized","message":"expired"}}'),
        reply(200, '{"results":[],"server_hlc":"x"}'),
      ];
      const fetchFn = jest.fn<ReturnType<Fetch>, Parameters<Fetch>>(async () => replies.shift()!);
      const source = tokens(['old', 'new']);

      await createHttpTransport('https://sync.example.test', fetchFn, source).push({
        device_id: 'd',
        mutations: [],
      });

      expect(source.invalidate).toHaveBeenCalledTimes(1);
      expect(
        fetchFn.mock.calls.map(
          ([, init]) => (init?.headers as Record<string, string>).Authorization,
        ),
      ).toEqual(['Bearer old', 'Bearer new']);
    });

    it('gives up after a second 401', async () => {
      const fetchFn = async () => reply(401, '{"error":{"code":"unauthorized","message":"no"}}');
      const error = await createHttpTransport(
        'https://sync.example.test',
        fetchFn,
        tokens(['a', 'b']),
      )
        .pull('', 1)
        .catch((e: unknown) => e);
      expect(error).toBeInstanceOf(SyncHttpError);
      expect(error).toMatchObject({ status: 401, code: 'unauthorized' });
    });
  });
});
