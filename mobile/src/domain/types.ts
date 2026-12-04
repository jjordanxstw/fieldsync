/**
 * Record and protocol types. Field names use the protocol's snake_case
 * names, which are also the local column names, so values pass between the
 * UI, the database and the network without renaming.
 */
import type { EntityName, SEX_VALUES } from './schema';

export type Sex = (typeof SEX_VALUES)[number];

export interface PatientFields {
  given_name: string;
  family_name: string;
  sex: Sex;
  date_of_birth: string | null;
  phone: string | null;
  village: string | null;
  allergies: string[] | null;
  /** An add-wins set; never null, empty when the patient has no tags. */
  tags: string[];
}

export interface VisitFields {
  patient_id: string;
  visited_at: string;
  location: string | null;
  reason: string | null;
}

export interface VitalsFields {
  visit_id: string;
  recorded_at: string;
  systolic_mmhg: number | null;
  diastolic_mmhg: number | null;
  pulse_bpm: number | null;
  temperature_c: number | null;
  weight_kg: number | null;
}

export interface NoteFields {
  visit_id: string;
  author: string;
  body: string;
  written_at: string;
}

/** Fields of each entity, keyed by entity name. */
export interface EntityFields {
  patient: PatientFields;
  visit: VisitFields;
  vitals: VitalsFields;
  note: NoteFields;
}

/** A stored record: its ID plus its fields. */
export type EntityRecord<E extends EntityName> = { id: string } & EntityFields[E];

export type Patient = EntityRecord<'patient'>;
export type Visit = EntityRecord<'visit'>;
export type Vitals = EntityRecord<'vitals'>;
export type Note = EntityRecord<'note'>;

/** A value of any field type, as it appears in JSON. */
export type FieldValue = string | number | string[] | null;

/**
 * A set operation on an `add_wins` field: the items to add and to remove
 * (docs/sync-protocol.md#set-operations).
 */
export interface SetOperation {
  add?: string[];
  remove?: string[];
}

/** A field in a mutation or change: a value, or a set operation for `add_wins` fields. */
export type MutationValue = FieldValue | SetOperation;

/** HLCs of the writes a mutation replaces, by field (docs/sync-protocol.md#base-clocks). */
export type Base = Record<string, string[]>;

export type Op = 'create' | 'update';

/** A mutation, as sent to `POST /v2/sync/push`. */
export interface Mutation {
  id: string;
  entity: EntityName;
  entity_id: string;
  op: Op;
  hlc: string;
  fields: Record<string, MutationValue>;
  base?: Base;
}

/** One of the competing values of a `review_required` field. */
export interface Candidate {
  hlc: string;
  value: FieldValue;
}

/** A change, as returned by `GET /v2/sync/pull`. */
export interface Change {
  mutation_id: string;
  entity: EntityName;
  entity_id: string;
  op: Op;
  hlc: string;
  fields: Record<string, MutationValue>;
  /** Addition tags cancelled by the set operations in `fields`. */
  base?: Base;
  /** Conflicts the mutation opened, changed or closed (an empty list). */
  conflicts?: Record<string, Candidate[]>;
}
