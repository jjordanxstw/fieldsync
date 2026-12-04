import { render, screen } from '@testing-library/react-native';

import App from '../App';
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
});
