/**
 * Mutation validation, following the rules and their order in
 * docs/sync-protocol.md#validation. The server runs the same checks, so a
 * mutation that passes here is never rejected for its shape or values.
 */
import { tryParseHlc } from '../sync/hlc';
import {
  type EntityDef,
  type FieldDef,
  hasBase,
  lookupEntity,
  lookupField,
  MAX_SET_ITEM_LENGTH,
  MAX_SET_ITEMS,
} from './schema';
import type { Base, MutationValue, Mutation, Op, SetOperation } from './types';

/** Mutation-level error codes from docs/sync-protocol.md#errors. */
export type ErrorCode =
  | 'invalid_mutation'
  | 'unknown_entity'
  | 'invalid_hlc'
  | 'unknown_field'
  | 'immutable_field'
  | 'invalid_field'
  | 'missing_field'
  | 'already_exists'
  | 'not_found'
  | 'invalid_reference';

export interface ValidationError {
  code: ErrorCode;
  /** The mutation member or entity field that failed, if any. */
  field?: string;
  /** Human-readable explanation; not part of the protocol. */
  message: string;
}

export type ValidationResult =
  { ok: true; mutation: Mutation } | { ok: false; error: ValidationError };

const MEMBERS = new Set(['base', 'entity', 'entity_id', 'fields', 'hlc', 'id', 'op']);
/** Limit on the HLCs in one `base` entry. */
export const MAX_BASE_HLCS = 100;
const UUID_PATTERN = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const DATE_PATTERN = /^([0-9]{4})-([0-9]{2})-([0-9]{2})$/;
const TIMESTAMP_PATTERN =
  /^([0-9]{4})-([0-9]{2})-([0-9]{2})T([0-9]{2}):([0-9]{2}):([0-9]{2})\.[0-9]{3}Z$/;
const MIN_YEAR = 1900;
const MAX_YEAR = 2100;

/** Reports whether `value` is a UUID in lower-case canonical form. */
export function isUuid(value: unknown): value is string {
  return typeof value === 'string' && UUID_PATTERN.test(value);
}

/** Length of a string in Unicode code points, as the protocol counts it. */
export function codePointLength(value: string): number {
  return [...value].length;
}

/**
 * Compares strings by Unicode code point, which matches the byte order of
 * their UTF-8 encoding that the server uses. Plain `<` compares UTF-16 code
 * units instead, which differs for characters outside the Basic Multilingual
 * Plane.
 */
export function compareCodePoints(a: string, b: string): number {
  const ia = a[Symbol.iterator]();
  const ib = b[Symbol.iterator]();
  for (;;) {
    const x = ia.next();
    const y = ib.next();
    if (x.done || y.done) {
      return x.done ? (y.done ? 0 : -1) : 1;
    }
    const cx = x.value.codePointAt(0) ?? 0;
    const cy = y.value.codePointAt(0) ?? 0;
    if (cx !== cy) {
      return cx < cy ? -1 : 1;
    }
  }
}

function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function fail(code: ErrorCode, field: string | undefined, message: string): ValidationResult {
  return { ok: false, error: field === undefined ? { code, message } : { code, field, message } };
}

/** Validates an unknown value as a mutation. */
export function validateMutation(value: unknown): ValidationResult {
  if (!isObject(value)) {
    return fail('invalid_mutation', undefined, 'must be a JSON object');
  }
  const unknownMember = Object.keys(value)
    .sort(compareCodePoints)
    .find((key) => !MEMBERS.has(key));
  if (unknownMember !== undefined) {
    return fail('invalid_mutation', unknownMember, 'is not a mutation member');
  }

  if (!isUuid(value.id)) {
    return fail('invalid_mutation', 'id', 'must be a lower-case UUID');
  }
  if (typeof value.entity !== 'string') {
    return fail('invalid_mutation', 'entity', 'must be a string');
  }
  const entity = lookupEntity(value.entity);
  if (entity === undefined) {
    return fail(
      'unknown_entity',
      'entity',
      `${JSON.stringify(value.entity)} is not a known entity`,
    );
  }
  if (!isUuid(value.entity_id)) {
    return fail('invalid_mutation', 'entity_id', 'must be a lower-case UUID');
  }
  if (value.op !== 'create' && value.op !== 'update') {
    return fail('invalid_mutation', 'op', 'must be create or update');
  }
  const op: Op = value.op;
  if (typeof value.hlc !== 'string' || tryParseHlc(value.hlc) === null) {
    return fail('invalid_hlc', 'hlc', 'must be an HLC timestamp');
  }
  const rawFields = value.fields;
  if (!isObject(rawFields) || Object.keys(rawFields).length === 0) {
    return fail('invalid_mutation', 'fields', 'must be a non-empty object');
  }

  const fields: Record<string, MutationValue> = {};
  for (const name of Object.keys(rawFields).sort(compareCodePoints)) {
    const field = lookupField(entity.name, name);
    if (field === undefined) {
      return fail('unknown_field', name, `is not a field of ${entity.name}`);
    }
    if (op === 'update' && field.policy === 'immutable') {
      return fail('immutable_field', name, 'can only be set when the record is created');
    }
    const error =
      field.policy === 'add_wins'
        ? validateSetOperation(field, rawFields[name], op)
        : validateFieldValue(field, rawFields[name]);
    if (error !== null) {
      return { ok: false, error };
    }
    fields[name] = rawFields[name] as MutationValue;
  }
  if (op === 'create') {
    const missing = missingRequiredField(entity, fields);
    if (missing !== undefined) {
      return fail('missing_field', missing, `is required when creating a ${entity.name}`);
    }
  }
  if (Object.hasOwn(value, 'base')) {
    const error = validateBase(entity, op, value.hlc, fields, value.base);
    if (error !== null) {
      return { ok: false, error };
    }
  }

  return {
    ok: true,
    mutation: {
      id: value.id,
      entity: entity.name,
      entity_id: value.entity_id,
      op,
      hlc: value.hlc,
      fields,
      ...(Object.hasOwn(value, 'base') ? { base: value.base as Base } : {}),
    },
  };
}

