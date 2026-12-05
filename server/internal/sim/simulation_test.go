package sim

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jjordanxstw/fieldsync/server/internal/auth"
	"github.com/jjordanxstw/fieldsync/server/internal/domain"
	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
	"github.com/jjordanxstw/fieldsync/server/internal/httpapi"
	"github.com/jjordanxstw/fieldsync/server/internal/store/storetest"
)

// Environment variables that control the simulation.
const (
	envSeed  = "FIELDSYNC_SIM_SEED"  // run only this seed
	envRuns  = "FIELDSYNC_SIM_RUNS"  // run seeds 1..N (default 6)
	envSteps = "FIELDSYNC_SIM_STEPS" // steps per run (default 250)
)

const (
	baseWall = int64(1_796_342_400_000) // 2026-12-04T00:00:00Z
	// devicesPerClinic devices sync with each clinic.
	devicesPerClinic = 3
	// tokenTTL is short, so devices refresh their tokens during a run.
	tokenTTL      = 2 * time.Minute
	pushBatchSize = 5
	pullPageSize  = 7
)

var (
	// clinics share one server. They use the same record and mutation IDs,
	// so any leak or collision between them breaks the invariants.
	clinics          = []string{"01a23933-6800-7000-8000-0000000000c1", "01a23933-6800-7000-8000-0000000000c2"}
	names            = []string{"Amara", "Somchai", "Lee", "Nadia", "Tomas"}
	villages         = []any{"Riverside", "Hilltop", "Lakeside", nil}
	allergyPool      = [][]string{nil, {}, {"penicillin"}, {"latex"}, {"penicillin", "latex"}, {"sulfa"}, {"latex", "peanuts"}}
	tagPool          = []string{"follow-up", "home-visit", "hypertension", "pregnant"}
	patientEntity, _ = domain.LookupEntity("patient")
)

func envInt(t *testing.T, name string, def int) int {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		t.Fatalf("%s must be a positive integer, got %q", name, v)
	}
	return n
}

// TestSimulation runs seeded simulations against the real handlers and
// PostgreSQL. A failing run prints the command that reproduces it.
func TestSimulation(t *testing.T) {
	steps := envInt(t, envSteps, 250)
	var seeds []uint64
	if v := os.Getenv(envSeed); v != "" {
		seed, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			t.Fatalf("%s must be an unsigned integer, got %q", envSeed, v)
		}
		seeds = []uint64{seed}
	} else {
		for i := range envInt(t, envRuns, 6) {
			seeds = append(seeds, uint64(i+1))
		}
	}

	var total stats
	var conflicts, resolutions int
	for _, seed := range seeds {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("reproduce with: cd server && %s=%d %s=%d go test -count=1 -run 'TestSimulation' ./internal/sim",
						envSeed, seed, envSteps, steps)
				}
			})
			w := newWorld(t, seed)
			w.run(steps)
			w.check()
			total.requests += w.net.stats.requests
			total.lostRequests += w.net.stats.lostRequests
			total.lostResponses += w.net.stats.lostResponses
			total.duplicates += w.net.stats.duplicates
			total.refreshes += w.net.stats.refreshes
			conflicts += w.conflictsSeen
			resolutions += w.resolutions
		})
	}
	t.Logf("%d runs: %d requests, %d lost requests, %d lost responses, %d duplicate pushes, %d token refreshes, %d conflicts seen, %d resolutions",
		len(seeds), total.requests, total.lostRequests, total.lostResponses, total.duplicates, total.refreshes, conflicts, resolutions)
	if len(seeds) >= 3 && steps >= 100 && !t.Failed() {
		// Guard against a simulation that never reaches the interesting cases.
		if total.lostRequests == 0 || total.lostResponses == 0 || total.duplicates == 0 || total.refreshes == 0 || conflicts == 0 || resolutions == 0 {
			t.Errorf("the runs did not exercise every failure path and policy: %+v, %d conflicts, %d resolutions",
				total, conflicts, resolutions)
		}
	}
}

// world is one simulation run: a server, its database, devices and the
// writes the server accepted.
type world struct {
	t       *testing.T
	seed    uint64
	random  *rand.Rand
	now     int64
	net     *network
	pool    *pgxpool.Pool
	devices []*device
	// codes holds each clinic's enrollment code.
	codes map[string]string
	// writes holds every write a device made, by writeKey.
	writes map[string]*write
	// nextID counts IDs per clinic, so both clinics use the same IDs.
	nextID        map[string]int
	resolutions   int
	conflictsSeen int
}

