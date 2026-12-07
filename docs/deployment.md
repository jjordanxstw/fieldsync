# Deployment

This guide runs the fieldsync server on one host with Docker Compose:
the server, PostgreSQL 17 and Jaeger for traces
([ADR 0014](adr/0014-deploy-with-docker-compose-on-one-host.md)). It suits
local evaluation and a small deployment for a few mobile units. The project
itself is not deployed anywhere; CI starts this stack on every server
change and tests it.

> fieldsync is a portfolio and learning project, not a certified medical
> records system. Use synthetic data unless you have done your own security
> and compliance review.

## What runs

| Service | Image | Published on the host |
|---|---|---|
| `server` | built from `server/` (distroless) | `FIELDSYNC_PORT` (8080) on every interface, so phones can sync |
| `postgres` | `postgres:17`, data in the `postgres-data` volume | not published |
| `jaeger` | `jaegertracing/jaeger:2.23.0`, traces in memory | UI on `127.0.0.1:JAEGER_UI_PORT` (16686) only |
| `caddy` (with the TLS override) | `caddy:2.10`, certificates in the `caddy-data` volume | 80 and 443 on every interface |

The server migrates the database when it starts, exports traces to Jaeger
over OTLP/HTTP, and logs JSON to standard output.

## First start

Prerequisites: Docker with the Compose plugin, and `openssl` to generate
secrets.

```bash
cp deploy/.env.example deploy/.env
# Fill in deploy/.env:
#   POSTGRES_PASSWORD   openssl rand -hex 24
#   FIELDSYNC_TOKEN_KEY openssl rand -base64 32
docker compose -f deploy/docker-compose.yml up -d --build
curl http://localhost:8080/readyz   # {"status":"ready"}
```

`deploy/.env` is ignored by git. Never commit it, and keep a copy of the
token key somewhere safe: without it, every device has to renew its token,
which works, but a lost database password is harder to recover.

## HTTPS

On a host with a domain name, add Caddy in front of the server with the
TLS override ([ADR 0015](adr/0015-https-proxy-and-rate-limits.md)). It
needs Docker Compose 2.24 or newer, a DNS record that points the domain at
the host, and ports 80 and 443 open to the internet:

```bash
# In deploy/.env, also set:
#   FIELDSYNC_DOMAIN    sync.example.org
COMPOSE="docker compose -f deploy/docker-compose.yml -f deploy/docker-compose.tls.yml"
$COMPOSE up -d --build
curl https://sync.example.org/readyz   # {"status":"ready"}
```

Caddy gets a certificate from Let's Encrypt on the first request and renews
it on its own; certificates are kept in the `caddy-data` volume. It also
compresses responses with gzip or zstd, which makes a new device's first
sync about four times as fast on a 2G link
([ADR 0016](adr/0016-compress-responses-at-the-proxy.md)); behind another
proxy, turn compression on there. The
server's port 8080 is then published on `127.0.0.1` only, so devices reach
the server through Caddy alone. Build the app with
`EXPO_PUBLIC_SYNC_URL=https://sync.example.org`. Use the same `$COMPOSE`
for the admin commands below.

To try it without a domain, set `FIELDSYNC_DOMAIN=localhost`: Caddy signs
the certificate with its own local authority, which browsers and phones do
not trust (`curl -k https://localhost/readyz`). CI runs the stack this way.

The override fixes the subnet of the compose network to `172.30.240.0/24`
and lets only that subnet set `X-Forwarded-For`. If the subnet is taken on
the host, set `FIELDSYNC_SUBNET` in `deploy/.env` and recreate the stack
with `down` and `up`.

## Rate limits

Enrollment and token requests are limited per client address: 60 a minute
by default, as a burst or spread out (`FIELDSYNC_AUTH_RATE`, `0` turns the
limit off). A client over the limit gets `429 rate_limited` with a
`Retry-After` header, and the app asks the health worker to wait a minute.
Sync requests are not limited. Behind Caddy, the limit applies to each
device's own address; tablets behind one NAT share it, which a clinic does
not come near.

## Enroll devices

Clinics and enrollment codes are created with the server's admin commands,
in the same image:

```bash
COMPOSE="docker compose -f deploy/docker-compose.yml"
$COMPOSE run --rm server clinic create --name "Riverside mobile unit"
# prints the clinic ID
$COMPOSE run --rm server enrollment create --clinic <clinic-id> --uses 5 --ttl 48h
# prints a code such as 7KQF-9M2X-T4BD, valid for five devices for two days
```

Build the app with the server's address (`EXPO_PUBLIC_SYNC_URL`, see the
README) and give the code to the health workers, who type it in on first
sync. A lost or stolen tablet is revoked with:

```bash
$COMPOSE run --rm server device revoke <device-id>
```

Revocation stops new tokens at once; the device's current token stays valid
until it expires (15 minutes by default).

## Traces

Open the Jaeger UI at <http://localhost:16686> on the host (or through an
SSH tunnel) and pick the `fieldsync-server` service. A push shows the HTTP
request, the store transaction and the time spent waiting for the clinic's
push lock. Spans carry device, clinic and count attributes, never patient
fields.

Jaeger keeps traces in memory, so they disappear when it restarts. To send
traces elsewhere, point `OTEL_EXPORTER_OTLP_ENDPOINT` (and, if needed,
`OTEL_EXPORTER_OTLP_HEADERS`) at your collector or tracing service, or set
`FIELDSYNC_OTEL_ENABLED` to `false` to turn tracing off.

## Operations

| Task | How |
|---|---|
| Logs | `docker compose -f deploy/docker-compose.yml logs -f server` |
| Health | `GET /healthz` (process up), `GET /readyz` (database reachable; 503 if not) |
| Upgrade | `git pull`, then `up -d --build`; migrations run at startup, under a lock |
| Backup | `docker compose -f deploy/docker-compose.yml exec postgres pg_dump -U fieldsync fieldsync > fieldsync.sql` |
| Restore | Into an empty database: `psql -U fieldsync fieldsync < fieldsync.sql`; devices whose pull cursor is ahead of the restored log get `invalid_cursor` and need to sync from scratch |
| Stop | `down` keeps the data volume; `down -v` deletes it |

## Before real use

The stack is a starting point, not a hardened production setup. At least:

- **HTTPS.** Use the TLS override ([HTTPS](#https)) or another reverse
  proxy with a real certificate, and never publish port 8080 to the
  internet. Devices send access tokens and patient data on every request.
- **Rate limits.** The server limits enrollment and token requests per
  client address ([Rate limits](#rate-limits)); with another proxy, set
  `FIELDSYNC_TRUSTED_PROXIES` to its address so that the limit applies per
  device rather than to the proxy.
- **Backups.** Schedule `pg_dump` (or use managed PostgreSQL), keep copies
  off the host, and test a restore.
- **Secrets.** Prefer the secret store of your platform over a `.env` file
  on disk, and restrict who can read the host.
- **Monitoring.** Alert on `/readyz`, disk space and error logs; send traces
  to durable storage.
- **Host.** Keep the OS and Docker updated, and firewall everything except
  the proxy's ports.

## Limits

- One server instance. Several instances would work against one database
  (pushes and migrations take PostgreSQL locks), but the compose file does
  not set up a load balancer.
- No admin web UI; operators need shell access to run the admin commands.
- The app's local database is encrypted only in builds with SQLCipher
  ([ADR 0012](adr/0012-encrypt-the-device-database-with-sqlcipher.md)).