/**
 * Validates the `base` member (docs/sync-protocol.md#validation, step 11).
 * Every error names `base`.
 */
function validateBase(
  entity: EntityDef,
  op: Op,
  hlc: string,
  fields: Record<string, MutationValue>,
  base: unknown,
): ValidationError | null {
  const error = (message: string): ValidationError => ({
    code: 'invalid_mutation',
    field: 'base',
    message,
  });
  if (!isObject(base)) {
    return error('must be an object');
  }
  for (const name of Object.keys(base).sort(compareCodePoints)) {
    if (op !== 'update') {
      return error('can only be given in an update');
    }
    const field = lookupField(entity.name, name);
    if (field === undefined || !Object.hasOwn(fields, name)) {
      return error(`names ${JSON.stringify(name)}, which the mutation does not set`);
    }
    if (!hasBase(field)) {
      return error(`names ${JSON.stringify(name)}, whose policy ${field.policy} has no base`);
    }
    const clocks = base[name];
    if (!Array.isArray(clocks) || !clocks.every((c) => typeof c === 'string')) {
      return error(`must map ${JSON.stringify(name)} to a list of HLCs`);
    }
    if (clocks.length > MAX_BASE_HLCS) {
      return error(`lists more than ${MAX_BASE_HLCS} HLCs for ${JSON.stringify(name)}`);
    }
    const seen = new Set<string>();
    for (const clock of clocks as string[]) {
      if (tryParseHlc(clock) === null) {
        return error(`${JSON.stringify(clock)} is not an HLC timestamp`);
      }
      if (seen.has(clock)) {
        return error(`lists ${clock} more than once for ${JSON.stringify(name)}`);
      }
      // Fixed-width HLC strings compare correctly with < (ASCII only).
      if (!(clock < hlc)) {
        return error(`${clock} is not before the mutation's hlc`);
      }
      seen.add(clock);
    }
  }
  return null;
}

/**
 * Validates the value of an `add_wins` field in a mutation of operation
 * `op`: a set operation (docs/sync-protocol.md#set-operations). Returns
 * `null` if it is valid, else an `invalid_field` error.
 */
export function validateSetOperation(
  field: FieldDef,
  value: unknown,
  op: Op,
): ValidationError | null {
  const error = (message: string): ValidationError => ({
    code: 'invalid_field',
    field: field.name,
    message,
  });
  if (!isObject(value)) {
    return error('must be a set operation: an object with add and remove lists');
  }
  const unknownMember = Object.keys(value)
    .sort(compareCodePoints)
    .find((key) => key !== 'add' && key !== 'remove');
  if (unknownMember !== undefined) {
    return error(`set operations only have add and remove, not ${JSON.stringify(unknownMember)}`);
  }
  for (const name of ['add', 'remove'] as const) {
    if (Object.hasOwn(value, name)) {
      const listError = validateStringSet(value[name], error);
      if (listError !== null) {
        return listError;
      }
    }
  }
  const { add = [], remove = [] } = value as SetOperation;
  if (add.length + remove.length === 0) {
    return error('must add or remove at least one item');
  }
  if (op === 'create' && remove.length > 0) {
    return error('cannot remove items when the record is created');
  }
  const both = remove.find((item) => add.includes(item));
  if (both !== undefined) {
    return error(`lists ${JSON.stringify(both)} in both add and remove`);
  }
  return null;
}

