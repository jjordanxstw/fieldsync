/**
 * The synced entities, their fields and conflict policies, as specified in
 * docs/sync-protocol.md#data-model. The server defines the same schema in
 * server/internal/domain; the shared mutation vectors keep the two in step.
 */

export type FieldType =
  'string' | 'enum' | 'integer' | 'decimal' | 'date' | 'timestamp' | 'string_set' | 'ref';

/**
 * Conflict policy of a field (docs/sync-protocol.md#conflict-policies):
 * `lww` takes the newest write, `immutable` fields can only be set at
 * creation, `review_required` fields keep concurrent values as an open
 * conflict for a person to resolve, and `add_wins` sets merge additions from
 * every device.
 */
export type Policy = 'lww' | 'immutable' | 'review_required' | 'add_wins';

export type EntityName = 'patient' | 'visit' | 'vitals' | 'note';

export interface FieldDef {
  /** Field name in mutations, and column name in the local database. */
  readonly name: string;
  readonly type: FieldType;
  readonly required: boolean;
  readonly policy: Policy;
  /** Length bounds of `string` values, in code points. */
  readonly minLength?: number;
  readonly maxLength?: number;
  /** Inclusive bounds of `integer` and `decimal` values. */
  readonly min?: number;
  readonly max?: number;
  /** Allowed `enum` values. */
  readonly values?: readonly string[];
  /** Entity that a `ref` field points to. */
  readonly ref?: EntityName;
}

export interface EntityDef {
  readonly name: EntityName;
  /** Local table holding the entity's records. */
  readonly table: string;
  /** Fields in schema order. */
  readonly fields: readonly FieldDef[];
}

/** Limits on `string_set` values. */
export const MAX_SET_ITEMS = 50;
export const MAX_SET_ITEM_LENGTH = 100;

/** Allowed values of `patient.sex`. */
export const SEX_VALUES = ['female', 'male', 'other', 'unknown'] as const;

const string = (name: string, required: boolean, maxLength: number, policy: Policy): FieldDef => ({
  name,
  type: 'string',
  required,
  policy,
  minLength: 1,
  maxLength,
});

const number = (name: string, type: 'integer' | 'decimal', min: number, max: number): FieldDef => ({
  name,
  type,
  required: false,
  policy: 'lww',
  min,
  max,
});

const ref = (name: string, target: EntityName): FieldDef => ({
  name,
  type: 'ref',
  required: true,
  policy: 'immutable',
  ref: target,
});

const timestamp = (name: string, policy: Policy): FieldDef => ({
  name,
  type: 'timestamp',
  required: true,
  policy,
});

/** Every entity, in dependency order: an entity only refers to earlier ones. */
export const ENTITIES: readonly EntityDef[] = [
  {
    name: 'patient',
    table: 'patients',
    fields: [
      string('given_name', true, 100, 'lww'),
      string('family_name', true, 100, 'lww'),
      { name: 'sex', type: 'enum', required: true, policy: 'lww', values: SEX_VALUES },
      { name: 'date_of_birth', type: 'date', required: false, policy: 'lww' },
      string('phone', false, 30, 'lww'),
      string('village', false, 100, 'lww'),
      { name: 'allergies', type: 'string_set', required: false, policy: 'review_required' },
      { name: 'tags', type: 'string_set', required: false, policy: 'add_wins' },
    ],
  },
  {
    name: 'visit',
    table: 'visits',
    fields: [
      ref('patient_id', 'patient'),
      timestamp('visited_at', 'lww'),
      string('location', false, 200, 'lww'),
      string('reason', false, 500, 'lww'),
    ],
  },
  {
    name: 'vitals',
    table: 'vitals',
    fields: [
      ref('visit_id', 'visit'),
      timestamp('recorded_at', 'lww'),
      number('systolic_mmhg', 'integer', 40, 300),
      number('diastolic_mmhg', 'integer', 20, 200),
      number('pulse_bpm', 'integer', 20, 250),
      number('temperature_c', 'decimal', 25, 45),
      number('weight_kg', 'decimal', 0.2, 500),
    ],
  },
  {
    name: 'note',
    table: 'notes',
    fields: [
      ref('visit_id', 'visit'),
      string('author', true, 100, 'immutable'),
      string('body', true, 5000, 'immutable'),
      timestamp('written_at', 'immutable'),
    ],
  },
];

// Maps instead of plain objects, so names such as "constructor" or
// "__proto__" never resolve to Object.prototype members.
const entitiesByName = new Map<string, EntityDef>(ENTITIES.map((e) => [e.name, e]));
const fieldsByEntity = new Map<string, Map<string, FieldDef>>(
  ENTITIES.map((e) => [e.name, new Map(e.fields.map((f) => [f.name, f]))]),
);

/** Returns the entity with the given name, or `undefined`. */
export function lookupEntity(name: string): EntityDef | undefined {
  return entitiesByName.get(name);
}

/** Returns the named entity. Throws if it does not exist. */
export function entity(name: EntityName): EntityDef {
  const def = entitiesByName.get(name);
  if (def === undefined) {
    throw new Error(`unknown entity ${name}`);
  }
  return def;
}

/** Reports whether a mutation may name the writes it replaces for this field. */
export function hasBase(field: FieldDef): boolean {
  return field.policy === 'review_required' || field.policy === 'add_wins';
}

/** Returns a field of an entity, or `undefined`. */
export function lookupField(entityName: string, fieldName: string): FieldDef | undefined {
  return fieldsByEntity.get(entityName)?.get(fieldName);
}
