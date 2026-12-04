import { fireEvent, render, screen } from '@testing-library/react-native';

import App from '../App';
import { moveToRejected, peekOutbox } from '../src/data/outbox';
import { applyChangeToRecord, readState } from '../src/data/records';
import type { CreateInput } from '../src/data/repository';
import { BASE_TIME, openTestStore, type TestStore } from '../src/testing/store';

jest.mock(
  'react-native-safe-area-context',
  () => jest.requireActual('react-native-safe-area-context/jest/mock').default,
);

const amara: CreateInput<'patient'> = {
  given_name: 'Amara',
  family_name: 'Okafor',
  sex: 'female',
  allergies: ['penicillin'],
};
const otherDevice = '01a23933-6800-7000-8000-0000000000b2';
/** A write from another device, a second before this device's first write. */
const otherHlc = `${BASE_TIME - 1000}:00000:${otherDevice}`;

describe('reviewing conflicts and rejected changes', () => {
  let store: TestStore;

  beforeEach(async () => {
    store = await openTestStore();
  });

  afterEach(async () => {
    await store.db.close();
  });

  const renderApp = () => render(<App openStore={async () => store} />);

  /** A patient whose allergies conflict with another device's edit. */
  async function patientWithConflict(): Promise<string> {
    const patient = await store.repo.create('patient', amara);
    const mine = (await readState(store.db, 'patient', patient.id))!.clocks.allergies;
    await applyChangeToRecord(store.db, {
      mutation_id: '01a23e59-c400-7000-8000-0000000000ff',
      entity: 'patient',
      entity_id: patient.id,
      op: 'update',
      hlc: otherHlc,
      fields: {},
      conflicts: {
        allergies: [
          { hlc: otherHlc, value: ['latex'] },
          { hlc: mine, value: ['penicillin'] },
        ],
      },
    });
    store.time.now += 1000;
    return patient.id;
  }

  async function lastMutation() {
    const entries = await peekOutbox(store.db, 100);
    return entries[entries.length - 1].mutation;
  }

  it('warns about an open conflict while editing', async () => {
    await patientWithConflict();
    await renderApp();

    expect(await screen.findByText('Needs review: Allergies')).toBeOnTheScreen();
    await fireEvent.press(screen.getByText('Okafor, Amara'));
    expect(screen.getByText(/Another device changed this at the same time/)).toBeOnTheScreen();
  });

  it('shows a conflict and keeps the chosen value', async () => {
    const id = await patientWithConflict();
    await renderApp();

    await fireEvent.press(await screen.findByRole('button', { name: 'Review conflicts (1)' }));
    expect(await screen.findByText('Okafor, Amara: Allergies')).toBeOnTheScreen();
    expect(screen.getByText(/From this device/)).toBeOnTheScreen();
    expect(screen.getByText(/From device …00b2, 2026-12-03 23:59 UTC/)).toBeOnTheScreen();

    await fireEvent.press(screen.getByRole('button', { name: 'Keep latex' }));

    expect(await screen.findByText(/Saved allergies for Okafor, Amara/)).toBeOnTheScreen();
    expect(await screen.findByText('No conflicts to review.')).toBeOnTheScreen();
    const mutation = await lastMutation();
    expect(mutation.fields).toEqual({ allergies: ['latex'] });
    expect(mutation.base?.allergies).toContain(otherHlc);
    expect((await store.repo.get('patient', id))?.allergies).toEqual(['latex']);

    await fireEvent.press(screen.getByRole('button', { name: 'Back to patients' }));
    expect(await screen.findByText('Allergies: latex')).toBeOnTheScreen();
    expect(screen.queryByRole('button', { name: /Review conflicts/ })).toBeNull();
  });

  it('keeps every item of competing sets', async () => {
    const id = await patientWithConflict();
    await renderApp();

    await fireEvent.press(await screen.findByRole('button', { name: 'Review conflicts (1)' }));
    await fireEvent.press(
      await screen.findByRole('button', { name: 'Keep all: latex, penicillin' }),
    );

    expect(await screen.findByText('No conflicts to review.')).toBeOnTheScreen();
    expect((await store.repo.get('patient', id))?.allergies).toEqual(['latex', 'penicillin']);
  });

  describe('rejected changes', () => {
    async function rejectFirst() {
      const [entry] = await peekOutbox(store.db, 1);
      await moveToRejected(
        store.db,
        entry,
        { code: 'not_found', message: 'patient does not exist' },
        '2026-12-04T08:30:00.000Z',
      );
    }

    it('sends a rejected change again', async () => {
      await store.repo.create('patient', amara);
      await rejectFirst();
      await renderApp();

      await fireEvent.press(await screen.findByRole('button', { name: 'Rejected changes (1)' }));
      expect(await screen.findByText('New patient: Okafor, Amara')).toBeOnTheScreen();
      expect(screen.getByText(/Given name: Amara; Family name: Okafor/)).toBeOnTheScreen();
      expect(screen.getByText(/The server does not have this record/)).toBeOnTheScreen();
      expect(screen.getByText('Rejected 2026-12-04 08:30 UTC')).toBeOnTheScreen();

      await fireEvent.press(
        screen.getByRole('button', { name: 'Send again: New patient: Okafor, Amara' }),
      );

      expect(await screen.findByText(/sent again with the next sync/)).toBeOnTheScreen();
      expect(await screen.findByText('No rejected changes.')).toBeOnTheScreen();
      expect(await store.repo.pendingCount()).toBe(1);
    });

    it('discards a rejected change', async () => {
      await store.repo.create('patient', amara);
      await rejectFirst();
      await renderApp();

      await fireEvent.press(await screen.findByRole('button', { name: 'Rejected changes (1)' }));
      await fireEvent.press(
        await screen.findByRole('button', { name: 'Discard: New patient: Okafor, Amara' }),
      );

      expect(await screen.findByText(/Change discarded/)).toBeOnTheScreen();
      expect(await store.repo.rejectedCount()).toBe(0);
      expect(await store.repo.pendingCount()).toBe(0);
      await fireEvent.press(screen.getByRole('button', { name: 'Back to patients' }));
      expect(screen.queryByRole('button', { name: /Rejected changes/ })).toBeNull();
    });
  });
});
