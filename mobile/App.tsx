import { StatusBar } from 'expo-status-bar';
import { useEffect, useState } from 'react';
import { StyleSheet, Text, View } from 'react-native';
import { SafeAreaProvider, SafeAreaView } from 'react-native-safe-area-context';

import { type AppStore, openAppStore } from './src/data/open-store';
import { PatientListScreen } from './src/ui/PatientListScreen';
import { StoreProvider } from './src/ui/store-context';
import { colors } from './src/ui/theme';

interface Props {
  /** Opens the local store. Tests replace it with an in-memory store. */
  openStore?: () => Promise<AppStore>;
}

export default function App({ openStore = openAppStore }: Props) {
  const [store, setStore] = useState<AppStore | null>(null);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    let cancelled = false;
    openStore().then(
      (opened) => {
        if (!cancelled) {
          setStore(opened);
        }
      },
      () => {
        if (!cancelled) {
          setFailed(true);
        }
      },
    );
    return () => {
      cancelled = true;
    };
  }, [openStore]);

  return (
    <SafeAreaProvider>
      <SafeAreaView style={styles.safeArea}>
        <View style={styles.container}>
          <Text style={styles.title} accessibilityRole="header">
            fieldsync
          </Text>
          <Text style={styles.subtitle}>Offline-first field data collection</Text>
          {failed ? (
            <Text style={styles.error}>The local database could not be opened.</Text>
          ) : store === null ? (
            <Text style={styles.subtitle}>Opening local database…</Text>
          ) : (
            <StoreProvider store={store}>
              <PatientListScreen />
            </StoreProvider>
          )}
        </View>
        <StatusBar style="auto" />
      </SafeAreaView>
    </SafeAreaProvider>
  );
}

const styles = StyleSheet.create({
  safeArea: { flex: 1, backgroundColor: colors.background },
  container: { flex: 1, padding: 16, gap: 8 },
  title: { fontSize: 28, fontWeight: '700', color: colors.text },
  subtitle: { fontSize: 16, color: colors.muted },
  error: { color: colors.error },
});
