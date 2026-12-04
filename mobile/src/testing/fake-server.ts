/**
 * An in-memory server that follows docs/sync-protocol.md closely enough for
 * client tests: it deduplicates mutation IDs, validates mutations, runs the
 * server-side checks, merges writes with the same rules as the real server
 * (conflicts and add-wins sets included) and keeps a change log with
 * cursors. The real server is tested against PostgreSQL in Go.
 */
import { applyWrite, emptyState, isEmptyEffect, type RecordState } from '../domain/merge';
import { entity as entityDef, lookupEntity } from '../domain/schema';
import type { Candidate, Change, FieldValue, Mutation } from '../domain/types';
import { type ValidationError, validateMutation } from '../domain/validation';
import { HybridLogicalClock, parseHlc } from '../sync/hlc';
import type {
  PullResponse,
  PushRequest,
  PushResponse,
  PushResultItem,
  SyncTransport,
} from '../sync/transport';

export class FakeSyncServer implements SyncTransport {
  /** The change log; index + 1 is the sequence number. */
  readonly log: Change[] = [];
  readonly records = new Map<string, RecordState>();
  /** Every mutation applied, in the order it arrived. */
  readonly appliedMutations: Mutation[] = [];
  pushCount = 0;
  pullCount = 0;
  private readonly applied = new Set<string>();
  private readonly clock: HybridLogicalClock;

  constructor(physicalClock: () => number = Date.now) {
    this.clock = new HybridLogicalClock('server', { physicalClock });
  }

  async push(request: PushRequest): Promise<PushResponse> {
    this.pushCount++;
    // Round-trip through JSON, as the network would.
    const mutations = JSON.parse(JSON.stringify(request.mutations)) as unknown[];
    const results = mutations.map((raw) => this.pushOne(request.device_id, raw));
    return { results, server_hlc: this.clock.now() };
  }

  async pull(cursor: string, limit: number): Promise<PullResponse> {
    this.pullCount++;
    const after = cursor === '' ? 0 : Number(cursor);
    const page = this.log.slice(after, after + limit);
    return JSON.parse(
      JSON.stringify({
        changes: page,
        next_cursor: page.length === 0 ? cursor : String(after + page.length),
        has_more: after + page.length < this.log.length,
        server_hlc: this.clock.now(),
      }),
    ) as PullResponse;
  }

  /** The stored values of every record of an entity, keyed by ID. */
  snapshot(entity: string): Map<string, Record<string, FieldValue>> {
    const out = new Map<string, Record<string, FieldValue>>();
    for (const [key, record] of this.records) {
      const [name, id] = key.split('/');
      if (name === entity) {
        out.set(id, record.values);
      }
    }
    return out;
  }

  /** The open conflicts of every record of an entity, keyed by ID. */
  conflictSnapshot(entity: string): Map<string, Record<string, Candidate[]>> {
    const out = new Map<string, Record<string, Candidate[]>>();
    for (const [key, record] of this.records) {
      const [name, id] = key.split('/');
      if (name === entity && Object.keys(record.conflicts).length > 0) {
        out.set(id, record.conflicts);
      }
    }
    return out;
  }

  private pushOne(deviceId: string, raw: unknown): PushResultItem {
    const id = (raw as { id?: unknown })?.id;
    const mutationId = typeof id === 'string' ? id : undefined;
    if (mutationId !== undefined && this.applied.has(mutationId)) {
      return { mutation_id: mutationId, status: 'duplicate' };
    }
    const reject = (error: ValidationError): PushResultItem => ({
      ...(mutationId === undefined ? {} : { mutation_id: mutationId }),
      status: 'rejected',
      error,
    });

    const result = validateMutation(raw);
    if (!result.ok) {
      return reject(result.error);
    }
    const m = result.mutation;
    if (parseHlc(m.hlc).node !== deviceId) {
      return reject({ code: 'invalid_hlc', field: 'hlc', message: 'node must be the device ID' });
    }
    this.clock.recv(m.hlc);
    const key = `${m.entity}/${m.entity_id}`;
    const existing = this.records.get(key);
    if (m.op === 'create' && existing !== undefined) {
      return reject({ code: 'already_exists', message: 'record exists' });
    }
    if (m.op === 'update' && existing === undefined) {
      return reject({ code: 'not_found', message: 'record does not exist' });
    }
    if (m.op === 'create') {
      for (const field of lookupEntity(m.entity)?.fields ?? []) {
        const target = m.fields[field.name];
        if (field.type === 'ref' && !this.records.has(`${field.ref}/${String(target)}`)) {
          return reject({ code: 'invalid_reference', field: field.name, message: 'missing' });
        }
      }
    }

    const record = existing ?? emptyState();
    const effect = applyWrite(entityDef(m.entity), record, m);
    this.records.set(key, record);
    this.applied.add(m.id);
    this.appliedMutations.push(m);
    if (!isEmptyEffect(effect)) {
      this.log.push({
        mutation_id: m.id,
        entity: m.entity,
        entity_id: m.entity_id,
        op: m.op,
        hlc: m.hlc,
        fields: effect.fields,
        ...(Object.keys(effect.base).length > 0 ? { base: effect.base } : {}),
        ...(Object.keys(effect.conflicts).length > 0 ? { conflicts: effect.conflicts } : {}),
      });
    }
    return { mutation_id: m.id, status: 'applied' };
  }
}
