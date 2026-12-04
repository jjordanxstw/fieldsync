/**
 * The repository is the only way the app writes records. Each write updates
 * the record and appends the matching mutation to the outbox in one SQLite
 * transaction, so the two can never disagree.
 */
import type { SqlDatabase, SqlExecutor } from '../db/database';
import type { EntityName } from '../domain/schema';
import type { EntityFields, EntityRecord, FieldValue, Mutation, Op } from '../domain/types';
import { type ValidationError, validateMutation } from '../domain/validation';
import type { HybridLogicalClock } from '../sync/hlc';
import { appendToOutbox, countOutbox } from './outbox';
import { applyFields, type ListOptions, listRecords, readRecord } from './records';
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
      const changed = Object.fromEntries(
        Object.entries(definedFields(input)).filter(
          ([name, value]) => !Object.hasOwn(current, name) || !sameValue(current[name], value),
        ),
      );
      if (Object.keys(changed).length > 0) {
        await this.write(tx, 'update', entity, id, changed);
      }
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

  private async write(
    tx: SqlExecutor,
    op: Op,
    entity: EntityName,
    entityId: string,
    fields: Record<string, FieldValue>,
  ): Promise<void> {
    const candidate: Mutation = {
      id: this.newId(),
      entity,
      entity_id: entityId,
      op,
      hlc: this.clock.now(),
      fields,
    };
    const result = validateMutation(candidate);
    if (!result.ok) {
      throw new InvalidWriteError(result.error);
    }
    const mutation = result.mutation;
    await applyFields(
      tx,
      entity,
      entityId,
      mutation.fields as Record<string, FieldValue>,
      mutation.hlc,
    );
    await appendToOutbox(tx, mutation, this.now().toISOString());
    await setSyncState(tx, 'hlc_last', mutation.hlc);
  }
}
