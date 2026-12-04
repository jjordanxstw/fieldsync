/**
 * The repository is the only way the app writes records. Each write updates
 * the record and appends the matching mutation to the outbox in one SQLite
 * transaction, so the two can never disagree. It also builds the parts of a
 * mutation that depend on what the device has seen: base clocks for
 * review-required fields and set operations for add-wins fields
 * (docs/sync-protocol.md#client-behaviour).
 */
import type { SqlDatabase, SqlExecutor } from '../db/database';
import { emptyState, type RecordState, setItems } from '../domain/merge';
import { type EntityName, lookupField } from '../domain/schema';
import type {
  Base,
  EntityFields,
  EntityRecord,
  FieldValue,
  Mutation,
  MutationValue,
  Op,
  SetOperation,
} from '../domain/types';
import { type ValidationError, validateMutation } from '../domain/validation';
import type { HybridLogicalClock } from '../sync/hlc';
import { countConflicts, listConflicts, type OpenConflict } from './conflicts';
import {
  appendToOutbox,
  countOutbox,
  countRejected,
  discardRejected,
  listRejected,
  type RejectedMutation,
  requeueRejected,
} from './outbox';
import {
  applyWriteToRecord,
  type ListOptions,
  listRecords,
  readRecord,
  readState,
} from './records';
import { setSyncState } from './sync-state';

/** Nullable fields, and sets that are never null but start empty. */
type OptionalKeys<T> = {
  [K in keyof T]-?: null extends T[K] ? K : T[K] extends readonly string[] ? K : never;
}[keyof T];

/** Fields for creating a record: optional fields may be left out. */
export type CreateInput<E extends EntityName> = Omit<
  EntityFields[E],
  OptionalKeys<EntityFields[E]>
> &
  Partial<Pick<EntityFields[E], OptionalKeys<EntityFields[E]>>>;

/** Fields to change on an existing record. */
export type UpdateInput<E extends EntityName> = Partial<EntityFields[E]>;

/** Thrown when a write would produce a mutation the server would reject. */
export class InvalidWriteError extends Error {
  readonly error: ValidationError;

  constructor(error: ValidationError) {
    super(error.field === undefined ? error.message : `${error.field} ${error.message}`);
    this.name = 'InvalidWriteError';
    this.error = error;
  }
}

/** Thrown when resolving a conflict that is not open on this device. */
export class NoOpenConflictError extends Error {
  constructor(entity: EntityName, id: string, field: string) {
    super(`${entity} ${id} has no open conflict on ${field}`);
    this.name = 'NoOpenConflictError';
  }
}

/** Thrown when updating a record that does not exist on this device. */
export class RecordNotFoundError extends Error {
  constructor(entity: EntityName, id: string) {
    super(`${entity} ${id} does not exist`);
    this.name = 'RecordNotFoundError';
  }
}

export interface RepositoryOptions {
  db: SqlDatabase;
  clock: HybridLogicalClock;
  /** Generates record and mutation IDs (UUIDv7). */
  newId: () => string;
  /** Wall clock for outbox bookkeeping; defaults to the system clock. */
  now?: () => Date;
}

function definedFields(input: object): Record<string, FieldValue> {
  const fields: Record<string, FieldValue> = {};
  for (const [name, value] of Object.entries(input)) {
    if (value !== undefined) {
      fields[name] = value as FieldValue;
    }
  }
  return fields;
}

function sameValue(a: FieldValue, b: FieldValue): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

/**
 * Turns the new value of an add-wins set into a set operation against the
 * items this device has, with the addition tags of the removed items as the
 * base. Returns `null` if nothing changes. A value that is not a list is
 * passed through, so validation reports it.
 */
function setOperation(
  state: RecordState,
  name: string,
  value: FieldValue,
): { operation: MutationValue; base: string[] } | null {
  if (value !== null && !Array.isArray(value)) {
    return { operation: value, base: [] };
  }
  const next = [...new Set(value ?? [])];
  const tags = Object.hasOwn(state.itemTags, name) ? state.itemTags[name] : undefined;
  const current = setItems(tags);
  const add = next.filter((item) => !current.includes(item));
  const remove = current.filter((item) => !next.includes(item));
  if (add.length + remove.length === 0) {
    return null;
  }
  const operation: SetOperation = {
    ...(add.length > 0 ? { add } : {}),
    ...(remove.length > 0 ? { remove } : {}),
  };
  const base = [...new Set(remove.flatMap((item) => tags?.get(item) ?? []))].sort();
  return { operation, base };
}

/**
 * The base clocks of a review-required field: the HLC of the value shown,
 * and when resolving a conflict also the HLC of every candidate.
 */
function reviewBase(state: RecordState, name: string, resolving: boolean): string[] {
  const hlcs = new Set<string>();
  if (Object.hasOwn(state.clocks, name)) {
    hlcs.add(state.clocks[name]);
  }
  if (resolving && Object.hasOwn(state.conflicts, name)) {
    state.conflicts[name].forEach((c) => hlcs.add(c.hlc));
  }
  return [...hlcs].sort();
}

export class Repository {
  private readonly db: SqlDatabase;
  private readonly clock: HybridLogicalClock;
  private readonly newId: () => string;
  private readonly now: () => Date;

  constructor(options: RepositoryOptions) {
    this.db = options.db;
    this.clock = options.clock;
    this.newId = options.newId;
    this.now = options.now ?? (() => new Date());
  }

