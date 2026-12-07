# 14. Deploy with Docker Compose on one host

- Status: Accepted
- Date: 2026-12-05
- Amended by [ADR 0015](0015-https-proxy-and-rate-limits.md): the stack includes an optional Caddy proxy for HTTPS

## Context

Phase 5 needs deployment artifacts: a way to run the server with its
database and tracing backend that someone else can reproduce. The likely
first operators are small: a health NGO running one server for a few mobile
units, or a developer evaluating the project. The project itself must not
create cloud accounts or deploy anywhere real.

The server is a single static binary in a distroless image, migrates its
database at startup under a lock
([ADR 0005](0005-postgresql-access-with-pgx-and-goose-migrations.md)), needs
a token key ([ADR 0010](0010-device-authentication-with-enrollment-codes.md))
and can export traces ([ADR 0013](0013-opentelemetry-tracing-off-by-default.md)).

## Decision

- Ship a **Docker Compose** stack in `deploy/`: the server (built from
  `server/`), PostgreSQL 17 with a named volume, and Jaeger 2 receiving the
  server's traces over OTLP.
- **Secrets come from `deploy/.env`**, which git ignores; `deploy/.env.example`
  documents every variable with empty values and how to generate them. Compose
  refuses to start when a required secret is missing.
- **Expose as little as possible:** only the sync API is published on every
  interface (phones must reach it); PostgreSQL is not published, and the
  Jaeger UI, which has no login, is published on localhost only.
- Admin commands run in the same image: `docker compose run --rm server
  clinic create ...`.
- **TLS is terminated by a reverse proxy** in front of the server (Caddy,
  nginx or a cloud load balancer). The stack does not include one, because
  certificates depend on the operator's domain; the deployment guide shows
  what is needed.
- CI starts the whole stack on every server change, enrolls a device, runs
  the k6 smoke profile against it and checks that traces reached Jaeger.

## Alternatives considered

- **Kubernetes manifests or a Helm chart.** The right tool for several
  instances and zero-downtime upgrades, but heavy for one server, and it
  would be untested without a cluster. The image and its environment
  variables carry over unchanged when that day comes.
- **A managed platform (Fly.io, Render, Cloud Run with Cloud SQL).** Little
  to operate, but it needs accounts and a bill, which this project must not
  create, and each platform has its own configuration format.
- **A systemd unit with the bare binary.** Lighter, but PostgreSQL and
  Jaeger would need their own installation instructions per distribution.
- **An OpenTelemetry Collector between the server and Jaeger.** Useful for
  sampling and fan-out to several backends; Jaeger 2 accepts OTLP directly,
  so the collector would be one more moving part for no gain here.

## Consequences

- One command starts a working server, but the stack is single-host:
  PostgreSQL backups, monitoring and host security are the operator's job,
  and the guide lists them.
- Jaeger keeps traces in memory; they are lost when it restarts. A real
  deployment would point the server at a durable tracing backend.
- The deployment smoke test makes server CI a few minutes longer.
