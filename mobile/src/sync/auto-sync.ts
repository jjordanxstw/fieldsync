/**
 * Automatic sync: runs a sync on an interval while the app is in the
 * foreground, and as soon as it returns to the foreground. Framework-free,
 * so it is tested with fake timers; the UI passes React Native's AppState.
 */

/** Calls `listener` with `true` when the app becomes active, `false` when it leaves. */
export type AppStateSubscriber = (listener: (active: boolean) => void) => () => void;

export interface AutoSyncOptions<R> {
  /** Runs one sync. Concurrent calls are expected to share one run. */
  sync: () => Promise<R>;
  /** Time between syncs while the app is active. */
  intervalMs: number;
  /** Whether the app is active when auto sync starts. */
  active: boolean;
  subscribe: AppStateSubscriber;
  /** Called after every automatic sync, with its report or its error. */
  onResult?: (result: { ok: true; report: R } | { ok: false; error: unknown }) => void;
}

/**
 * Starts automatic sync and returns a function that stops it. A failed sync
 * is reported and retried at the next tick; it never throws.
 */
export function startAutoSync<R>(options: AutoSyncOptions<R>): () => void {
  let timer: ReturnType<typeof setInterval> | null = null;
  let stopped = false;

  const run = () => {
    options.sync().then(
      (report) => {
        if (!stopped) {
          options.onResult?.({ ok: true, report });
        }
      },
      (error: unknown) => {
        if (!stopped) {
          options.onResult?.({ ok: false, error });
        }
      },
    );
  };
  const resume = () => {
    if (timer === null) {
      timer = setInterval(run, options.intervalMs);
    }
  };
  const pause = () => {
    if (timer !== null) {
      clearInterval(timer);
      timer = null;
    }
  };

  if (options.active) {
    resume();
  }
  const unsubscribe = options.subscribe((active) => {
    if (active) {
      run();
      resume();
    } else {
      pause();
    }
  });
  return () => {
    stopped = true;
    pause();
    unsubscribe();
  };
}