  /** Creates a record and queues its `create` mutation. */
  async create<E extends EntityName>(entity: E, input: CreateInput<E>): Promise<EntityRecord<E>> {
    const id = this.newId();
    await this.db.transaction(async (tx) => {
      await this.write(tx, 'create', entity, id, definedFields(input));
    });
    return (await this.get(entity, id))!;
  }

  /**
   * Changes fields of a record and queues an `update` mutation holding only
   * the fields whose values changed. Does nothing if no value changed.
   */
  async update<E extends EntityName>(
    entity: E,
    id: string,
    input: UpdateInput<E>,
  ): Promise<EntityRecord<E>> {
    await this.db.transaction(async (tx) => {
      const current = (await readRecord(tx, entity, id)) as Record<string, FieldValue> | null;
      if (current === null) {
        throw new RecordNotFoundError(entity, id);
      }
      // Add-wins sets always go through: the set operation is computed
      // against the item tags, and dropped if nothing changes.
      const changed = Object.fromEntries(
        Object.entries(definedFields(input)).filter(
          ([name, value]) =>
            lookupField(entity, name)?.policy === 'add_wins' ||
            !Object.hasOwn(current, name) ||
            !sameValue(current[name], value),
        ),
      );
      if (Object.keys(changed).length > 0) {
        await this.write(tx, 'update', entity, id, changed);
      }
    });
    return (await this.get(entity, id))!;
  }

  /**
   * Resolves the open conflict of a review-required field with the chosen
   * value: an update whose base lists every candidate, so it replaces all of
   * them (docs/sync-protocol.md#review-required-fields). It is written even
   * if the value equals the one shown.
   */
  async resolveConflict<E extends EntityName>(
    entity: E,
    id: string,
    field: string,
    value: FieldValue,
  ): Promise<EntityRecord<E>> {
    await this.db.transaction(async (tx) => {
      const state = await readState(tx, entity, id);
      if (state === null) {
        throw new RecordNotFoundError(entity, id);
      }
      if (!Object.hasOwn(state.conflicts, field)) {
        throw new NoOpenConflictError(entity, id, field);
      }
      await this.write(tx, 'update', entity, id, { [field]: value }, field);
    });
    return (await this.get(entity, id))!;
  }

  /** Reads one record, or `null` if it does not exist. */
  get<E extends EntityName>(entity: E, id: string): Promise<EntityRecord<E> | null> {
    return readRecord(this.db, entity, id);
  }

  /** Lists records of an entity. */
  list<E extends EntityName>(entity: E, options?: ListOptions): Promise<EntityRecord<E>[]> {
    return listRecords(this.db, entity, options);
  }

  /** Number of local changes waiting to be pushed. */
  pendingCount(): Promise<number> {
    return countOutbox(this.db);
  }

  /** Open conflicts that need a person to choose a value. */
  conflicts(): Promise<OpenConflict[]> {
    return listConflicts(this.db);
  }

  /** Number of open conflicts. */
  conflictCount(): Promise<number> {
    return countConflicts(this.db);
  }

  /** Changes the server rejected, oldest first. */
  rejected(): Promise<RejectedMutation[]> {
    return listRejected(this.db);
  }

  /** Number of rejected changes waiting for review. */
  rejectedCount(): Promise<number> {
    return countRejected(this.db);
  }

  /** Queues a rejected change again, unchanged, for the next sync. */
  retryRejected(mutationId: string): Promise<boolean> {
    return this.db.transaction((tx) => requeueRejected(tx, mutationId, this.now().toISOString()));
  }

  /**
   * Forgets a rejected change. Its values stay on this device until a newer
   * edit replaces them.
   */
  discardRejected(mutationId: string): Promise<boolean> {
    return discardRejected(this.db, mutationId);
  }

  /**
   * Builds, validates and applies a mutation, and queues it. `input` holds
   * new values; add-wins sets become set operations and review-required
   * fields get base clocks. `resolving` names a field whose conflict this
   * write resolves. Does nothing if no field would change.
   */
  private async write(
    tx: SqlExecutor,
    op: Op,
    entity: EntityName,
    entityId: string,
    input: Record<string, FieldValue>,
    resolving: string | null = null,
  ): Promise<void> {
    const state = (await readState(tx, entity, entityId)) ?? emptyState();
    const fields: Record<string, MutationValue> = {};
    const base: Base = {};
    for (const [name, value] of Object.entries(input)) {
      const field = lookupField(entity, name);
      if (field?.policy === 'add_wins') {
        const set = setOperation(state, name, value);
        if (set !== null) {
          fields[name] = set.operation;
          if (set.base.length > 0) {
            base[name] = set.base;
          }
        }
        continue;
      }
      // Unknown fields pass through, so validation reports them.
      fields[name] = value;
      if (op === 'update' && field?.policy === 'review_required') {
        base[name] = reviewBase(state, name, resolving === name);
      }
    }
    if (Object.keys(fields).length === 0) {
      return;
    }

    const candidate: Mutation = {
      id: this.newId(),
      entity,
      entity_id: entityId,
      op,
      hlc: this.clock.now(),
      fields,
      ...(Object.keys(base).length > 0 ? { base } : {}),
    };
    const result = validateMutation(candidate);
    if (!result.ok) {
      throw new InvalidWriteError(result.error);
    }
    const mutation = result.mutation;
    await applyWriteToRecord(tx, entity, entityId, mutation);
    await appendToOutbox(tx, mutation, this.now().toISOString());
    await setSyncState(tx, 'hlc_last', mutation.hlc);
  }
}
