# 10. Device authentication with enrollment codes and short-lived tokens

- Status: Accepted
- Date: 2026-12-05

## Context

Until Phase 5, anyone who could reach the server could push and pull every
record. Health data needs every request tied to a known device of a known
clinic, so that access can be granted when a tablet joins a mobile unit and
taken away when it is lost.

The constraints:

- Devices are offline most of the time, and a health worker may not have an
  account or an email address. Enrolling a tablet must work with what is at
  hand at the clinic.
- Credentials on the device must survive weeks offline, but a stolen
  credential must stop working once revoked.
- Checking a request must be cheap: pulls are frequent.
- No secrets in the repository, and no new identity provider to run.
- Few dependencies, as elsewhere in the server
  ([ADR 0005](0005-postgresql-access-with-pgx-and-goose-migrations.md)).

## Decision

- **Clinics** are created by an operator with an admin command
  (`fieldsync-server clinic create --name ...`). Every device belongs to one
  clinic, and the clinic in a device's token is what tenancy scopes the data
  by.
- **Enrollment codes** join devices to a clinic. An operator creates one
  with `fieldsync-server enrollment create --clinic ID [--uses N] [--ttl
  24h]` and reads it to the health worker, who types it into the app. Codes
  are 12 characters of Crockford base32 (60 bits), shown as `7KQF-9M2X-T4BD`;
  typing is forgiving (case, spaces, O for 0, I or L for 1). A code can
  enroll a set number of devices (one by default) until it expires. Only its
  SHA-256 is stored.
- **Registration** (`POST /v2/devices/register`) takes the device ID and a
  code, and returns a **device secret**: 32 random bytes that only the
  device knows. The server stores its SHA-256. The app keeps the secret in
  the platform keystore (expo-secure-store).
- **Access tokens** are short-lived (15 minutes by default) and signed with
  HMAC-SHA256 by a server key from `FIELDSYNC_TOKEN_KEY`. A token carries
  the device ID, the clinic ID and its expiry. The app gets a new one from
  `POST /v2/devices/token` with its secret whenever the server answers 401.
  Checking a token needs no database query.
- **Push and pull** require `Authorization: Bearer <token>`. A push whose
  `device_id` is not the token's device is refused (403).
- **Revocation** (`fieldsync-server device revoke ID`) stops a device from
  getting new tokens. The token it holds stays valid until it expires, so
  revocation takes effect within the token lifetime.
- The token format is a small standard-library implementation
  (`v1.<payload>.<signature>`, base64url), with constant-time comparison.
- The server refuses to start without a token key of at least 32 bytes.
  Tests generate random keys, CI generates one per run, and the deployment
  docs show `openssl rand -base64 32`.

## Alternatives considered

- **JWT with a library (golang-jwt).** A well-known format, but the server
  is the only issuer and the only verifier, so the format's flexibility (and
  its history of algorithm confusion bugs) buys nothing. Our format has one
  algorithm and one version.
- **An identity provider (Keycloak, Auth0) with OAuth device flow.** The
  right answer once health workers have accounts and single sign-on, but it
  is a service to run or pay for, and the device flow needs a second screen
  with a network.
- **Mutual TLS with a certificate per device.** Strong, but needs a private
  certificate authority, certificate rotation on devices that are offline
  for weeks, and TLS termination that passes client certificates through.
- **Long-lived API keys per device.** Simple, but every request would need a
  database lookup to honour revocation, and a leaked key works until
  someone notices.
- **Checking revocation on every request.** Immediate, at the cost of a
  query per pull; with 15-minute tokens, the delay was judged acceptable.

## Consequences

- Operators need shell access to the server (or its container) to create
  clinics and codes. A web admin UI is future work.
- Losing the device secret (for example after reinstalling the app) means
  enrolling again with a new code; the old device ID stays registered.
- Rotating `FIELDSYNC_TOKEN_KEY` invalidates every token at once; devices
  recover by asking for new ones with their secrets.
- The registration and token endpoints are not rate limited yet. Codes have
  60 bits of entropy and expire, and secrets have 256, so guessing is not
  practical, but a reverse proxy should rate-limit them in production.
- Authentication was added to protocol v2 before its first release, so the
  version stays at v2.
