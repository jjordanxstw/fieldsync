/**
 * Turns the raw text of the patient form into repository input, and checks it
 * with the same field rules the server applies.
 */
import type { CreateInput } from '../data/repository';
import { lookupField } from '../domain/schema';
import type { FieldValue, Sex } from '../domain/types';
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
}

export const emptyPatientForm: PatientFormText = {
  given_name: '',
  family_name: '',
  sex: null,
  date_of_birth: '',
  village: '',
  phone: '',
  allergies: '',
};

export type FormErrors = Partial<Record<keyof PatientFormText, string>>;

const optional = (text: string): string | undefined => {
  const trimmed = text.trim();
  return trimmed === '' ? undefined : trimmed;
};

/** Splits the allergy list on commas, dropping blanks and repeats. */
export function parseAllergies(text: string): string[] {
  const items = text
    .split(',')
    .map((item) => item.trim())
    .filter((item) => item !== '');
  return [...new Set(items)];
}

const messages: Partial<Record<keyof PatientFormText, string>> = {
  given_name: 'Enter a given name (up to 100 characters).',
  family_name: 'Enter a family name (up to 100 characters).',
  sex: 'Choose one.',
  date_of_birth: 'Use the form YYYY-MM-DD, for example 1990-05-17.',
  village: 'Use up to 100 characters.',
  phone: 'Use up to 30 characters.',
  allergies: 'List up to 50 allergies, each up to 100 characters.',
};

/**
 * Converts form text into input for `Repository.create('patient', ...)`.
 * Returns field errors instead if any value is invalid.
 */
export function toPatientInput(
  text: PatientFormText,
): { ok: true; input: CreateInput<'patient'> } | { ok: false; errors: FormErrors } {
  const allergies = parseAllergies(text.allergies);
  const values: Record<keyof PatientFormText, FieldValue | undefined> = {
    given_name: text.given_name.trim(),
    family_name: text.family_name.trim(),
    sex: text.sex,
    date_of_birth: optional(text.date_of_birth),
    village: optional(text.village),
    phone: optional(text.phone),
    allergies: allergies.length === 0 ? undefined : allergies,
  };

  const errors: FormErrors = {};
  for (const [name, value] of Object.entries(values) as [keyof PatientFormText, FieldValue][]) {
    const field = lookupField('patient', name);
    if (value !== undefined && field !== undefined && validateFieldValue(field, value) !== null) {
      errors[name] = messages[name];
    }
  }
  if (Object.keys(errors).length > 0) {
    return { ok: false, errors };
  }

  const input: Record<string, FieldValue> = {};
  for (const [name, value] of Object.entries(values)) {
    if (value !== undefined) {
      input[name] = value;
    }
  }
  return { ok: true, input: input as unknown as CreateInput<'patient'> };
}

/** The message to show for a field that the repository rejected. */
export function messageFor(field: string | undefined): string {
  return (field !== undefined && messages[field as keyof PatientFormText]) || 'Check this value.';
}
