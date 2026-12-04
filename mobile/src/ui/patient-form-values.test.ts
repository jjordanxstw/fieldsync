import type { Patient } from '../domain/types';
import {
  emptyPatientForm,
  fromPatient,
  messageFor,
  parseAllergies,
  type PatientFormText,
  toPatientInput,
  toPatientUpdate,
} from './patient-form-values';

const filled: PatientFormText = {
  ...emptyPatientForm,
  given_name: '  Amara ',
  family_name: 'Okafor',
  sex: 'female',
};

describe('parseAllergies', () => {
  it('splits on commas and drops blanks and repeats', () => {
    expect(parseAllergies(' penicillin,, latex , penicillin ,')).toEqual(['penicillin', 'latex']);
    expect(parseAllergies('   ')).toEqual([]);
  });
});

describe('toPatientInput', () => {
  it('trims text and leaves out empty optional fields', () => {
    expect(toPatientInput({ ...filled, village: '  ', phone: ' +15550100 ' })).toEqual({
      ok: true,
      input: { given_name: 'Amara', family_name: 'Okafor', sex: 'female', phone: '+15550100' },
    });
  });

  it('includes allergies when any are listed', () => {
    const result = toPatientInput({ ...filled, allergies: 'latex' });
    expect(result).toMatchObject({ ok: true, input: { allergies: ['latex'] } });
  });

  it('reports every invalid field at once', () => {
    const result = toPatientInput({
      ...emptyPatientForm,
      date_of_birth: '1990-02-30',
      phone: '1'.repeat(31),
      allergies: 'x'.repeat(101),
    });
    expect(result.ok).toBe(false);
    expect(Object.keys(result.ok ? {} : result.errors).sort()).toEqual([
      'allergies',
      'date_of_birth',
      'family_name',
      'given_name',
      'phone',
      'sex',
    ]);
  });
});

describe('messageFor', () => {
  it('has a message for form fields and a fallback for others', () => {
    expect(messageFor('phone')).toBe('Use up to 30 characters.');
    expect(messageFor('unknown')).toBe('Check this value.');
    expect(messageFor(undefined)).toBe('Check this value.');
  });
});

const stored: Patient = {
  id: '01a23e22-d580-7000-8000-000000000001',
  given_name: 'Amara',
  family_name: 'Okafor',
  sex: 'female',
  date_of_birth: '1990-05-17',
  phone: null,
  village: 'Riverside',
  allergies: [],
  tags: ['follow-up'],
};

describe('tags', () => {
  it('are parsed like allergies and checked with the set rules', () => {
    expect(toPatientInput({ ...filled, tags: 'follow-up, home-visit, follow-up' })).toMatchObject({
      ok: true,
      input: { tags: ['follow-up', 'home-visit'] },
    });
    expect(toPatientInput({ ...filled, tags: 'x'.repeat(101) })).toEqual({
      ok: false,
      errors: { tags: 'List up to 50 tags, each up to 100 characters.' },
    });
  });
});

describe('fromPatient', () => {
  it('shows stored values as form text', () => {
    expect(fromPatient(stored)).toEqual({
      given_name: 'Amara',
      family_name: 'Okafor',
      sex: 'female',
      date_of_birth: '1990-05-17',
      village: 'Riverside',
      phone: '',
      allergies: '',
      tags: 'follow-up',
    });
  });
});

describe('toPatientUpdate', () => {
  it('sends nothing when nothing was edited', () => {
    expect(toPatientUpdate(fromPatient(stored), stored)).toEqual({ ok: true, input: {} });
  });

  it('never rewrites an untouched empty allergy list', () => {
    // [] and null both show as empty text; editing another field must not
    // turn "no known allergies" into "not recorded".
    const text = { ...fromPatient(stored), village: 'Hilltop' };
    expect(toPatientUpdate(text, stored)).toEqual({ ok: true, input: { village: 'Hilltop' } });
  });

  it('clears optional fields and removes every tag when their text is emptied', () => {
    const text = { ...fromPatient(stored), village: ' ', date_of_birth: '', tags: '' };
    expect(toPatientUpdate(text, stored)).toEqual({
      ok: true,
      input: { village: null, date_of_birth: null, tags: [] },
    });
  });

  it('reports invalid values', () => {
    expect(toPatientUpdate({ ...fromPatient(stored), given_name: ' ' }, stored)).toEqual({
      ok: false,
      errors: { given_name: 'Enter a given name (up to 100 characters).' },
    });
  });
});
