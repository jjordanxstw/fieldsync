# 13. OpenTelemetry tracing, off by default

- Status: Accepted
- Date: 2026-12-05

## Context

When a clinic reports that sync is slow, an operator needs to see where a
push spends its time: HTTP decoding, waiting for the clinic's push lock
([ADR 0006](0006-serialize-pushes-with-an-advisory-lock.md)), or the
database. Logs say that a request was slow, not why. Health data also
limits what may leave the server: traces must not carry patient fields.

The server should not need a tracing backend to run, and a developer
running it locally should see no difference.

## Decision

- Instrument the server with **OpenTelemetry** (Go SDK) and export spans
  over **OTLP/HTTP**, the vendor-neutral protocol that Jaeger, Grafana
  Tempo, Honeycomb and the OpenTelemetry Collector all accept.
- Tracing is **off by default**. `FIELDSYNC_OTEL_ENABLED=true` turns it on;
  the standard `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_HEADERS`
  and `OTEL_TRACES_SAMPLER` variables configure the exporter and sampling.
  When off, the global tracer provider stays the no-op default.
- Spans:
  - one server span per sync and device request, named after the route
    (`POST /v2/sync/push`), from the `otelhttp` middleware; health checks
    are not traced;
  - `store.Push` and `store.Pull`, with the number of mutations and their
    outcomes, or the number of changes returned;
  - `store.lock_change_log`, the time spent waiting for the clinic's push
    lock, which shows contention directly.
- Spans carry **IDs and counts only**: device ID, clinic ID, cursor, sizes.
  Never field values, names or allergies.
- W3C trace context is propagated, so a client or proxy that starts a trace
  can continue it into the server.

## Alternatives considered

- **Prometheus metrics only.** Good for dashboards and alerts, and worth
  adding later, but aggregates cannot show one slow push.
- **Structured logs with durations.** Already there for errors; reading
  timings out of logs does not scale and has no parent-child structure.
- **A vendor SDK (Datadog, New Relic).** Ties the project to a provider;
  OTLP keeps that choice with the operator.
- **On by default with a local collector.** Convenient in the compose
  setup, but a standalone server would log export errors forever.

## Consequences

- The server gains the OpenTelemetry modules as dependencies (API, SDK,
  OTLP exporter and the `otelhttp` middleware).
- SQL statements are not traced one by one (there is no pgx
  instrumentation yet); the store spans cover the transaction as a whole.
- The deployment setup runs Jaeger with tracing enabled, so traces are
  visible locally out of the box.
