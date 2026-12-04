import { useEffect, useState } from 'react';
import { FlatList, Pressable, StyleSheet, Text, View } from 'react-native';

import type { OpenConflict } from '../data/conflicts';
import { lookupField } from '../domain/schema';
import type { FieldValue } from '../domain/types';
import { describeOrigin, describeValue, fieldLabel, mergeCandidates } from './review-labels';
import { useStore } from './store-context';
import { colors } from './theme';

interface Props {
  onDone: () => void;
}

interface Item {
  conflict: OpenConflict;
  /** The record's name, as shown in the patient list. */
  title: string;
}

function keyOf(c: OpenConflict): string {
  return `${c.entity}/${c.entityId}/${c.field}`;
}

/**
 * Lists the open conflicts and lets a health worker keep one of the
 * competing values, or all the items of competing sets. A choice is saved on
 * the device at once and syncs like any other edit.
 */
export function ConflictReviewScreen({ onDone }: Props) {
  const { repo, deviceId } = useStore();
  const [items, setItems] = useState<Item[] | null>(null);
  const [loadError, setLoadError] = useState(false);
  const [message, setMessage] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [version, setVersion] = useState(0);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      const conflicts = await repo.conflicts();
      const loaded: Item[] = [];
      for (const conflict of conflicts) {
        const record =
          conflict.entity === 'patient' ? await repo.get('patient', conflict.entityId) : null;
        loaded.push({
          conflict,
          title:
            record === null ? conflict.entityId : `${record.family_name}, ${record.given_name}`,
        });
      }
      return loaded;
    })().then(
      (loaded) => {
        if (!cancelled) {
          setItems(loaded);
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

  const keep = async (item: Item, value: FieldValue) => {
    setBusy(true);
    try {
      const { entity, entityId, field } = item.conflict;
      await repo.resolveConflict(entity, entityId, field, value);
      setMessage(
        `Saved ${fieldLabel(field).toLowerCase()} for ${item.title}. It syncs with the next sync.`,
      );
    } catch {
      setMessage('The choice could not be saved. Please try again.');
    } finally {
      setBusy(false);
      setVersion((v) => v + 1);
    }
  };

  return (
    <View style={styles.screen}>
      <Text style={styles.heading} accessibilityRole="header">
        Conflicts to review
      </Text>
      <Pressable accessibilityRole="button" onPress={onDone} style={styles.back}>
        <Text>Back to patients</Text>
      </Pressable>
      {message !== null && (
        <Text style={styles.muted} accessibilityLiveRegion="polite">
          {message}
        </Text>
      )}
      {loadError ? (
        <Text style={styles.error}>Conflicts could not be loaded.</Text>
      ) : items === null ? (
        <Text style={styles.muted}>Loading conflicts…</Text>
      ) : (
        <FlatList
          data={items}
          keyExtractor={(item) => keyOf(item.conflict)}
          ListEmptyComponent={<Text style={styles.muted}>No conflicts to review.</Text>}
          renderItem={({ item }) => {
            const { conflict } = item;
            const isSet = lookupField(conflict.entity, conflict.field)?.type === 'string_set';
            return (
              <View style={styles.card}>
                <Text style={styles.title}>
                  {item.title}: {fieldLabel(conflict.field)}
                </Text>
                <Text style={styles.muted}>
                  These values were entered at the same time on different devices. Keep the right
                  one.
                </Text>
                {conflict.candidates.map((candidate) => (
                  <View key={candidate.hlc} style={styles.candidate}>
                    <Text style={styles.value}>{describeValue(candidate.value)}</Text>
                    <Text style={styles.muted}>From {describeOrigin(candidate.hlc, deviceId)}</Text>
                    <Pressable
                      accessibilityRole="button"
                      accessibilityLabel={`Keep ${describeValue(candidate.value)}`}
                      accessibilityState={{ disabled: busy }}
                      disabled={busy}
                      onPress={() => keep(item, candidate.value)}
                      style={styles.action}
                    >
                      <Text>Keep this value</Text>
                    </Pressable>
                  </View>
                ))}
                {isSet && (
                  <Pressable
                    accessibilityRole="button"
                    accessibilityLabel={`Keep all: ${describeValue(mergeCandidates(conflict.candidates))}`}
                    accessibilityState={{ disabled: busy }}
                    disabled={busy}
                    onPress={() => keep(item, mergeCandidates(conflict.candidates))}
                    style={styles.action}
                  >
                    <Text>
                      Keep every item ({describeValue(mergeCandidates(conflict.candidates))})
                    </Text>
                  </Pressable>
                )}
              </View>
            );
          }}
        />
      )}
    </View>
  );
}

const styles = StyleSheet.create({
  screen: { flex: 1, gap: 12 },
  heading: { fontSize: 20, fontWeight: '600', color: colors.text },
  back: {
    alignSelf: 'flex-start',
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: 6,
    paddingHorizontal: 16,
    paddingVertical: 8,
  },
  card: {
    gap: 6,
    padding: 12,
    marginBottom: 12,
    borderRadius: 8,
    backgroundColor: colors.surface,
  },
  title: { fontSize: 16, fontWeight: '600', color: colors.text },
  candidate: {
    gap: 2,
    paddingVertical: 8,
    borderTopWidth: StyleSheet.hairlineWidth,
    borderTopColor: colors.border,
  },
  value: { fontSize: 16, color: colors.text },
  action: {
    alignSelf: 'flex-start',
    borderWidth: 1,
    borderColor: colors.primary,
    borderRadius: 6,
    paddingHorizontal: 12,
    paddingVertical: 6,
    marginTop: 4,
  },
  muted: { color: colors.muted },
  error: { color: colors.error },
});