func newWorld(t *testing.T, seed uint64) *world {
	t.Helper()
	s, pool := storetest.NewWithPool(t)
	w := &world{
		t: t, seed: seed, random: rand.New(rand.NewPCG(seed, seed^0x5eed)), now: baseWall, pool: pool,
		codes: map[string]string{}, writes: map[string]*write{}, nextID: map[string]int{},
	}
	serverClock, err := hlc.NewClock("server",
		hlc.WithMaxDrift(5*time.Minute), hlc.WithPhysicalClock(func() int64 { return w.now }))
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := auth.NewSigner(randomKey(w.random), tokenTTL, func() time.Time { return time.UnixMilli(w.now) })
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.NewHandler(slog.New(slog.NewTextHandler(io.Discard, nil)), s, serverClock, tokens))
	t.Cleanup(srv.Close)
	w.net = &network{ctx: t.Context(), srv: srv, random: w.random}

	// The devices of each clinic, and the observer that checks the end
	// state, enroll with the clinic's code.
	for i, clinic := range clinics {
		code := auth.NewEnrollmentCode()
		normalized, _ := auth.NormalizeEnrollmentCode(code)
		if err := s.CreateClinic(t.Context(), clinic, fmt.Sprintf("Simulation %d", i+1)); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateEnrollmentCode(t.Context(), clinic, auth.Hash(normalized), devicesPerClinic+1, time.UnixMilli(baseWall).Add(24*time.Hour)); err != nil {
			t.Fatal(err)
		}
		w.codes[clinic] = code
	}

	for i := range devicesPerClinic * len(clinics) {
		// Clocks are up to two minutes behind or four minutes ahead, inside
		// the server's five-minute drift bound.
		skew := w.random.Int64N(360_000) - 120_000
		clinic := clinics[i%len(clinics)]
		d, err := newDevice(fmt.Sprintf("01a23933-6800-7000-8000-%012x", i+1), clinic, skew, func() int64 { return w.now })
		if err != nil {
			t.Fatal(err)
		}
		if err := w.net.register(d, w.codes[clinic]); err != nil {
			t.Fatalf("register %s: %v", d.id, err)
		}
		w.devices = append(w.devices, d)
	}
	w.net.lossRate, w.net.duplicateRate = 0.3, 0.1
	return w
}

// writeKey identifies a write across clinics, which reuse mutation IDs.
func writeKey(clinic, mutationID string) string {
	return clinic + "/" + mutationID
}

// randomKey returns a token key from the run's random source, so runs stay
// reproducible.
func randomKey(r *rand.Rand) []byte {
	key := make([]byte, auth.MinKeyLen)
	for i := range key {
		key[i] = byte(r.IntN(256))
	}
	return key
}

// newID returns the clinic's next ID with the given prefix. Both clinics
// count from one, so they produce the same IDs.
func (w *world) newID(clinic, prefix string) string {
	w.nextID[clinic]++
	return fmt.Sprintf("%s-%012x", prefix, w.nextID[clinic])
}

func (w *world) fatalf(format string, args ...any) {
	w.t.Helper()
	w.t.Fatalf("seed %d: "+format, append([]any{w.seed}, args...)...)
}

func pick[T any](r *rand.Rand, items []T) T {
	return items[r.IntN(len(items))]
}

// run lets random devices edit and sync over the lossy network, then lets
// every device sync twice over a reliable one.
func (w *world) run(steps int) {
	for range steps {
		d := pick(w.random, w.devices)
		w.now += w.random.Int64N(3000)
		if w.random.IntN(10) < 3 {
			if err := w.sync(d); err != nil && !errors.Is(err, errLost) {
				w.fatalf("sync of %s: %v", d.id, err)
			}
			continue
		}
		w.randomEdit(d)
	}
	w.net.lossRate, w.net.duplicateRate = 0, 0
	for range 2 {
		for _, d := range w.devices {
			w.now += 1000
			if err := w.sync(d); err != nil {
				w.fatalf("final sync of %s: %v", d.id, err)
			}
		}
	}
}

