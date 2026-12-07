# 15. HTTPS through Caddy, and rate limits in the server

- Status: Accepted
- Date: 2026-12-07

## Context

[ADR 0014](0014-deploy-with-docker-compose-on-one-host.md) left TLS to a
reverse proxy that the operator adds, because certificates depend on the
operator's domain, and the deployment guide listed TLS and rate limits on
the enrollment and token endpoints as work before real use. Devices send
access tokens and patient data on every request, so a deployment without
TLS is unsafe on any network but a lab's, and an operator who follows the
guide still has to choose, configure and test a proxy alone.

The enrollment and token endpoints accept requests from anyone. Enrollment
codes and device secrets are long enough that guessing them is hopeless,
but nothing stopped a client from sending as many requests as it liked.

## Decision

- **HTTPS:** `deploy/docker-compose.tls.yml`, used on top of the base
  compose file, adds [Caddy](https://caddyserver.com/) with a two-line
  `Caddyfile`. Caddy gets and renews a Let's Encrypt certificate for
  `FIELDSYNC_DOMAIN`, sends HSTS, and proxies to the server. The override
  publishes the server's own port on localhost only. With
  `FIELDSYNC_DOMAIN=localhost`, Caddy signs a certificate with its own local
  authority, which is how CI tests the setup.
- **Rate limits in the server, not the proxy:** `POST /v2/devices/register`
  and `POST /v2/devices/token` share a token bucket per client address:
  `FIELDSYNC_AUTH_RATE` requests per minute (default 60; 0 turns it off),
  as a burst or spread out. Over the limit, the server answers
  `429 rate_limited` with `Retry-After`. Buckets are kept in memory.
- **Client addresses behind a proxy:** the server believes
  `X-Forwarded-For` only from the addresses in
  `FIELDSYNC_TRUSTED_PROXIES`, and takes the right-most address in it that
  is not a trusted proxy. The TLS override pins the compose network's
  subnet (`FIELDSYNC_SUBNET`, default `172.30.240.0/24`) and trusts it;
  Caddy replaces any `X-Forwarded-For` header that a client sends.
- CI starts the stack with the override, checks `/readyz` over HTTPS and
  that the server's port is bound to localhost, and checks that a client
  that makes up `X-Forwarded-For` headers is still limited.

## Alternatives considered

- **nginx with certbot.** Well known, but certificates need a second
  container or a cron job, and the configuration is longer. Caddy handles
  certificates on its own.
- **Rate limiting in the proxy.** Caddy's rate limiting is a third-party
  module that needs a custom build; nginx has `limit_req`. Either ties the
  limit to one proxy, while a limit in the server holds with any proxy, or
  none, and is tested with the server's own tests.
- **A shared store for the buckets, such as Redis or PostgreSQL.** Needed
  only with several server instances; one instance is the supported setup
  (ADR 0014). With several, each instance applies the limit on its own.
- **Limiting per device ID or enrollment code.** Clients choose those
  values, so a client could rotate them; the address is what the server can
  check.

## Consequences

- A deployment with HTTPS is two commands on a host with a domain:
  fill in `deploy/.env`, then `docker compose ... up`.
- Devices behind one address, such as tablets on a clinic's NAT, share the
  limit. The default allows 60 enrollments or token renewals a minute, far
  above what a clinic needs; tokens are renewed every 15 minutes.
- The compose network's subnet is fixed when the TLS override is used; a
  host where it is taken needs `FIELDSYNC_SUBNET`.
- `X-Forwarded-For` from other addresses is ignored, so without a trusted
  proxy every client behind an untrusted proxy shares its address's limit.
- The app shows a "wait a minute" message when enrollment is rate-limited.
