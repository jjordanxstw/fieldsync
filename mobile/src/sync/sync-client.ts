/**
 * The sync client: pushes the outbox, then pulls and applies server changes,
 * as described in docs/sync-protocol.md#client-behaviour.
 */
import { moveToRejected, type OutboxEntry, peekOutbox, removeFromOutbox } from '../data/outbox';
import { applyFields } from '../data/records';
import { getSyncState, setSyncState } from '../data/sync-state';
import type { SqlDatabase, SqlExecutor } from '../db/database';
import { lookupEntity } from '../domain/schema';
import type { FieldValue } from '../domain/types';
import type { HybridLogicalClock } from './hlc';
import type { PushResponse, SyncTransport } from './transport';

export interface SyncClientOptions {
  db: SqlDatabase;
  transport: SyncTransport;
  clock: HybridLogicalClock;
  deviceId: string;
  /** Mutations per push request, 1 to 200. */
  pushBatchSize?: number;
  /** Changes per pull request, 1 to 500. */
  pullPageSize?: number;
  /** Wall clock for bookkeeping; defaults to the system clock. */
  now?: () => Date;
}

/** What one sync run did. */
export interface SyncReport {
  /** Mutations the server applied now or had applied before. */
  pushed: number;
  /** Mutations the server rejected; they moved to the rejected list. */
  rejected: number;
  /** Changes pulled and applied. */
  pulled: number;
}

/** The server's reply does not follow the protocol. */
export class SyncProtocolError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'SyncProtocolError';
  }
}

export class SyncClient {
  private readonly db: SqlDatabase;
  private readonly transport: SyncTransport;
  private readonly clock: HybridLogicalClock;
  private readonly deviceId: string;
  private readonly pushBatchSize: number;
  private readonly pullPageSize: number;
  private readonly now: () => Date;
  private running: Promise<SyncReport> | null = null;

  constructor(options: SyncClientOptions) {
    this.db = options.db;
    this.transport = options.transport;
    this.clock = options.clock;
    this.deviceId = options.deviceId;
    this.pushBatchSize = clamp(options.pushBatchSize ?? 100, 1, 200);
    this.pullPageSize = clamp(options.pullPageSize ?? 100, 1, 500);
    this.now = options.now ?? (() => new Date());
  }

  /**
   * Pushes every pending mutation, then pulls every new change. If a sync is
   * already running, returns that run instead of starting another. Errors
   * (network, server, protocol) leave the outbox and cursor consistent, so the
   * next run continues where this one stopped.
   */
  sync(): Promise<SyncReport> {
    if (this.running === null) {
      this.running = this.run().finally(() => {
        this.running = null;
      });
    }
    return this.running;
  }

  private async run(): Promise<SyncReport> {
    const { pushed, rejected } = await this.push();
    const pulled = await this.pull();
    return { pushed, rejected, pulled };
  }

  /** Pushes the outbox in batches, oldest first. */
  async push(): Promise<{ pushed: number; rejected: number }> {
    let pushed = 0;
    let rejected = 0;
    for (;;) {
      const entries = await peekOutbox(this.db, this.pushBatchSize);
      if (entries.length === 0) {
        return { pushed, rejected };
      }
      const response = await this.transport.push({
        device_id: this.deviceId,
        mutations: entries.map((e) => e.mutation),
      });
      checkPushResponse(entries, response);
      const at = this.now().toISOString();
      await this.db.transaction(async (tx) => {
        const done: number[] = [];
        for (const [i, result] of response.results.entries()) {
          if (result.status === 'rejected') {
            await moveToRejected(
              tx,
              entries[i],
              result.error ?? { code: 'invalid_mutation', message: 'rejected without a reason' },
              at,
            );
            rejected++;
          } else {
            done.push(entries[i].seq);
            pushed++;
          }
        }
        await removeFromOutbox(tx, done);
        await this.observe(tx, [response.server_hlc]);
      });
    }
  }

  /**
   * Pulls changes page by page. Each page is applied in one transaction that
   * also saves the cursor, so an interrupted pull resumes after the last page
   * that was fully applied.
   */
  async pull(): Promise<number> {
    let pulled = 0;
    let cursor = (await getSyncState(this.db, 'pull_cursor')) ?? '';
    for (;;) {
      const page = await this.transport.pull(cursor, this.pullPageSize);
      if (!Array.isArray(page.changes) || typeof page.next_cursor !== 'string') {
        throw new SyncProtocolError('pull response is missing changes or next_cursor');
      }
      await this.db.transaction(async (tx) => {
        for (const change of page.changes) {
          // Entity types added by a newer server are skipped, not fatal.
          if (lookupEntity(change.entity) !== undefined) {
            const fields = change.fields as Record<string, FieldValue>;
            await applyFields(tx, change.entity, change.entity_id, fields, change.hlc);
          }
        }
        await this.observe(tx, [...page.changes.map((c) => c.hlc), page.server_hlc]);
        await setSyncState(tx, 'pull_cursor', page.next_cursor);
      });
      pulled += page.changes.length;
      cursor = page.next_cursor;
      if (!page.has_more) {
        return pulled;
      }
    }
  }

  /**
   * Merges received timestamps into the clock, so later local writes are
   * ordered after everything this device has seen, and saves the clock.
   */
  private async observe(tx: SqlExecutor, hlcs: readonly string[]): Promise<void> {
    for (const hlc of hlcs) {
      this.clock.recv(hlc);
    }
    await setSyncState(tx, 'hlc_last', this.clock.last());
  }
}

function checkPushResponse(entries: readonly OutboxEntry[], response: PushResponse): void {
  if (!Array.isArray(response.results) || response.results.length !== entries.length) {
    throw new SyncProtocolError(
      `push sent ${entries.length} mutations but got ${response.results?.length ?? 0} results`,
    );
  }
  response.results.forEach((result, i) => {
    const id = result.mutation_id;
    if (id !== undefined && id !== entries[i].mutation.id) {
      throw new SyncProtocolError(
        `result ${i} is for mutation ${id}, not ${entries[i].mutation.id}`,
      );
    }
    if (!['applied', 'duplicate', 'rejected'].includes(result.status)) {
      throw new SyncProtocolError(`result ${i} has unknown status ${String(result.status)}`);
    }
  });
}

function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, Math.floor(value)));
}