func (w *world) randomEdit(d *device) {
	ids := d.recordIDs()
	var wr *write
	var err error
	switch {
	case len(ids) == 0 || w.random.IntN(6) == 0:
		values := map[string]any{
			"given_name": pick(w.random, names), "family_name": "Test",
			"sex": pick(w.random, []string{"female", "male", "other", "unknown"}),
		}
		if w.random.IntN(2) == 0 {
			values["allergies"] = pick(w.random, allergyPool)
		}
		if w.random.IntN(2) == 0 {
			values["tags"] = w.randomTags()
		}
		wr, err = d.edit(domain.OpCreate, w.newID(d.clinic, "01a23e22-d580-7000-8000"), values, "", func() string { return w.newID(d.clinic, "01a23e59-c400-7000-8000") })
	default:
		id := pick(w.random, ids)
		if open := d.records[id].Conflicts["allergies"]; open != nil && w.random.IntN(2) == 0 {
			// A health worker keeps one candidate, or every item of all of them.
			choice := pick(w.random, open).Value
			if w.random.IntN(4) == 0 {
				var merged []string
				for _, c := range open {
					items, _ := c.Value.([]string)
					for _, item := range items {
						if !slices.Contains(merged, item) {
							merged = append(merged, item)
						}
					}
				}
				choice = merged
			}
			wr, err = d.edit(domain.OpUpdate, id, map[string]any{"allergies": choice}, "allergies", func() string { return w.newID(d.clinic, "01a23e59-c400-7000-8000") })
			w.resolutions++
			break
		}
		edits := []map[string]any{
			{"given_name": pick(w.random, names)},
			{"village": pick(w.random, villages)},
			{"allergies": pick(w.random, allergyPool)},
			{"allergies": pick(w.random, allergyPool)},
			{"tags": w.randomTags()},
		}
		wr, err = d.edit(domain.OpUpdate, id, pick(w.random, edits), "", func() string { return w.newID(d.clinic, "01a23e59-c400-7000-8000") })
	}
	if err != nil {
		w.fatalf("edit on %s: %v", d.id, err)
	}
	if wr != nil {
		w.writes[writeKey(d.clinic, wr.id)] = wr
	}
}

func (w *world) randomTags() []string {
	var tags []string
	for _, tag := range tagPool {
		if w.random.IntN(2) == 0 {
			tags = append(tags, tag)
		}
	}
	return tags
}

// sync pushes the device's outbox in batches and pulls every page, as the
// app's sync client does. It stops at the first lost message; the next sync
// retries from where this one stopped.
func (w *world) sync(d *device) error {
	for len(d.outbox) > 0 {
		batch := d.outbox[:min(len(d.outbox), pushBatchSize)]
		resp, err := w.net.push(d, batch)
		if err != nil {
			return err
		}
		if len(resp.Results) != len(batch) {
			return fmt.Errorf("pushed %d mutations, got %d results", len(batch), len(resp.Results))
		}
		d.outbox = d.outbox[len(batch):]
		if err := recv(d, resp.ServerHLC); err != nil {
			return err
		}
	}
	for {
		page, err := w.net.pull(d, d.cursor, pullPageSize)
		if err != nil {
			return err
		}
		for i := range page.Changes {
			c := &page.Changes[i]
			if err := d.applyChange(c); err != nil {
				return err
			}
			if _, err := d.clock.Recv(c.HLC); err != nil {
				return err
			}
			if len(c.Conflicts["allergies"]) > 0 {
				w.conflictsSeen++
			}
		}
		if err := recv(d, page.ServerHLC); err != nil {
			return err
		}
		d.cursor = page.NextCursor
		if !page.HasMore {
			return nil
		}
	}
}

func recv(d *device, s string) error {
	ts, err := hlc.Parse(s)
	if err != nil {
		return err
	}
	_, err = d.clock.Recv(ts)
	return err
}

// canonical encodes record states so replicas can be compared: values of
// fields that were written, the items of add-wins sets (empty when there
// are none), clocks, item tags and open conflicts.
func canonical(t *testing.T, records map[string]*domain.State) string {
	t.Helper()
	type record struct {
		Values    map[string]any                `json:"values"`
		Clocks    domain.FieldClocks            `json:"clocks"`
		ItemTags  map[string]domain.ItemTags    `json:"item_tags"`
		Conflicts map[string][]domain.Candidate `json:"conflicts"`
	}
	out := map[string]record{}
	for id, s := range records {
		values := map[string]any{}
		for name := range s.Clocks {
			values[name] = s.Values[name]
		}
		for _, f := range patientEntity.Fields {
			if f.Policy == domain.PolicyAddWins {
				values[f.Name] = s.Tags[f.Name].Items()
			}
		}
		out[id] = record{Values: values, Clocks: s.Clocks, ItemTags: s.Tags, Conflicts: s.Conflicts}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
