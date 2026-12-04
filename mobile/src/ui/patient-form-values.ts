/**
 * Turns the raw text of the patient form into repository input, and checks it
 * with the same field rules the server applies.
 */
import type { CreateInput, UpdateInput } from '../data/repository';
import { lookupField } from '../domain/schema';
import type { FieldValue, Patient, Sex } from '../domain/types';
import { validateFieldValue } from '../domain/validation';

/** What the user typed, before trimming and parsing. */
export interface PatientFormText {
  given_name: string;
  family_name: string;
  sex: Sex | null;
  date_of_birth: string;
  village: string;
  phone: string;
  /** Comma-separated. */
  allergies: string;
  /** Comma-separated. */
  tags: string;
}

export const emptyPatientForm: PatientFormText = {
  given_name: '',
  family_name: '',
  sex: null,
  date_of_birth: '',
  village: '',
  phone: '',
  allergies: '',
  tags: '',
};

export type FormErrors = Partial<Record<keyof PatientFormText, string>>;

/** The form text that shows a stored patient. */
export function fromPatient(patient: Patient): PatientFormText {
  return {
    given_name: patient.given_name,
    family_name: patient.family_name,
    sex: patient.sex,
    date_of_birth: patient.date_of_birth ?? '',
    village: patient.village ?? '',
    phone: patient.phone ?? '',
    allergies: (patient.allergies ?? []).join(', '),
    tags: patient.tags.join(', '),
  };
}

/** Splits a comma-separated list, dropping blanks and repeats. */
export function parseList(text: string): string[] {
  const items = text
    .split(',')
    .map((item) => item.trim())
    .filter((item) => item !== '');
  return [...new Set(items)];
}

/** Splits the allergy list on commas, dropping blanks and repeats. */
export const parseAllergies = parseList;

const messages: Partial<Record<keyof PatientFormText, string>> = {
  given_name: 'Enter a given name (up to 100 characters).',
  family_name: 'Enter a family name (up to 100 characters).',
  sex: 'Choose one.',
  date_of_birth: 'Use the form YYYY-MM-DD, for example 1990-05-17.',
  village: 'Use up to 100 characters.',
  phone: 'Use up to 30 characters.',
  allergies: 'List up to 50 allergies, each up to 100 characters.',
  tags: 'List up to 50 tags, each up to 100 characters.',
};

type Values = Record<keyof PatientFormText, FieldValue | undefined>;

/**
 * Parses and checks the form. A blank optional field becomes `blank`:
 * `undefined` (left out) when creating, `null` (cleared) when editing.
 */
function parse(
  text: PatientFormText,
  blank: undefined | null,
): { ok: true; values: Values } | { ok: false; errors: FormErrors } {
  const optional = (value: string): string | undefined | null => {
    const trimmed = value.trim();
    return trimmed === '' ? blank : trimmed;
  };
  const allergies = parseList(text.allergies);
  const tags = parseList(text.tags);
  const values: Values = {
    given_name: text.given_name.trim(),
    family_name: text.family_name.trim(),
    sex: text.sex,
    date_of_birth: optional(text.date_of_birth),
    village: optional(text.village),
    phone: optional(text.phone),
    allergies: allergies.length === 0 ? blank : allergies,
    // Tags are never null; an empty list removes them all.
    tags: tags.length === 0 && blank === undefined ? undefined : tags,
  };

  const errors: FormErrors = {};
  for (const [name, value] of Object.entries(values) as [keyof PatientFormText, FieldValue][]) {
    const field = lookupField('patient', name);
    if (value !== undefined && field !== undefined && validateFieldValue(field, value) !== null) {
      errors[name] = messages[name];
    }
  }
  return Object.keys(errors).length > 0 ? { ok: false, errors } : { ok: true, values };
}

function defined(values: Values): Record<string, FieldValue> {
  const input: Record<string, FieldValue> = {};
  for (const [name, value] of Object.entries(values)) {
    if (value !== undefined) {
      input[name] = value;
    }
  }
  return input;
}

/**
 * Converts form text into input for `Repository.create('patient', ...)`.
 * Returns field errors instead if any value is invalid.
 */
export function toPatientInput(
  text: PatientFormText,
): { ok: true; input: CreateInput<'patient'> } | { ok: false; errors: FormErrors } {
  const result = parse(text, undefined);
  if (!result.ok) {
    return result;
  }
  return { ok: true, input: defined(result.values) as unknown as CreateInput<'patient'> };
}

/**
 * Converts edited form text into input for `Repository.update('patient', ...)`.
 * Only fields whose text differs from the stored patient are included, so an
 * untouched field is never rewritten (and never opens a conflict).
 */
export function toPatientUpdate(
  text: PatientFormText,
  original: Patient,
): { ok: true; input: UpdateInput<'patient'> } | { ok: false; errors: FormErrors } {
  const result = parse(text, null);
  if (!result.ok) {
    return result;
  }
  const before = fromPatient(original);
  const changed = Object.fromEntries(
    Object.entries(defined(result.values)).filter(
      ([name]) => text[name as keyof PatientFormText] !== before[name as keyof PatientFormText],
    ),
  );
  return { ok: true, input: changed as UpdateInput<'patient'> };
}

/** The message to show for a field that the repository rejected. */
export function messageFor(field: string | undefined): string {
  return (field !== undefined && messages[field as keyof PatientFormText]) || 'Check this value.';
}
