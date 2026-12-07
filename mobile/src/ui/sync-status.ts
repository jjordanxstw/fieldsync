import { EnrollmentError, NotEnrolledError } from '../sync/device-auth';
import { SyncHttpError } from '../sync/transport';
import type { SyncReport } from '../sync/sync-client';

/** A short, plain-language summary of a finished sync. */
export function describeSyncReport(report: SyncReport): string {
  const parts = [`Synced: ${report.pushed} sent, ${report.pulled} received.`];
  if (report.rejected > 0) {
    parts.push(
      report.rejected === 1
        ? '1 change was rejected and needs review.'
        : `${report.rejected} changes were rejected and need review.`,
    );
  }
  return parts.join(' ');
}

/** Explains a failed sync. Local data is never lost when sync fails. */
export function describeSyncError(error: unknown): string {
  if (
    error instanceof NotEnrolledError ||
    (error instanceof SyncHttpError && error.status === 401)
  ) {
    return 'The server no longer accepts this device. Ask your coordinator for a new enrollment code.';
  }
  if (error instanceof SyncHttpError && error.code === 'clock_drift') {
    return "Sync paused: this device's clock is ahead of the server. Check the date and time settings.";
  }
  if (error instanceof SyncHttpError && error.status >= 500) {
    return 'The sync server had a problem. Your changes are safe on this device; try again later.';
  }
  return 'Could not sync. Your changes are safe on this device; try again when you are online.';
}

/** Explains a failed enrollment. */
export function describeEnrollmentError(error: unknown): string {
  if (error instanceof EnrollmentError) {
    switch (error.code) {
      case 'invalid_enrollment_code':
        return 'That code is not valid, has expired or was already used. Check it with your coordinator.';
      case 'device_exists':
        return 'This device is already enrolled. Ask your coordinator to reset it.';
      case 'rate_limited':
        return 'Too many enrollment attempts from this network. Wait a minute, then try again.';
      case 'unreachable':
        return 'Could not reach the server. Try again when you are online.';
    }
  }
  return 'Enrollment failed. Please try again later.';
}
