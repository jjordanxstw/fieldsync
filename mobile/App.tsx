import { StatusBar } from 'expo-status-bar';
import { useEffect, useState } from 'react';
import { StyleSheet, Text, View } from 'react-native';
import { SafeAreaProvider, SafeAreaView } from 'react-native-safe-area-context';

import { type AppStore, openAppStore } from './src/data/open-store';
import { EncryptionUnavailableError } from './src/db/expo-database';
import { MainScreen } from './src/ui/MainScreen';
import { StoreProvider } from './src/ui/store-context';
import { colors } from './src/ui/theme';

interface Props {
  /** Opens the local store. Tests replace it with an in-memory store. */
  openStore?: () => Promise<AppStore>;
}

export default function App({ openStore = openAppStore }: Props) {
  const [store, setStore] = useState<AppStore | null>(null);
  const [failure, setFailure] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    openStore().then(
      (opened) => {
        if (!cancelled) {
          setStore(opened);
        }
      },
      (error: unknown) => {
        if (!cancelled) {
          setFailure(
            error instanceof EncryptionUnavailableError
              ? 'This build of the app cannot encrypt the data on this device, so it does not store patients.'
              : 'The local database could not be opened.',
          );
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
          {failure !== null ? (
            <Text style={styles.error}>{failure}</Text>
          ) : store === null ? (
            <Text style={styles.subtitle}>Opening local database…</Text>
          ) : (
            <StoreProvider store={store}>
              {store.encrypted === false && (
                <Text style={styles.warning} accessibilityRole="alert">
                  This development build does not encrypt the data on this device. Use synthetic
                  data only.
                </Text>
              )}
              <MainScreen />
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
  warning: { color: colors.warning, fontWeight: '600' },
});
