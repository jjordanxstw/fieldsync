import { createContext, type ReactNode, useContext } from 'react';

import type { AppStore } from '../data/open-store';

const StoreContext = createContext<AppStore | null>(null);

/** Makes the app store available to every screen below it. */
export function StoreProvider({ store, children }: { store: AppStore; children: ReactNode }) {
  return <StoreContext.Provider value={store}>{children}</StoreContext.Provider>;
}

/** Returns the app store. Must be used inside a `StoreProvider`. */
export function useStore(): AppStore {
  const store = useContext(StoreContext);
  if (store === null) {
    throw new Error('useStore must be used inside a StoreProvider');
  }
  return store;
}