function missingRequiredField(
  entity: EntityDef,
  fields: Record<string, MutationValue>,
): string | undefined {
  return entity.fields.find((f) => f.required && !Object.hasOwn(fields, f.name))?.name;
}

/**
 * Validates one field value. Returns `null` if it is valid, else an
 * `invalid_field` error. Forms use it to check input before saving.
 */
export function validateFieldValue(field: FieldDef, value: unknown): ValidationError | null {
  const error = (message: string): ValidationError => ({
    code: 'invalid_field',
    field: field.name,
    message,
  });

  if (value === null) {
    return field.required ? error('must not be null') : null;
  }
  switch (field.type) {
    case 'string': {
      const min = field.minLength ?? 1;
      const max = field.maxLength ?? Infinity;
      if (typeof value !== 'string') {
        return error('must be a string');
      }
      const length = codePointLength(value);
      return length >= min && length <= max
        ? null
        : error(`must be ${min} to ${max} characters long`);
    }
    case 'enum':
      return typeof value === 'string' && (field.values ?? []).includes(value)
        ? null
        : error(`must be one of ${(field.values ?? []).join(', ')}`);
    case 'integer':
      return typeof value === 'number' && Number.isInteger(value) && inRange(field, value)
        ? null
        : error(`must be an integer from ${field.min} to ${field.max}`);
    case 'decimal':
      return typeof value === 'number' && Number.isFinite(value) && inRange(field, value)
        ? null
        : error(`must be a number from ${field.min} to ${field.max}`);
    case 'date':
      return typeof value === 'string' && isValidDate(value)
        ? null
        : error(`must be a date (YYYY-MM-DD) from ${MIN_YEAR} to ${MAX_YEAR}`);
    case 'timestamp':
      return typeof value === 'string' && isValidTimestamp(value)
        ? null
        : error(
            `must be a UTC timestamp (YYYY-MM-DDTHH:MM:SS.sssZ) from ${MIN_YEAR} to ${MAX_YEAR}`,
          );
    case 'string_set':
      return validateStringSet(value, error);
    case 'ref':
      return isUuid(value) ? null : error(`must be the lower-case UUID of a ${field.ref}`);
  }
}

function inRange(field: FieldDef, value: number): boolean {
  return value >= (field.min ?? -Infinity) && value <= (field.max ?? Infinity);
}

function validateStringSet(
  value: unknown,
  error: (message: string) => ValidationError,
): ValidationError | null {
  if (!Array.isArray(value) || value.length > MAX_SET_ITEMS) {
    return error(`must be a list of at most ${MAX_SET_ITEMS} strings`);
  }
  const seen = new Set<string>();
  for (const item of value) {
    if (typeof item !== 'string') {
      return error('must contain only strings');
    }
    const length = codePointLength(item);
    if (length < 1 || length > MAX_SET_ITEM_LENGTH) {
      return error(`items must be 1 to ${MAX_SET_ITEM_LENGTH} characters long`);
    }
    if (seen.has(item)) {
      return error(`contains ${JSON.stringify(item)} more than once`);
    }
    seen.add(item);
  }
  return null;
}

function isLeapYear(year: number): boolean {
  return year % 4 === 0 && (year % 100 !== 0 || year % 400 === 0);
}

function isValidCalendarDate(year: number, month: number, day: number): boolean {
  const daysInMonth = [31, isLeapYear(year) ? 29 : 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31];
  return (
    year >= MIN_YEAR &&
    year <= MAX_YEAR &&
    month >= 1 &&
    month <= 12 &&
    day >= 1 &&
    day <= daysInMonth[month - 1]
  );
}

/** Reports whether `value` is a protocol `date`: `YYYY-MM-DD`, 1900 to 2100. */
export function isValidDate(value: string): boolean {
  const m = DATE_PATTERN.exec(value);
  return m !== null && isValidCalendarDate(Number(m[1]), Number(m[2]), Number(m[3]));
}

/** Reports whether `value` is a protocol `timestamp`: `YYYY-MM-DDTHH:MM:SS.sssZ`. */
export function isValidTimestamp(value: string): boolean {
  const m = TIMESTAMP_PATTERN.exec(value);
  return (
    m !== null &&
    isValidCalendarDate(Number(m[1]), Number(m[2]), Number(m[3])) &&
    Number(m[4]) <= 23 &&
    Number(m[5]) <= 59 &&
    Number(m[6]) <= 59
  );
}
