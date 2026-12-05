// Package sim holds the deterministic sync simulation: simulated devices
// edit patients offline with skewed clocks and sync through the real HTTP
// handlers and PostgreSQL store over a network that drops and duplicates
// requests. The tests check that every replica converges and that every
// conflict policy invariant holds. See docs/simulation.md.
package sim
