import { useEffect, useState } from 'react';
import { AppState, FlatList, Pressable, StyleSheet, Text, View } from 'react-native';

import type { Patient } from '../domain/types';
import { startAutoSync } from '../sync/auto-sync';
import { EnrollmentPanel } from './EnrollmentPanel';
import { PatientForm } from './PatientForm';
import { fieldLabel } from './review-labels';
import { useStore } from './store-context';
import { describeSyncError, describeSyncReport } from './sync-status';
import { colors } from './theme';

function describe(patient: Patient): string {
  return [
    patient.sex,
    patient.date_of_birth !== null ? `born ${patient.date_of_birth}` : null,
    patient.village,
  ]
    .filter((part) => part !== null)
    .join(' · ');
}

interface Props {
  onReviewConflicts?: () => void;
  onReviewRejected?: () => void;
}

/** Lists the patients stored on this device, and registers and edits them. */
export function PatientListScreen({ onReviewConflicts, onReviewRejected }: Props) {
  const { repo, sync, autoSyncIntervalMs, enrollment } = useStore();
  // Without an enrollment step the device counts as enrolled.
  const [enrolled, setEnrolled] = useState<boolean | null>(enrollment === undefined ? true : null);
  const [patients, setPatients] = useState<Patient[] | null>(null);
  const [pending, setPending] = useState(0);
  // Fields with an open conflict, by patient ID.
  const [conflicts, setConflicts] = useState<Map<string, string[]>>(new Map());
  const [rejected, setRejected] = useState(0);
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<Patient | null>(null);
  const [loadError, setLoadError] = useState(false);

  const [syncing, setSyncing] = useState(false);
  const [syncMessage, setSyncMessage] = useState<string | null>(null);
  // Bumped after every save or sync to load the list again.
  const [version, setVersion] = useState(0);

  const syncNow = async () => {
    if (sync === null) {
      return;
    }
    setSyncing(true);
    try {
      setSyncMessage(describeSyncReport(await sync.sync()));
    } catch (error) {
      setSyncMessage(describeSyncError(error));
    } finally {
      setSyncing(false);
      setVersion((v) => v + 1);
    }
  };

  useEffect(() => {
    let cancelled = false;
    enrollment?.isEnrolled().then(
      (value) => {
        if (!cancelled) {
          setEnrolled(value);
        }
      },
      () => {
        if (!cancelled) {
          setEnrolled(false);
        }
      },
    );
    return () => {
      cancelled = true;
    };
  }, [enrollment]);

  // Sync on its own while the app is in the foreground, and as soon as it
  // comes back to the foreground.
  useEffect(() => {
    if (sync === null || autoSyncIntervalMs === undefined || enrolled !== true) {
      return;
    }
    return startAutoSync({
      sync: () => sync.sync(),
      intervalMs: autoSyncIntervalMs,
      active: AppState.currentState !== 'background' && AppState.currentState !== 'inactive',
      subscribe: (listener) => {
        const subscription = AppState.addEventListener('change', (state) =>
          listener(state === 'active'),
        );
        return () => subscription.remove();
      },
      onResult: (result) => {
        setSyncMessage(
          result.ok ? describeSyncReport(result.report) : describeSyncError(result.error),
        );
        setVersion((v) => v + 1);
      },
    });
  }, [sync, autoSyncIntervalMs, enrolled]);

  useEffect(() => {
    let cancelled = false;
    Promise.all([
      repo.list('patient', { orderBy: ['family_name', 'given_name'] }),
      repo.pendingCount(),
      repo.conflicts(),
      repo.rejectedCount(),
    ]).then(
      ([list, count, open, rejectedCount]) => {
        if (!cancelled) {
          const byPatient = new Map<string, string[]>();
          for (const c of open) {
            byPatient.set(c.entityId, [...(byPatient.get(c.entityId) ?? []), c.field]);
          }
          setPatients(list);
          setPending(count);
          setConflicts(byPatient);
          setRejected(rejectedCount);
          setLoadError(false);
        }
      },
      () => {
        if (!cancelled) {
          setLoadError(true);
        }
      },
    );
    return () => {
      cancelled = true;
    };
  }, [repo, version]);

  if (loadError) {
    return <Text style={styles.error}>Patients could not be loaded.</Text>;
  }
  if (patients === null) {
    return <Text style={styles.muted}>Loading patients…</Text>;
  }

  return (
    <View style={styles.screen}>
      <Text style={styles.status} accessibilityLiveRegion="polite">
        {pending === 0
          ? 'All changes are saved on this device.'
          : `Saved on this device. ${pending} ${pending === 1 ? 'change is' : 'changes are'} waiting to sync.`}
      </Text>
      {sync !== null && enrolled === false && (
        <EnrollmentPanel
          onEnrolled={() => {
            setEnrolled(true);
            setSyncMessage('This device is enrolled. It will sync with the server.');
          }}
        />
      )}
      {sync !== null && enrolled === true && (
        <View style={styles.syncRow}>
          <Pressable
            accessibilityRole="button"
            accessibilityState={{ disabled: syncing }}
            disabled={syncing}
            onPress={syncNow}
            style={styles.syncButton}
          >
            <Text>{syncing ? 'Syncing…' : 'Sync now'}</Text>
          </Pressable>
          {syncMessage !== null && (
            <Text style={styles.syncMessage} accessibilityLiveRegion="polite">
              {syncMessage}
            </Text>
          )}
        </View>
      )}
      {conflicts.size > 0 && (
        <Pressable
          accessibilityRole="button"
          onPress={onReviewConflicts}
          style={[styles.syncButton, styles.attention]}
        >
          <Text style={styles.attentionText}>
            Review conflicts ({[...conflicts.values()].flat().length})
          </Text>
        </Pressable>
      )}
      {rejected > 0 && (
        <Pressable
          accessibilityRole="button"
          onPress={onReviewRejected}
          style={[styles.syncButton, styles.attention]}
        >
          <Text style={styles.attentionText}>Rejected changes ({rejected})</Text>
        </Pressable>
      )}
      {adding || editing !== null ? (
        <PatientForm
          key={editing?.id ?? 'new'}
          patient={editing ?? undefined}
          conflictFields={editing === null ? [] : (conflicts.get(editing.id) ?? [])}
          onCancel={() => {
            setAdding(false);
            setEditing(null);
          }}
          onSaved={() => {
            setAdding(false);
            setEditing(null);
            setVersion((v) => v + 1);
          }}
        />
      ) : (
        <Pressable accessibilityRole="button" onPress={() => setAdding(true)} style={styles.add}>
          <Text style={styles.addText}>Add patient</Text>
        </Pressable>
      )}
      <FlatList
        data={patients}
        keyExtractor={(p) => p.id}
        ListEmptyComponent={<Text style={styles.muted}>No patients yet.</Text>}
        renderItem={({ item }) => (
          <Pressable
            accessibilityRole="button"
            accessibilityHint="Opens the patient for editing"
            onPress={() => {
              setAdding(false);
              setEditing(item);
            }}
            style={styles.row}
          >
            <Text style={styles.name}>
              {item.family_name}, {item.given_name}
            </Text>
            <Text style={styles.muted}>{describe(item)}</Text>
            {item.allergies !== null && item.allergies.length > 0 && (
              <Text style={styles.allergies}>Allergies: {item.allergies.join(', ')}</Text>
            )}
            {item.tags.length > 0 && <Text style={styles.muted}>Tags: {item.tags.join(', ')}</Text>}
            {conflicts.has(item.id) && (
              <Text style={styles.attentionText}>
                Needs review: {conflicts.get(item.id)!.map(fieldLabel).join(', ')}
              </Text>
            )}
          </Pressable>
        )}
      />
    </View>
  );
}

const styles = StyleSheet.create({
  screen: { flex: 1, gap: 12 },
  status: { color: colors.muted },
  syncRow: { gap: 4 },
  syncButton: {
    alignSelf: 'flex-start',
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: 6,
    paddingHorizontal: 16,
    paddingVertical: 8,
  },
  syncMessage: { color: colors.muted },
  attention: { borderColor: colors.warning },
  attentionText: { color: colors.warning, fontWeight: '600' },
  add: {
    alignSelf: 'flex-start',
    backgroundColor: colors.primary,
    borderRadius: 6,
    paddingHorizontal: 16,
    paddingVertical: 10,
  },
  addText: { color: colors.onPrimary, fontWeight: '600' },
  row: {
    paddingVertical: 12,
    borderBottomWidth: StyleSheet.hairlineWidth,
    borderBottomColor: colors.border,
    gap: 2,
  },
  name: { fontSize: 16, fontWeight: '600', color: colors.text },
  muted: { color: colors.muted },
  allergies: { color: colors.warning },
  error: { color: colors.error },
});
