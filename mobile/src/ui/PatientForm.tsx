import { useState } from 'react';
import { Pressable, StyleSheet, Text, TextInput, View } from 'react-native';

import { InvalidWriteError } from '../data/repository';
import { SEX_VALUES } from '../domain/schema';
import type { Patient } from '../domain/types';
import {
  emptyPatientForm,
  type FormErrors,
  fromPatient,
  messageFor,
  type PatientFormText,
  toPatientInput,
  toPatientUpdate,
} from './patient-form-values';
import { useStore } from './store-context';
import { colors } from './theme';

interface Props {
  /** The patient to edit; registers a new patient when absent. */
  patient?: Patient;
  /** Fields of `patient` with an open conflict. */
  conflictFields?: readonly string[];
  onSaved: (patient: Patient) => void;
  onCancel: () => void;
}

type TextField = Exclude<keyof PatientFormText, 'sex'>;

const textFields: { name: TextField; label: string; placeholder?: string }[] = [
  { name: 'given_name', label: 'Given name' },
  { name: 'family_name', label: 'Family name' },
  { name: 'date_of_birth', label: 'Date of birth (optional)', placeholder: 'YYYY-MM-DD' },
  { name: 'village', label: 'Village (optional)' },
  { name: 'phone', label: 'Phone (optional)' },
  { name: 'allergies', label: 'Allergies (optional)', placeholder: 'Separate with commas' },
  { name: 'tags', label: 'Tags (optional)', placeholder: 'For example follow-up, home-visit' },
];

const conflictNote =
  'Another device changed this at the same time. Review it under conflicts; saving here keeps the conflict open.';

/** Form for registering a new patient or editing one. Saving works offline. */
export function PatientForm({ patient, conflictFields = [], onSaved, onCancel }: Props) {
  const { repo } = useStore();
  const [text, setText] = useState<PatientFormText>(
    patient === undefined ? emptyPatientForm : fromPatient(patient),
  );
  const [errors, setErrors] = useState<FormErrors>({});
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);

  const set = <K extends keyof PatientFormText>(name: K, value: PatientFormText[K]) => {
    setText((current) => ({ ...current, [name]: value }));
    setErrors((current) => ({ ...current, [name]: undefined }));
  };

  const persist = async (write: () => Promise<Patient>) => {
    setSaving(true);
    setSaveError(null);
    try {
      onSaved(await write());
    } catch (error) {
      if (error instanceof InvalidWriteError && error.error.field !== undefined) {
        setErrors({ [error.error.field]: messageFor(error.error.field) });
      } else {
        setSaveError('The patient could not be saved. Please try again.');
      }
    } finally {
      setSaving(false);
    }
  };

  const save = async () => {
    if (patient === undefined) {
      const result = toPatientInput(text);
      if (!result.ok) {
        setErrors(result.errors);
        return;
      }
      await persist(() => repo.create('patient', result.input));
    } else {
      const result = toPatientUpdate(text, patient);
      if (!result.ok) {
        setErrors(result.errors);
        return;
      }
      await persist(() => repo.update('patient', patient.id, result.input));
    }
  };

  return (
    <View style={styles.form}>
      <Text style={styles.heading} accessibilityRole="header">
        {patient === undefined ? 'New patient' : 'Edit patient'}
      </Text>
      {textFields.slice(0, 2).map((f) => (
        <Field
          key={f.name}
          {...f}
          value={text[f.name]}
          error={errors[f.name]}
          note={conflictFields.includes(f.name) ? conflictNote : undefined}
          onChange={set}
        />
      ))}
      <Text style={styles.label} nativeID="sex-label">
        Sex
      </Text>
      <View
        style={styles.choices}
        accessibilityRole="radiogroup"
        accessibilityLabelledBy="sex-label"
      >
        {SEX_VALUES.map((value) => (
          <Pressable
            key={value}
            accessibilityRole="radio"
            accessibilityState={{ checked: text.sex === value }}
            onPress={() => set('sex', value)}
            style={[styles.choice, text.sex === value && styles.choiceSelected]}
          >
            <Text style={text.sex === value ? styles.choiceTextSelected : undefined}>{value}</Text>
          </Pressable>
        ))}
      </View>
      {errors.sex !== undefined && <Text style={styles.error}>{errors.sex}</Text>}
      {textFields.slice(2).map((f) => (
        <Field
          key={f.name}
          {...f}
          value={text[f.name]}
          error={errors[f.name]}
          note={conflictFields.includes(f.name) ? conflictNote : undefined}
          onChange={set}
        />
      ))}
      {saveError !== null && <Text style={styles.error}>{saveError}</Text>}
      <View style={styles.actions}>
        <Pressable accessibilityRole="button" onPress={onCancel} style={styles.secondary}>
          <Text>Cancel</Text>
        </Pressable>
        <Pressable
          accessibilityRole="button"
          accessibilityState={{ disabled: saving }}
          disabled={saving}
          onPress={save}
          style={styles.primary}
        >
          <Text style={styles.primaryText}>
            {saving ? 'Saving…' : patient === undefined ? 'Save patient' : 'Save changes'}
          </Text>
        </Pressable>
      </View>
    </View>
  );
}

function Field({
  name,
  label,
  placeholder,
  value,
  error,
  note,
  onChange,
}: {
  name: TextField;
  label: string;
  placeholder?: string;
  value: string;
  error?: string;
  /** A warning shown under the field. */
  note?: string;
  onChange: (name: TextField, value: string) => void;
}) {
  return (
    <View style={styles.field}>
      <Text style={styles.label}>{label}</Text>
      <TextInput
        accessibilityLabel={label}
        placeholder={placeholder}
        value={value}
        onChangeText={(v) => onChange(name, v)}
        style={[styles.input, error !== undefined && styles.inputError]}
      />
      {note !== undefined && <Text style={styles.note}>{note}</Text>}
      {error !== undefined && <Text style={styles.error}>{error}</Text>}
    </View>
  );
}

const styles = StyleSheet.create({
  form: { gap: 8, padding: 16, backgroundColor: colors.surface, borderRadius: 8 },
  heading: { fontSize: 20, fontWeight: '600' },
  field: { gap: 4 },
  label: { fontWeight: '500' },
  input: {
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: 6,
    paddingHorizontal: 10,
    paddingVertical: 8,
    backgroundColor: colors.background,
  },
  inputError: { borderColor: colors.error },
  error: { color: colors.error },
  note: { color: colors.warning },
  choices: { flexDirection: 'row', flexWrap: 'wrap', gap: 8 },
  choice: {
    borderWidth: 1,
    borderColor: colors.border,
    borderRadius: 16,
    paddingHorizontal: 12,
    paddingVertical: 6,
  },
  choiceSelected: { backgroundColor: colors.primary, borderColor: colors.primary },
  choiceTextSelected: { color: colors.onPrimary },
  actions: { flexDirection: 'row', justifyContent: 'flex-end', gap: 12, marginTop: 8 },
  secondary: { paddingHorizontal: 16, paddingVertical: 10 },
  primary: {
    backgroundColor: colors.primary,
    borderRadius: 6,
    paddingHorizontal: 16,
    paddingVertical: 10,
  },
  primaryText: { color: colors.onPrimary, fontWeight: '600' },
});
