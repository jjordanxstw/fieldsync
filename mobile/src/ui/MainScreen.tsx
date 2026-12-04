import { useState } from 'react';

import { ConflictReviewScreen } from './ConflictReviewScreen';
import { PatientListScreen } from './PatientListScreen';
import { RejectedChangesScreen } from './RejectedChangesScreen';

type View = 'patients' | 'conflicts' | 'rejected';

/**
 * Switches between the patient list and the review screens. The app has only
 * a few screens and no deep links yet, so plain state is enough
 * (docs/adr/0009-switch-screens-with-state-until-routes-are-needed.md).
 */
export function MainScreen() {
  const [view, setView] = useState<View>('patients');
  const back = () => setView('patients');

  if (view === 'conflicts') {
    return <ConflictReviewScreen onDone={back} />;
  }
  if (view === 'rejected') {
    return <RejectedChangesScreen onDone={back} />;
  }
  return (
    <PatientListScreen
      onReviewConflicts={() => setView('conflicts')}
      onReviewRejected={() => setView('rejected')}
    />
  );
}
