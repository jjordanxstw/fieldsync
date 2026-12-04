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
  if (error instanceof SyncHttpError && error.code === 'clock_drift') {
    return "Sync paused: this device's clock is ahead of the server. Check the date and time settings.";
  }
  if (error instanceof SyncHttpError && error.status >= 500) {
    return 'The sync server had a problem. Your changes are safe on this device; try again later.';
  }
  return 'Could not sync. Your changes are safe on this device; try again when you are online.';
}
