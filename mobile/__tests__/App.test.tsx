import { render, screen } from '@testing-library/react-native';

import App from '../App';

describe('App', () => {
  it('shows the app name and tagline', async () => {
    await render(<App />);

    expect(screen.getByText('fieldsync')).toBeOnTheScreen();
    expect(screen.getByText('Offline-first field data collection')).toBeOnTheScreen();
  });
});
