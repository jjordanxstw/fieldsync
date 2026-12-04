import { useEffect, useState } from 'react';
import { FlatList, Pressable, StyleSheet, Text, View } from 'react-native';

import type { RejectedMutation } from '../data/outbox';
import { describeMutation, describeRejection } from './review-labels';
import { useStore } from './store-context';
import { colors } from './theme';

interface Props {
  onDone: () => void;
}

interface Item {
  rejected: RejectedMutation;
  title: string;
}

/**
 * Lists the changes the server rejected. A change can be sent again, which
 * helps when the rejection depended on the server's data, or discarded.
 */
export function RejectedChangesScreen({ onDone }: Props) {
  const { repo } = useStore();
  const [items, setItems] = useState<Item[] | null>(null);
  const [loadError, setLoadError] = useState(false);
  const [message, setMessage] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [version, setVersion] = useState(0);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      const loaded: Item[] = [];
      for (const rejected of await repo.rejected()) {
        const m = rejected.mutation;
        const record = m.entity === 'patient' ? await repo.get('patient', m.entity_id) : null;
        const name = record === null ? m.entity_id : `${record.family_name}, ${record.given_name}`;
        loaded.push({
          rejected,
          title: `${m.op === 'create' ? 'New' : 'Edited'} ${m.entity}: ${name}`,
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

  const act = async (item: Item, action: 'retry' | 'discard') => {
    setBusy(true);
    try {
      const id = item.rejected.mutation.id;
      if (action === 'retry') {
        await repo.retryRejected(id);
        setMessage('The change will be sent again with the next sync.');
      } else {
        await repo.discardRejected(id);
        setMessage(
          'Change discarded. Its values stay on this device until someone edits them again.',
        );
      }
    } catch {
      setMessage('That did not work. Please try again.');
    } finally {
      setBusy(false);
      setVersion((v) => v + 1);
    }
  };

  return (
    <View style={styles.screen}>
      <Text style={styles.heading} accessibilityRole="header">
        Rejected changes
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
        <Text style={styles.error}>Rejected changes could not be loaded.</Text>
      ) : items === null ? (
        <Text style={styles.muted}>Loading rejected changes…</Text>
      ) : (
        <FlatList
          data={items}
          keyExtractor={(item) => item.rejected.mutation.id}
          ListEmptyComponent={<Text style={styles.muted}>No rejected changes.</Text>}
          renderItem={({ item }) => (
            <View style={styles.card}>
              <Text style={styles.title}>{item.title}</Text>
              <Text>{describeMutation(item.rejected.mutation)}</Text>
              <Text style={styles.error}>{describeRejection(item.rejected.error)}</Text>
              <Text style={styles.muted}>
                Rejected {item.rejected.rejectedAt.slice(0, 16).replace('T', ' ')} UTC
              </Text>
              <View style={styles.actions}>
                <Pressable
                  accessibilityRole="button"
                  accessibilityLabel={`Send again: ${item.title}`}
                  accessibilityState={{ disabled: busy }}
                  disabled={busy}
                  onPress={() => act(item, 'retry')}
                  style={styles.action}
                >
                  <Text>Send again</Text>
                </Pressable>
                <Pressable
                  accessibilityRole="button"
                  accessibilityLabel={`Discard: ${item.title}`}
                  accessibilityState={{ disabled: busy }}
                  disabled={busy}
                  onPress={() => act(item, 'discard')}
                  style={styles.action}
                >
                  <Text>Discard</Text>
                </Pressable>
              </View>
            </View>
          )}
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
    gap: 4,
    padding: 12,
    marginBottom: 12,
    borderRadius: 8,
    backgroundColor: colors.surface,
  },
  title: { fontSize: 16, fontWeight: '600', color: colors.text },
  actions: { flexDirection: 'row', gap: 12, marginTop: 4 },
  action: {
    borderWidth: 1,
    borderColor: colors.primary,
    borderRadius: 6,
    paddingHorizontal: 12,
    paddingVertical: 6,
  },
  muted: { color: colors.muted },
  error: { color: colors.error },
});
