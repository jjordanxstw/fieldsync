import { describeOrigin, describeValue, fieldLabel, mergeCandidates } from './review-labels';

describe('review labels', () => {
  it('names fields as people read them', () => {
    expect(fieldLabel('allergies')).toBe('Allergies');
    expect(fieldLabel('date_of_birth')).toBe('Date of birth');
    expect(fieldLabel('blood_type')).toBe('Blood type');
    expect(fieldLabel('constructor')).toBe('Constructor');
  });

  it('tells an unrecorded value from an empty list', () => {
    expect(describeValue(null)).toBe('Not recorded');
    expect(describeValue([])).toBe('None');
    expect(describeValue(['latex', 'penicillin'])).toBe('latex, penicillin');
    expect(describeValue(72)).toBe('72');
  });

  it('says which device wrote a value and when', () => {
    const device = '01a23933-6800-7000-8000-0000000000a1';
    expect(describeOrigin(`1796376600000:00003:${device}`, device)).toBe(
      'this device, 2026-12-04 09:30 UTC',
    );
    expect(describeOrigin('1796376600000:00000:01a23933-6800-7000-8000-0000000000b2', device)).toBe(
      'device …00b2, 2026-12-04 09:30 UTC',
    );
    expect(describeOrigin('not an hlc', device)).toBe('unknown device');
  });

  it('merges every item of competing sets once, in code point order', () => {
    expect(
      mergeCandidates([
        { hlc: 'a', value: ['penicillin', 'latex'] },
        { hlc: 'b', value: null },
        { hlc: 'c', value: ['latex', 'sulfa'] },
      ]),
    ).toEqual(['latex', 'penicillin', 'sulfa']);
  });
});
