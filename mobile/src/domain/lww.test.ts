import { seededRandom } from '../testing/random';
import { applyLww, type FieldClocks } from './lww';
import type { FieldValue } from './types';

describe('applyLww', () => {
  it('keeps fields that were written with a higher timestamp', () => {
    const clocks: FieldClocks = { given_name: '1796342400000:00001:device-a' };
    const won = applyLww(
      clocks,
      { given_name: 'Old', village: 'Riverside' },
      '1796342400000:00000:device-b',
    );
    expect(won).toEqual({ village: 'Riverside' });
    expect(clocks).toEqual({
      given_name: '1796342400000:00001:device-a',
      village: '1796342400000:00000:device-b',
    });
  });

  it('ignores a repeated write', () => {
    const clocks: FieldClocks = {};
    const hlc = '1796342400000:00000:device-a';
    applyLww(clocks, { phone: '+15550100' }, hlc);
    expect(applyLww(clocks, { phone: '+15550100' }, hlc)).toEqual({});
  });

  it('does not treat inherited Object properties as clocks', () => {
    const clocks: FieldClocks = {};
    expect(applyLww(clocks, { toString: 'x' }, '0000000000000:00000:a')).toEqual({
      toString: 'x',
    });
  });

  // Replicas receive the same writes in different orders, some twice, and
  // must end in the same state as the "highest write per field" model.
  it('converges whatever the delivery order', () => {
    const random = seededRandom(1234);
    const fieldNames = ['given_name', 'family_name', 'village', 'phone'];
    const nodes = ['device-a', 'device-b', 'device-c'];

    for (let run = 0; run < 200; run++) {
      const used = new Set<string>();
      const writes = Array.from({ length: 1 + random.int(25) }, () => {
        const fields: Record<string, FieldValue> = {};
        for (const name of fieldNames) {
          if (random.int(2) === 0) {
            fields[name] = `${name}-${random.int(5)}`;
          }
        }
        // Clocks never issue the same timestamp twice.
        let counter = random.int(3);
        const wall = 1_796_342_400_000 + random.int(3);
        const node = random.pick(nodes);
        const format = () => `${wall}:${String(counter).padStart(5, '0')}:${node}`;
        while (used.has(format())) {
          counter++;
        }
        used.add(format());
        return { hlc: format(), fields };
      });

      const expectedValues: Record<string, FieldValue> = {};
      const expectedClocks: FieldClocks = {};
      for (const w of writes) {
        for (const [name, value] of Object.entries(w.fields)) {
          if (!(name in expectedClocks) || w.hlc > expectedClocks[name]) {
            expectedClocks[name] = w.hlc;
            expectedValues[name] = value;
          }
        }
      }

      for (let replica = 0; replica < 4; replica++) {
        const values: Record<string, FieldValue> = {};
        const clocks: FieldClocks = {};
        for (const i of random.permutation(writes.length)) {
          Object.assign(values, applyLww(clocks, writes[i].fields, writes[i].hlc));
          if (random.int(4) === 0) {
            Object.assign(values, applyLww(clocks, writes[i].fields, writes[i].hlc));
          }
        }
        expect(values).toEqual(expectedValues);
        expect(clocks).toEqual(expectedClocks);
      }
    }
  });
});
