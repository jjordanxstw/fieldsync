import { fireEvent, render, screen } from '@testing-library/react-native';

import App from '../App';
import { peekOutbox } from '../src/data/outbox';
import { SyncHttpError } from '../src/sync/transport';
import { openTestStore, type TestStore } from '../src/testing/store';

jest.mock(
  'react-native-safe-area-context',
  () => jest.requireActual('react-native-safe-area-context/jest/mock').default,
);

describe('App', () => {
  let store: TestStore;

  beforeEach(async () => {
    store = await openTestStore();
  });

  afterEach(async () => {
    await store.db.close();
  });

  const renderApp = () => render(<App openStore={async () => store} />);

  it('shows the app name and an empty patient list', async () => {
    await renderApp();

    expect(screen.getByText('fieldsync')).toBeOnTheScreen();
    expect(screen.getByText('Offline-first field data collection')).toBeOnTheScreen();
    expect(await screen.findByText('No patients yet.')).toBeOnTheScreen();
    expect(screen.getByText('All changes are saved on this device.')).toBeOnTheScreen();
  });

  it('registers a patient offline and queues the change for sync', async () => {
    await renderApp();
    await fireEvent.press(await screen.findByRole('button', { name: 'Add patient' }));

    await fireEvent.changeText(screen.getByLabelText('Given name'), ' Amara ');
    await fireEvent.changeText(screen.getByLabelText('Family name'), 'Okafor');
    await fireEvent.press(screen.getByRole('radio', { name: 'female' }));
    await fireEvent.changeText(screen.getByLabelText('Date of birth (optional)'), '1990-05-17');
    await fireEvent.changeText(
      screen.getByLabelText('Allergies (optional)'),
      'penicillin, peanuts, penicillin',
    );
    await fireEvent.press(screen.getByRole('button', { name: 'Save patient' }));

    expect(await screen.findByText('Okafor, Amara')).toBeOnTheScreen();
    expect(screen.getByText('female · born 1990-05-17')).toBeOnTheScreen();
    expect(screen.getByText('Allergies: penicillin, peanuts')).toBeOnTheScreen();
    expect(
      screen.getByText('Saved on this device. 1 change is waiting to sync.'),
    ).toBeOnTheScreen();

    const [entry] = await peekOutbox(store.db, 10);
    expect(entry.mutation).toMatchObject({
      entity: 'patient',
      op: 'create',
      fields: {
        given_name: 'Amara',
        family_name: 'Okafor',
        sex: 'female',
        date_of_birth: '1990-05-17',
        allergies: ['penicillin', 'peanuts'],
      },
    });
  });

  it('explains invalid input and saves nothing', async () => {
    await renderApp();
    await fireEvent.press(await screen.findByRole('button', { name: 'Add patient' }));

    await fireEvent.changeText(screen.getByLabelText('Date of birth (optional)'), '17/05/1990');
    await fireEvent.press(screen.getByRole('button', { name: 'Save patient' }));

    expect(screen.getByText('Enter a given name (up to 100 characters).')).toBeOnTheScreen();
    expect(screen.getByText('Enter a family name (up to 100 characters).')).toBeOnTheScreen();
    expect(screen.getByText('Choose one.')).toBeOnTheScreen();
    expect(screen.getByText('Use the form YYYY-MM-DD, for example 1990-05-17.')).toBeOnTheScreen();
    expect(await store.repo.pendingCount()).toBe(0);

    // Editing a field clears its message.
    await fireEvent.changeText(screen.getByLabelText('Given name'), 'Amara');
    expect(screen.queryByText('Enter a given name (up to 100 characters).')).toBeNull();
  });

  it('closes the form without saving on cancel', async () => {
    await renderApp();
    await fireEvent.press(await screen.findByRole('button', { name: 'Add patient' }));
    await fireEvent.changeText(screen.getByLabelText('Given name'), 'Amara');
    await fireEvent.press(screen.getByRole('button', { name: 'Cancel' }));

    expect(screen.getByRole('button', { name: 'Add patient' })).toBeOnTheScreen();
    expect(await store.repo.pendingCount()).toBe(0);
  });

  it('edits a patient and adds tags', async () => {
    await store.repo.create('patient', {
      given_name: 'Amara',
      family_name: 'Okafor',
      sex: 'female',
      allergies: ['penicillin'],
    });
    await renderApp();

    await fireEvent.press(await screen.findByText('Okafor, Amara'));
    expect(screen.getByText('Edit patient')).toBeOnTheScreen();
    expect(screen.getByLabelText('Allergies (optional)').props.value).toBe('penicillin');
    await fireEvent.changeText(screen.getByLabelText('Village (optional)'), 'Riverside');
    await fireEvent.changeText(screen.getByLabelText('Tags (optional)'), 'follow-up, home-visit');
    await fireEvent.press(screen.getByRole('button', { name: 'Save changes' }));

    expect(await screen.findByText('Tags: follow-up, home-visit')).toBeOnTheScreen();
    expect(screen.getByText('female · Riverside')).toBeOnTheScreen();
    const entries = await peekOutbox(store.db, 10);
    expect(entries[entries.length - 1].mutation.fields).toEqual({
      village: 'Riverside',
      tags: { add: ['follow-up', 'home-visit'] },
    });
  });

  it('leaves a patient unchanged when editing is cancelled', async () => {
    await store.repo.create('patient', {
      given_name: 'Amara',
      family_name: 'Okafor',
      sex: 'female',
    });
    await renderApp();

    await fireEvent.press(await screen.findByText('Okafor, Amara'));
    await fireEvent.changeText(screen.getByLabelText('Given name'), 'Ama');
    await fireEvent.press(screen.getByRole('button', { name: 'Cancel' }));

    expect(await screen.findByText('Okafor, Amara')).toBeOnTheScreen();
    expect(await store.repo.pendingCount()).toBe(1);
  });

  it('hides the sync button when no server is configured', async () => {
    await renderApp();
    await screen.findByText('No patients yet.');
    expect(screen.queryByRole('button', { name: 'Sync now' })).toBeNull();
  });

  it('syncs on request and reports the result', async () => {
    const sync = jest.fn().mockResolvedValue({ pushed: 1, rejected: 0, pulled: 3 });
    store.sync = { sync };
    await renderApp();

    await fireEvent.press(await screen.findByRole('button', { name: 'Sync now' }));

    expect(await screen.findByText('Synced: 1 sent, 3 received.')).toBeOnTheScreen();
    expect(sync).toHaveBeenCalledTimes(1);
  });

  it('syncs on its own when automatic sync is on', async () => {
    const sync = jest.fn().mockResolvedValue({ pushed: 0, rejected: 0, pulled: 2 });
    store.sync = { sync };
    store.autoSyncIntervalMs = 20;
    await renderApp();

    expect(await screen.findByText('Synced: 0 sent, 2 received.')).toBeOnTheScreen();
    expect(sync).toHaveBeenCalled();
  });

  it('explains a failed sync', async () => {
    store.sync = { sync: jest.fn().mockRejectedValue(new SyncHttpError(422, 'clock_drift', 'x')) };
    await renderApp();

    await fireEvent.press(await screen.findByRole('button', { name: 'Sync now' }));

    expect(await screen.findByText(/clock is ahead of the server/)).toBeOnTheScreen();
    expect(screen.getByRole('button', { name: 'Sync now' })).toBeOnTheScreen();
  });

  it('reports a database that cannot be opened', async () => {
    await render(<App openStore={() => Promise.reject(new Error('disk full'))} />);
    expect(await screen.findByText('The local database could not be opened.')).toBeOnTheScreen();
  });
});
