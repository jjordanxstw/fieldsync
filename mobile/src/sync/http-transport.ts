import {
  type PullResponse,
  type PushRequest,
  type PushResponse,
  SyncHttpError,
  type SyncTransport,
} from './transport';

/** The subset of `fetch` the transport needs. */
export type Fetch = (url: string, init?: RequestInit) => Promise<Response>;

/** Talks to a fieldsync server over HTTP. `baseUrl` has no trailing slash. */
export function createHttpTransport(baseUrl: string, fetchFn: Fetch = fetch): SyncTransport {
  const root = baseUrl.replace(/\/+$/, '');

  async function request<T>(path: string, init?: RequestInit): Promise<T> {
    const response = await fetchFn(`${root}${path}`, {
      ...init,
      headers: { Accept: 'application/json', ...init?.headers },
    });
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
      return request<PushResponse>('/v1/sync/push', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      });
    },
    pull(cursor: string, limit: number) {
      const query = new URLSearchParams({ cursor, limit: String(limit) });
      return request<PullResponse>(`/v1/sync/pull?${query.toString()}`);
    },
  };
}
