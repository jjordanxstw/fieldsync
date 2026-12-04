/**
 * Wire types of the sync protocol (docs/sync-protocol.md#endpoints) and the
 * transport interface the sync client talks through. Tests replace the HTTP
 * transport with an in-memory server.
 */
import type { Change, Mutation } from '../domain/types';
import type { ValidationError } from '../domain/validation';

export interface PushRequest {
  device_id: string;
  mutations: Mutation[];
}

export interface PushResultItem {
  mutation_id?: string;
  status: 'applied' | 'duplicate' | 'rejected';
  error?: ValidationError;
}

export interface PushResponse {
  results: PushResultItem[];
  server_hlc: string;
}

export interface PullResponse {
  changes: Change[];
  next_cursor: string;
  has_more: boolean;
  server_hlc: string;
}

export interface SyncTransport {
  push(request: PushRequest): Promise<PushResponse>;
  pull(cursor: string, limit: number): Promise<PullResponse>;
}

/** The server answered with an error status. */
export class SyncHttpError extends Error {
  readonly status: number;
  /** Request-level error code, such as `clock_drift`, if the body had one. */
  readonly code: string | undefined;

  constructor(status: number, code: string | undefined, message: string) {
    super(message);
    this.name = 'SyncHttpError';
    this.status = status;
    this.code = code;
  }
}
