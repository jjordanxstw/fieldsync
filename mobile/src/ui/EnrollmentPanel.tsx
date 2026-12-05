import { useState } from 'react';
import { Pressable, StyleSheet, Text, TextInput, View } from 'react-native';

import { useStore } from './store-context';
import { describeEnrollmentError } from './sync-status';
import { colors } from './theme';

/**
 * Enrolls the device with the code from the clinic's coordinator. Until
 * then the app works offline and does not sync.
 */
export function EnrollmentPanel({ onEnrolled }: { onEnrolled: () => void }) {
  const { enrollment } = useStore();
  const [code, setCode] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const empty = code.trim() === '';

  const enroll = async () => {
    if (enrollment === undefined) {
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await enrollment.enroll(code.trim());
      onEnrolled();
    } catch (e) {
      setError(describeEnrollmentError(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <View style={styles.panel}>
      <Text style={styles.heading} accessibilityRole="header">
        Enroll this device
      </Text>
      <Text style={styles.muted}>
        To sync, enter the enrollment code from your clinic&apos;s coordinator. Patients are saved
        on this device in the meantime.
      </Text>
      <TextInput
        accessibilityLabel="Enrollment code"
        autoCapitalize="characters"
        autoCorrect={false}
        placeholder="XXXX-XXXX-XXXX"
        value={code}
        onChangeText={setCode}
        style={styles.input}
      />
      {error !== null && (
        <Text style={styles.error} accessibilityLiveRegion="polite">
          {error}
        </Text>
      )}
      <Pressable
        accessibilityRole="button"
        accessibilityState={{ disabled: busy || empty }}
        disabled={busy || empty}
        onPress={enroll}
        style={[styles.button, (busy || empty) && styles.disabled]}
      >
        <Text style={styles.buttonText}>{busy ? 'Enrolling…' : 'Enroll device'}</Text>
      </Pressable>
    </View>
  );
}

const styles = StyleSheet.create({
  panel: { gap: 8, padding: 12, borderRadius: 8, backgroundColor: colors.surface },
  heading: { fontSize: 16, fontWeight: '600', color: colors.text },
  muted: { color: colors.muted },
  input: {
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: 6,
    paddingHorizontal: 10,
    paddingVertical: 8,
    backgroundColor: colors.background,
    letterSpacing: 2,
  },
  error: { color: colors.error },
  button: {
    alignSelf: 'flex-start',
    backgroundColor: colors.primary,
    borderRadius: 6,
    paddingHorizontal: 16,
    paddingVertical: 10,
  },
  disabled: { opacity: 0.5 },
  buttonText: { color: colors.onPrimary, fontWeight: '600' },
});
