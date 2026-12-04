/**
 * Plain-language labels for the review screens: field names, values, where
 * and when a value was written, and why the server rejected a change.
 */
import { lookupEntity } from '../domain/schema';
import type { Candidate, FieldValue, Mutation, SetOperation } from '../domain/types';
import { compareCodePoints, type ValidationError } from '../domain/validation';
import { tryParseHlc } from '../sync/hlc';

const fieldLabels: Record<string, string> = {
  given_name: 'Given name',
  family_name: 'Family name',
  sex: 'Sex',
  date_of_birth: 'Date of birth',
  phone: 'Phone',
  village: 'Village',
  allergies: 'Allergies',
  tags: 'Tags',
};

/** A field name as people read it. */
export function fieldLabel(field: string): string {
  if (Object.hasOwn(fieldLabels, field)) {
    return fieldLabels[field];
  }
  const words = field.replace(/_/g, ' ');
  return words.charAt(0).toUpperCase() + words.slice(1);
}

/** A field value as people read it. */
export function describeValue(value: FieldValue): string {
  if (value === null) {
    return 'Not recorded';
  }
  if (Array.isArray(value)) {
    return value.length === 0 ? 'None' : value.join(', ');
  }
  return String(value);
}

/**
 * Who wrote a value and when, from its HLC: "this device" or the end of the
 * other device's ID, and the wall time in UTC.
 */
export function describeOrigin(hlc: string, deviceId: string): string {
  const ts = tryParseHlc(hlc);
  if (ts === null) {
    return 'unknown device';
  }
  const who = ts.node === deviceId ? 'this device' : `device …${ts.node.slice(-4)}`;
  const when = new Date(ts.wall).toISOString().slice(0, 16).replace('T', ' ');
  return `${who}, ${when} UTC`;
}

/** Every item of every candidate set, once, in code point order. */
export function mergeCandidates(candidates: readonly Candidate[]): string[] {
  const items = new Set<string>();
  for (const c of candidates) {
    if (Array.isArray(c.value)) {
      c.value.forEach((item) => items.add(item));
    }
  }
  return [...items].sort(compareCodePoints);
}

function describeChange(value: Mutation['fields'][string]): string {
  if (value !== null && typeof value === 'object' && !Array.isArray(value)) {
    const op = value as SetOperation;
    return [...(op.add ?? []).map((i) => `+${i}`), ...(op.remove ?? []).map((i) => `−${i}`)].join(
      ' ',
    );
  }
  return describeValue(value as FieldValue);
}

/**
 * The fields a mutation sets, in schema order, as
 * "Village: Riverside; Tags: +follow-up".
 */
export function describeMutation(mutation: Mutation): string {
  const order = (lookupEntity(mutation.entity)?.fields ?? []).map((f) => f.name);
  const rank = (field: string) => (order.includes(field) ? order.indexOf(field) : order.length);
  return Object.keys(mutation.fields)
    .sort((a, b) => rank(a) - rank(b))
    .map((field) => `${fieldLabel(field)}: ${describeChange(mutation.fields[field])}`)
    .join('; ');
}

const errorMessages: Partial<Record<ValidationError['code'], string>> = {
  not_found: 'The server does not have this record. Its first save may have been rejected.',
  invalid_reference: 'The server does not have a record this change refers to.',
  already_exists: 'The server already has a record with this ID.',
  invalid_hlc: 'The change was signed with a different device ID.',
};

/** Why the server rejected a change. */
export function describeRejection(error: ValidationError): string {
  return errorMessages[error.code] ?? `The server found an invalid value: ${error.message}.`;
}
