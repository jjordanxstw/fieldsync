# 9. Switch screens with state until routes are needed

- Status: Accepted
- Date: 2026-12-05

## Context

Phase 3 adds the first screens beyond the patient list: a review screen for
open conflicts and one for changes the server rejected, plus editing a
patient. The Expo guidance in `mobile/AGENTS.md` recommends Expo Router for
navigation, with file-based routes in `src/app/`.

The app is still small: one list, one form and two review screens, with no
deep links, no tabs and no back stack deeper than one level. The UI tests
render `App` with an in-memory store, and the storage and sync layers do not
depend on the UI at all.

## Decision

- Keep a single root component, `MainScreen`, that switches between the
  patient list and the review screens with React state. Each review screen
  gets an `onDone` callback that returns to the list.
- Adopt Expo Router when the app needs what it provides: deep links (for
  example opening a patient from a notification), tabs, or a back stack
  deeper than one level. The visits, vitals and notes screens are the likely
  trigger.

## Alternatives considered

- **Expo Router now.** The recommended way, and the eventual target, but it
  adds several native dependencies (screens, linking, constants), a new
  entry point and a test setup with a router mock, for three screens that
  never need a URL.
- **React Navigation directly.** Same weight as Expo Router without the
  file-based routes that Expo recommends.

## Consequences

- No new dependencies, and the UI tests keep rendering `App` directly.
- The Android back button does not return from a review screen to the list
  yet; the screens show a "Back to patients" button instead.
- Moving to Expo Router later means turning each screen into a route file;
  the screens already take their data from the store context, not from
  props passed down a tree, so that move stays small.
