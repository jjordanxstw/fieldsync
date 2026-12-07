import { SyncHttpError } from '../sync/transport';
import { EnrollmentError, NotEnrolledError } from '../sync/device-auth';
import { describeEnrollmentError, describeSyncError, describeSyncReport } from './sync-status';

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

describe('enrollment messages', () => {
  it('asks for a new code when the server no longer accepts the device', () => {
    expect(describeSyncError(new NotEnrolledError())).toMatch(/new enrollment code/);
    expect(describeSyncError(new SyncHttpError(401, 'unauthorized', 'x'))).toMatch(
      /new enrollment code/,
    );
  });

  it('explains each enrollment failure', () => {
    expect(describeEnrollmentError(new EnrollmentError('invalid_enrollment_code', 'x'))).toMatch(
      /not valid, has expired or was already used/,
    );
    expect(describeEnrollmentError(new EnrollmentError('device_exists', 'x'))).toMatch(
      /already enrolled/,
    );
    expect(describeEnrollmentError(new EnrollmentError('rate_limited', 'x'))).toMatch(
      /Wait a minute/,
    );
    expect(describeEnrollmentError(new EnrollmentError('unreachable', 'x'))).toMatch(
      /when you are online/,
    );
    expect(describeEnrollmentError(new EnrollmentError('server_error', 'x'))).toMatch(
      /try again later/,
    );
    expect(describeEnrollmentError(new Error('boom'))).toMatch(/try again later/);
  });
});
