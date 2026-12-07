# 12. Encrypt the device database with SQLCipher

- Status: Accepted
- Date: 2026-12-05

## Context

Tablets in mobile clinics get lost and stolen. The app keeps patient
records offline for days, so a device holds a meaningful amount of health
data at any time. Without encryption at rest, anyone with the device and a
cable (or a backup) can read the SQLite file.

Constraints: the app is built with Expo (SDK 58), the database is
expo-sqlite behind the `SqlDatabase` interface
([ADR 0004](0004-sqlite-interface-tested-with-node-sqlite.md)), and the key
must not be something a health worker has to type every morning.

## Decision

- Build the app with **SQLCipher**, through the expo-sqlite config plugin
  (`["expo-sqlite", { "useSQLCipher": true }]` in `app.json`).
- On first launch, generate a random **256-bit key** and store it in the
  platform keystore with expo-secure-store (iOS keychain, Android keystore),
  readable only when the device is unlocked and never migrated to another
  device (`WHEN_UNLOCKED_THIS_DEVICE_ONLY`; the secure-store plugin also
  excludes it from Android backups). The device secret of
  [ADR 0010](0010-device-authentication-with-enrollment-codes.md) is stored
  the same way.
- Open the database as `fieldsync-encrypted.db` and, before keying, check
  `PRAGMA cipher_version`: without SQLCipher, `PRAGMA key` is silently
  ignored and the file would be plain text. Then set the raw key
  (`PRAGMA key = "x'...'"`, no key derivation, because the key is random)
  and read `sqlite_master` to confirm the key works.
- A **release build without SQLCipher refuses to store data** and says so.
  A **development build** without it (Expo Go cannot load SQLCipher) falls
  back to a separate, unencrypted `fieldsync.db` and shows a warning to use
  synthetic data only.
- Transactions run on the keyed connection behind a lock in JavaScript.
  expo-sqlite's exclusive transactions open a second connection, which
  would not have the key.

## Alternatives considered

- **Encrypt individual fields in JavaScript.** Works in Expo Go, but every
  query on an encrypted column breaks (sorting, filtering), and the
  metadata (which records exist, when they changed) stays readable.
- **Rely on full-disk encryption of the device.** Modern phones encrypt
  storage, but a device that is unlocked, or an unencrypted backup, exposes
  the file; and clinics may use older Android tablets.
- **A passphrase typed by the health worker.** Stronger against someone who
  can unlock the device, but it would be forgotten, written on the tablet,
  or shared, and losing it loses the unsynced data.
- **op-sqlite or react-native-quick-sqlite with SQLCipher.** Comparable, but
  they replace the Expo module the app already uses for no gain here.

## Consequences

Limitations, documented for operators:

- The key protects a **locked or powered-off** device and its file copies.
  It does not protect against someone who can unlock the device, or
  malware running on a rooted or jailbroken device: the app itself can read
  the key.
- **Expo Go runs unencrypted.** Real patient data needs a development or
  release build (`npx expo run:android`, EAS Build).
- If the keystore loses the key (for example on Android after some OS
  resets, or on iOS after restoring a backup to a new phone), the database
  cannot be opened again. Unsynced changes on that device are lost; synced
  data comes back from the server after enrolling again.
- Databases written by earlier development builds (`fieldsync.db`) are not
  converted; release builds never read them.
- SQLCipher adds a few megabytes to the app and a small cost per page read
  and written.
