import { type AppStateSubscriber, startAutoSync } from './auto-sync';

/** A fake app state that tests switch between foreground and background. */
function fakeAppState() {
  const listeners = new Set<(active: boolean) => void>();
  const subscribe: AppStateSubscriber = (listener) => {
    listeners.add(listener);
    return () => listeners.delete(listener);
  };
  return {
    subscribe,
    set: (active: boolean) => listeners.forEach((l) => l(active)),
    count: () => listeners.size,
  };
}

/** Lets pending promise callbacks run. */
const settle = () => Promise.resolve().then(() => undefined);

describe('startAutoSync', () => {
  beforeEach(() => {
    jest.useFakeTimers();
  });

  afterEach(() => {
    jest.useRealTimers();
  });

  it('syncs on every interval while the app is active', async () => {
    const app = fakeAppState();
    const sync = jest.fn().mockResolvedValue('report');
    const onResult = jest.fn();
    const stop = startAutoSync({
      sync,
      intervalMs: 1000,
      active: true,
      subscribe: app.subscribe,
      onResult,
    });

    expect(sync).not.toHaveBeenCalled();
    jest.advanceTimersByTime(3000);
    await settle();
    expect(sync).toHaveBeenCalledTimes(3);
    expect(onResult).toHaveBeenLastCalledWith({ ok: true, report: 'report' });
    stop();
  });

  it('pauses in the background and syncs as soon as the app returns', async () => {
    const app = fakeAppState();
    const sync = jest.fn().mockResolvedValue('report');
    const stop = startAutoSync({ sync, intervalMs: 1000, active: false, subscribe: app.subscribe });

    jest.advanceTimersByTime(5000);
    expect(sync).not.toHaveBeenCalled();

    app.set(true);
    expect(sync).toHaveBeenCalledTimes(1);
    jest.advanceTimersByTime(1000);
    expect(sync).toHaveBeenCalledTimes(2);

    app.set(false);
    jest.advanceTimersByTime(5000);
    expect(sync).toHaveBeenCalledTimes(2);
    stop();
  });

  it('reports failures and keeps going', async () => {
    const app = fakeAppState();
    const error = new TypeError('Network request failed');
    const sync = jest.fn().mockRejectedValueOnce(error).mockResolvedValue('report');
    const onResult = jest.fn();
    const stop = startAutoSync({
      sync,
      intervalMs: 1000,
      active: true,
      subscribe: app.subscribe,
      onResult,
    });

    jest.advanceTimersByTime(1000);
    await settle();
    expect(onResult).toHaveBeenCalledWith({ ok: false, error });
    jest.advanceTimersByTime(1000);
    await settle();
    expect(onResult).toHaveBeenLastCalledWith({ ok: true, report: 'report' });
    stop();
  });

  it('stops syncing, stops listening and drops late results when stopped', async () => {
    const app = fakeAppState();
    let finish: (value: string) => void = () => undefined;
    const sync = jest.fn(() => new Promise<string>((resolve) => (finish = resolve)));
    const onResult = jest.fn();
    const stop = startAutoSync({
      sync,
      intervalMs: 1000,
      active: true,
      subscribe: app.subscribe,
      onResult,
    });

    jest.advanceTimersByTime(1000);
    stop();
    finish('late');
    await settle();
    jest.advanceTimersByTime(5000);

    expect(sync).toHaveBeenCalledTimes(1);
    expect(onResult).not.toHaveBeenCalled();
    expect(app.count()).toBe(0);
  });
});
