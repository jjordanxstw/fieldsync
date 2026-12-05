import type { TokenSource } from './device-auth';
import {
  type PullResponse,
  type PushRequest,
  type PushResponse,
  SyncHttpError,
  type SyncTransport,
} from './transport';

/** The subset of `fetch` the transport needs. */
export type Fetch = (url: string, init?: RequestInit) => Promise<Response>;

/**
 * Talks to a fieldsync server over HTTP. With `tokens`, every request carries
 * an access token, and a request the server answers with 401 is retried once
 * with a new token.
 */
export function createHttpTransport(
  baseUrl: string,
  fetchFn: Fetch = fetch,
  tokens?: TokenSource,
): SyncTransport {
  const root = baseUrl.replace(/\/+$/, '');

  const send = async (path: string, init?: RequestInit): Promise<Response> => {
    const auth: Record<string, string> =
      tokens === undefined ? {} : { Authorization: `Bearer ${await tokens.accessToken()}` };
    return fetchFn(`${root}${path}`, {
      ...init,
      headers: { Accept: 'application/json', ...init?.headers, ...auth },
    });
  };

  async function request<T>(path: string, init?: RequestInit): Promise<T> {
    let response = await send(path, init);
    if (response.status === 401 && tokens !== undefined) {
      tokens.invalidate();
      response = await send(path, init);
    }
    const text = await response.text();
    if (!response.ok) {
      let code: string | undefined;
      let message = `server answered ${response.status}`;
      try {
        const body = JSON.parse(text) as { error?: { code?: string; message?: string } };
        code = body.error?.code;
        message = body.error?.message ?? message;
      } catch {
        // Not a protocol error body (for example a proxy error page).
      }
      throw new SyncHttpError(response.status, code, message);
    }
    return JSON.parse(text) as T;
  }

  return {
    push(body: PushRequest) {
      return request<PushResponse>('/v2/sync/push', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      });
    },
    pull(cursor: string, limit: number) {
      const query = new URLSearchParams({ cursor, limit: String(limit) });
      return request<PullResponse>(`/v2/sync/pull?${query.toString()}`);
    },
  };
}
