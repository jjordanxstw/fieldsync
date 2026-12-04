import {
  emptyPatientForm,
  messageFor,
  parseAllergies,
  type PatientFormText,
  toPatientInput,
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
