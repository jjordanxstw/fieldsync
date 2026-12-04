# 3. Written protocol spec with shared test vectors

- Status: Accepted
- Date: 2026-12-04

## Context

The sync protocol is implemented twice: in Go on the server and in
TypeScript in the app. Both sides must agree exactly on the HLC string
format, on how clocks advance, and on which mutations are valid. A small
difference, such as counting string length in bytes on one side and in
UTF-16 code units on the other, would make the app write mutations that the
server rejects, or make replicas order writes differently.

## Decision

- [docs/sync-protocol.md](../sync-protocol.md) is the single source of truth
  for the wire format, the HLC, the data model, validation rules, endpoints,
  errors and limits.
- Behaviour that both sides implement is pinned down by JSON test vectors in
  `testdata/` at the repository root. The Go and Jest test suites read the
  same files, so a rule changes in one place and both implementations are
  tested against it.
- The HLC is a fixed-width string (`13-digit wall:5-digit counter:node`), so
  byte-wise string comparison equals timestamp order. Both SQLite and
  PostgreSQL can then compare HLCs as plain text.
- The vectors were generated from a small reference model of the algorithm
  in the spec, and both implementations are then held to them.

## Alternatives considered

- **Generate both implementations from a schema (JSON Schema, protobuf).**
  Covers the shapes of messages, but not HLC behaviour or rules like
  "integers may be written as `72.0`". It would also add a code generator to
  both toolchains.
- **One implementation compiled for both sides (Go to WebAssembly).** Removes
  the duplication, but adds a large binary and a native bridge to the app.
- **Spec only, no shared vectors.** Simplest, but nothing would catch the two
  implementations drifting apart.

## Consequences

- Changing a rule means changing the spec, the vectors, and both
  implementations together; CI fails until all of them agree.
- The workflows for both the server and the app run when `testdata/`
  changes.
- Rules that depend on server state (`not_found`, `already_exists`,
  `invalid_reference`) cannot be expressed as stateless vectors. The server's
  integration tests cover them.
