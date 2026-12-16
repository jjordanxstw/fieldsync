# 16. Compress responses at the proxy

- Status: Accepted
- Date: 2026-12-08

## Context

Mobile health units sync over slow, high-latency links. The server sends
pull responses as uncompressed JSON: a clinic with 2,000 patients is about
716 KB for a new device's first sync, and the change log only grows. A test
over an emulated 2G link (600 ms round trips, 240 kbit/s down) took 28.8
seconds for that first sync, almost all of it transfer time
([load-testing.md](../load-testing.md#slow-networks)). The JSON of the
change log repeats field names and IDs and compresses well.

## Decision

The Caddy proxy of the TLS deployment
([ADR 0015](0015-https-proxy-and-rate-limits.md)) compresses responses with
`encode zstd gzip`, choosing what the client accepts. The server itself does
not compress: behind another proxy, that proxy should compress, and the
deployment guide says so. The app needs no change: React Native's HTTP
client on Android and iOS asks for gzip and decompresses transparently.

## Alternatives considered

- **Compression in the Go server.** Works without a proxy, but every
  deployment that serves HTTPS has one, and proxies compress with less code
  to maintain.
- **A snapshot for new devices.** Sends the current state instead of the
  whole history; it shrinks first syncs further as the log grows, but needs
  a protocol change. Compression is a one-line change that helps every
  response, and a snapshot can come later.
- **A binary format such as protobuf.** Smaller than JSON, but compressed
  JSON comes close and keeps the protocol readable and the test vectors
  shared between Go and TypeScript simple.

## Consequences

- On the emulated 2G link the first sync of 2,000 patients takes 7.5 seconds
  instead of 28.8, and on 3G 2.4 seconds instead of 5.4. Regular sync
  cycles, which are small, do not change.
- Caddy spends some CPU on compression, small next to the TLS work.
- Response sizes in traces and logs are those before compression.
