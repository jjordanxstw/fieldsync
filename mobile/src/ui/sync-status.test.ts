import { SyncHttpError } from '../sync/transport';
import { describeSyncError, describeSyncReport } from './sync-status';

describe('describeSyncReport', () => {
  it('summarizes what was sent and received', () => {
    expect(describeSyncReport({ pushed: 2, rejected: 0, pulled: 5 })).toBe(
      'Synced: 2 sent, 5 received.',
    );
  });

  it('mentions rejected changes', () => {
    expect(describeSyncReport({ pushed: 1, rejected: 1, pulled: 0 })).toBe(
      'Synced: 1 sent, 0 received. 1 change was rejected and needs review.',
    );
    expect(describeSyncReport({ pushed: 0, rejected: 3, pulled: 0 })).toBe(
      'Synced: 0 sent, 0 received. 3 changes were rejected and need review.',
    );
  });
});

describe('describeSyncError', () => {
  it('explains clock drift', () => {
    expect(describeSyncError(new SyncHttpError(422, 'clock_drift', 'x'))).toMatch(/clock is ahead/);
  });

  it('separates server problems from connection problems', () => {
    expect(describeSyncError(new SyncHttpError(503, undefined, 'x'))).toMatch(
      /server had a problem/,
    );
    expect(describeSyncError(new TypeError('Network request failed'))).toMatch(
      /when you are online/,
    );
    expect(describeSyncError(new SyncHttpError(400, 'invalid_cursor', 'x'))).toMatch(
      /Could not sync/,
    );
  });
});
