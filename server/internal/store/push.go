package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/jjordanxstw/fieldsync/server/internal/domain"
	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
)

// changeLogLockSpace is the first key of the transaction-level advisory lock
// that serializes the writers of one clinic's change log, so its changes
// commit in sequence order and a pull cursor never skips one
// (docs/sync-protocol.md#why-pushes-are-serialized). The second key is a hash
// of the clinic ID, so different clinics push in parallel.
const changeLogLockSpace int32 = 0x6673796e // "fsyn"

// tracer creates the store's spans. Spans carry IDs and counts, never field
// values, so traces hold no patient data.
var tracer = otel.Tracer("github.com/jjordanxstw/fieldsync/server/internal/store")

// pushTx is the transaction of one push, with the clinic and device it is
// for. Every query of a push is scoped to the clinic.
type pushTx struct {
	pgx.Tx
	clinic string
	device string
}

// PushStatus is the outcome of one pushed mutation.
type PushStatus string

// Push outcomes, as defined in docs/sync-protocol.md.
const (
	StatusApplied   PushStatus = "applied"
	StatusDuplicate PushStatus = "duplicate"
	StatusRejected  PushStatus = "rejected"
)

// PushResult is the outcome of one pushed mutation.
type PushResult struct {
	// MutationID is empty if the mutation had no valid ID.
	MutationID string
	Status     PushStatus
	// Error explains a rejection.
	Error *domain.ValidationError
}

// Push validates and applies mutations from one device of a clinic, in
// order, in a single transaction. It returns one result per mutation. An
// error means nothing was applied, and the whole batch can be retried.
func (s *Store) Push(ctx context.Context, clinicID, deviceID string, mutations []json.RawMessage) ([]PushResult, error) {
	ctx, span := tracer.Start(ctx, "store.Push", trace.WithAttributes(
		attribute.String("fieldsync.clinic.id", clinicID),
		attribute.String("fieldsync.device.id", deviceID),
		attribute.Int("fieldsync.mutations", len(mutations)),
	))
	defer span.End()
	results, err := s.push(ctx, clinicID, deviceID, mutations)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "push failed")
		return nil, err
	}
	counts := map[PushStatus]int{}
	for _, r := range results {
		counts[r.Status]++
	}
	span.SetAttributes(
		attribute.Int("fieldsync.mutations.applied", counts[StatusApplied]),
		attribute.Int("fieldsync.mutations.duplicate", counts[StatusDuplicate]),
		attribute.Int("fieldsync.mutations.rejected", counts[StatusRejected]),
	)
	return results, nil
}

func (s *Store) push(ctx context.Context, clinicID, deviceID string, mutations []json.RawMessage) ([]PushResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin push: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	lockCtx, lockSpan := tracer.Start(ctx, "store.lock_change_log")
	_, err = tx.Exec(lockCtx, "SELECT pg_advisory_xact_lock($1, hashtext($2))", changeLogLockSpace, clinicID)
	lockSpan.End()
	if err != nil {
		return nil, fmt.Errorf("lock change log: %w", err)
	}

	ptx := &pushTx{Tx: tx, clinic: clinicID, device: deviceID}
	results := make([]PushResult, len(mutations))
	applied := make(map[string]bool, len(mutations))
	for i, raw := range mutations {
		res, err := pushOne(ctx, ptx, raw, applied)
		if err != nil {
			return nil, fmt.Errorf("mutation %d: %w", i, err)
		}
		results[i] = res
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit push: %w", err)
	}
	return results, nil
}

func pushOne(ctx context.Context, tx *pushTx, raw json.RawMessage, applied map[string]bool) (PushResult, error) {
	id, hasID := domain.MutationID(raw)
	if hasID {
		seen := applied[id]
		if !seen {
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM mutations WHERE clinic_id = $1 AND id = $2)", tx.clinic, id).Scan(&seen); err != nil {
				return PushResult{}, fmt.Errorf("check mutation ID: %w", err)
			}
		}
		if seen {
			return PushResult{MutationID: id, Status: StatusDuplicate}, nil
		}
	}

	reject := func(verr *domain.ValidationError) (PushResult, error) {
		return PushResult{MutationID: id, Status: StatusRejected, Error: verr}, nil
	}

	m, err := domain.ParseMutation(raw)
	if err != nil {
		var verr *domain.ValidationError
		if errors.As(err, &verr) {
			return reject(verr)
		}
		return PushResult{}, err
	}
	if m.HLC.Node != tx.device {
		return reject(&domain.ValidationError{Code: domain.CodeInvalidHLC, Field: "hlc", Message: "node must be the device ID"})
	}

	verr, err := apply(ctx, tx, &m)
	if err != nil {
		return PushResult{}, err
	}
	if verr != nil {
		return reject(verr)
	}
	applied[m.ID] = true
	return PushResult{MutationID: m.ID, Status: StatusApplied}, nil
}

// apply runs the server-side checks for m, merges it into its record with
// each field's conflict policy, records its ID and the conflicts it opened,
// changed or closed, and appends a change if it changed anything. A non-nil
// *domain.ValidationError means m was rejected and nothing was written.
func apply(ctx context.Context, tx *pushTx, m *domain.Mutation) (*domain.ValidationError, error) {
	state, exists, err := loadState(ctx, tx, m.Entity, m.EntityID)
	if err != nil {
		return nil, err
	}

	switch {
	case m.Op == domain.OpCreate && exists:
		return &domain.ValidationError{Code: domain.CodeAlreadyExists, Message: fmt.Sprintf("%s %s already exists", m.Entity.Name, m.EntityID)}, nil
	case m.Op == domain.OpUpdate && !exists:
		return &domain.ValidationError{Code: domain.CodeNotFound, Message: fmt.Sprintf("%s %s does not exist", m.Entity.Name, m.EntityID)}, nil
	case m.Op == domain.OpCreate:
		if verr, err := checkReferences(ctx, tx, m); verr != nil || err != nil {
			return verr, err
		}
	}

	wasOpen := make(map[string]bool, len(state.Conflicts))
	for name := range state.Conflicts {
		wasOpen[name] = true
	}
	eff := domain.Apply(m.Entity, state, m.Write())

	if err := writeRecord(ctx, tx, m, state, &eff, exists); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx,
		"INSERT INTO mutations (clinic_id, id, device_id, entity, entity_id, hlc) VALUES ($1, $2, $3, $4, $5, $6)",
		tx.clinic, m.ID, tx.device, m.Entity.Name, m.EntityID, m.HLC.String()); err != nil {
		return nil, fmt.Errorf("record mutation: %w", err)
	}
	if err := saveConflicts(ctx, tx, m, &eff, wasOpen); err != nil {
		return nil, err
	}
	if eff.Empty() {
		return nil, nil
	}
	fields, err := json.Marshal(eff.Fields)
	if err != nil {
		return nil, fmt.Errorf("encode change: %w", err)
	}
	base, err := jsonOrNull(eff.Base)
	if err != nil {
		return nil, err
	}
	conflicts, err := jsonOrNull(eff.Conflicts)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx,
		"INSERT INTO changes (clinic_id, mutation_id, entity, entity_id, op, hlc, fields, base, conflicts) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)",
		tx.clinic, m.ID, m.Entity.Name, m.EntityID, string(m.Op), m.HLC.String(), fields, base, conflicts); err != nil {
		return nil, fmt.Errorf("append change: %w", err)
	}
	return nil, nil
}

// jsonOrNull encodes a non-empty map as JSON, and an empty one as SQL NULL.
func jsonOrNull[V any](m map[string]V) (any, error) {
	if len(m) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("encode change: %w", err)
	}
	return raw, nil
}

// loadState locks the record and loads what merging a write needs: field
// clocks, item tags, the values of review_required fields and their open
// conflicts. It reports whether the record exists.
func loadState(ctx context.Context, tx *pushTx, e *domain.Entity, id string) (*domain.State, bool, error) {
	state := domain.NewState()
	var clocks domain.FieldClocks
	var tags map[string]domain.ItemTags
	var values map[string]json.RawMessage
	err := tx.QueryRow(ctx,
		"SELECT field_hlcs, item_tags, "+reviewValues(e)+" FROM "+pgx.Identifier{e.Table}.Sanitize()+" WHERE clinic_id = $1 AND id = $2 FOR UPDATE",
		tx.clinic, id).Scan(&clocks, &tags, &values)
	if errors.Is(err, pgx.ErrNoRows) {
		return state, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("load %s %s: %w", e.Name, id, err)
	}
	maps.Copy(state.Clocks, clocks)
	maps.Copy(state.Tags, tags)
	for name, raw := range values {
		f, _ := e.Field(name)
		if state.Values[name], err = domain.DecodeValue(f, raw); err != nil {
			return nil, false, fmt.Errorf("stored value of %s.%s: %w", e.Name, name, err)
		}
	}
	if len(values) == 0 {
		return state, true, nil
	}

	rows, err := tx.Query(ctx,
		"SELECT field, candidates FROM conflicts WHERE clinic_id = $1 AND entity = $2 AND entity_id = $3 AND resolved_by IS NULL",
		tx.clinic, e.Name, id)
	if err != nil {
		return nil, false, fmt.Errorf("load conflicts of %s %s: %w", e.Name, id, err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var stored []struct {
			HLC   hlc.Timestamp   `json:"hlc"`
			Value json.RawMessage `json:"value"`
		}
		if err := rows.Scan(&name, &stored); err != nil {
			return nil, false, fmt.Errorf("load conflict: %w", err)
		}
		f, ok := e.Field(name)
		if !ok {
			return nil, false, fmt.Errorf("conflict on unknown field %s.%s", e.Name, name)
		}
		candidates := make([]domain.Candidate, len(stored))
		for i, c := range stored {
			value, err := domain.DecodeValue(f, c.Value)
			if err != nil {
				return nil, false, fmt.Errorf("candidate of %s.%s: %w", e.Name, name, err)
			}
			candidates[i] = domain.Candidate{HLC: c.HLC, Value: value}
		}
		state.Conflicts[name] = candidates
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("load conflicts of %s %s: %w", e.Name, id, err)
	}
	return state, true, nil
}

// reviewValues returns a SQL expression that builds a JSON object of the
// current values of the entity's review_required fields, in their protocol
// form. Field names come from the domain schema.
func reviewValues(e *domain.Entity) string {
	var parts []string
	for _, f := range e.Fields {
		if f.Policy != domain.PolicyReviewRequired {
			continue
		}
		column := pgx.Identifier{f.Name}.Sanitize()
		value := "to_jsonb(" + column + ")"
		if f.Type == domain.TypeTimestamp {
			value = `to_jsonb(to_char(` + column + ` AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'))`
		}
		parts = append(parts, "'"+f.Name+"', "+value)
	}
	if len(parts) == 0 {
		return "'{}'::jsonb"
	}
	return "jsonb_build_object(" + strings.Join(parts, ", ") + ")"
}

// saveConflicts opens, updates or closes the conflicts that eff changed.
// wasOpen names the fields that had an open conflict before the write.
func saveConflicts(ctx context.Context, tx *pushTx, m *domain.Mutation, eff *domain.Effect, wasOpen map[string]bool) error {
	for _, f := range m.Entity.Fields {
		candidates, changed := eff.Conflicts[f.Name]
		if !changed {
			continue
		}
		var err error
		switch {
		case len(candidates) == 0:
			_, err = tx.Exec(ctx, `UPDATE conflicts SET resolved_by = $1, resolved_at = now()
				WHERE clinic_id = $5 AND entity = $2 AND entity_id = $3 AND field = $4 AND resolved_by IS NULL`,
				m.ID, m.Entity.Name, m.EntityID, f.Name, tx.clinic)
		case wasOpen[f.Name]:
			_, err = tx.Exec(ctx, `UPDATE conflicts SET candidates = $1, updated_at = now()
				WHERE clinic_id = $5 AND entity = $2 AND entity_id = $3 AND field = $4 AND resolved_by IS NULL`,
				candidates, m.Entity.Name, m.EntityID, f.Name, tx.clinic)
		default:
			_, err = tx.Exec(ctx, `INSERT INTO conflicts (clinic_id, entity, entity_id, field, candidates, opened_by)
				VALUES ($1, $2, $3, $4, $5, $6)`,
				tx.clinic, m.Entity.Name, m.EntityID, f.Name, candidates, m.ID)
		}
		if err != nil {
			return fmt.Errorf("save conflict on %s.%s: %w", m.Entity.Name, f.Name, err)
		}
	}
	return nil
}

// checkReferences rejects a create whose ref fields point to missing records.
func checkReferences(ctx context.Context, tx *pushTx, m *domain.Mutation) (*domain.ValidationError, error) {
	for _, name := range m.FieldNames() {
		f, _ := m.Entity.Field(name)
		if f.Type != domain.TypeRef {
			continue
		}
		target, _ := domain.LookupEntity(f.Ref)
		var found bool
		query := "SELECT EXISTS (SELECT 1 FROM " + pgx.Identifier{target.Table}.Sanitize() + " WHERE clinic_id = $1 AND id = $2)"
		if err := tx.QueryRow(ctx, query, tx.clinic, m.Fields[name]).Scan(&found); err != nil {
			return nil, fmt.Errorf("check reference %s: %w", name, err)
		}
		if !found {
			return &domain.ValidationError{Code: domain.CodeInvalidReference, Field: name, Message: fmt.Sprintf("%s %v does not exist", f.Ref, m.Fields[name])}, nil
		}
	}
	return nil, nil
}

// writeRecord inserts the record or updates the fields that eff changed,
// with their clocks and item tags. Column names come from the domain schema.
func writeRecord(ctx context.Context, tx *pushTx, m *domain.Mutation, state *domain.State, eff *domain.Effect, exists bool) error {
	columns := make([]string, 0, len(eff.Fields))
	args := []any{m.EntityID}
	for _, f := range m.Entity.Fields {
		if _, ok := eff.Fields[f.Name]; ok {
			columns = append(columns, pgx.Identifier{f.Name}.Sanitize())
			args = append(args, state.Values[f.Name])
		}
	}
	if len(columns) == 0 {
		return nil
	}
	encodedClocks := make(map[string]string, len(state.Clocks))
	for name, ts := range state.Clocks {
		encodedClocks[name] = ts.String()
	}
	tags, err := json.Marshal(state.Tags)
	if err != nil {
		return fmt.Errorf("encode item tags: %w", err)
	}
	args = append(args, encodedClocks, tags)
	columns = append(columns, "field_hlcs", "item_tags")
	table := pgx.Identifier{m.Entity.Table}.Sanitize()

	var query strings.Builder
	if exists {
		query.WriteString("UPDATE " + table + " SET ")
		for i, c := range columns {
			if i > 0 {
				query.WriteString(", ")
			}
			fmt.Fprintf(&query, "%s = $%d", c, i+2)
		}
		args = append(args, tx.clinic)
		fmt.Fprintf(&query, " WHERE id = $1 AND clinic_id = $%d", len(args))
	} else {
		args = append(args, tx.clinic)
		columns = append(columns, "clinic_id")
		query.WriteString("INSERT INTO " + table + " (id, " + strings.Join(columns, ", ") + ") VALUES ($1")
		for i := 2; i <= len(args); i++ {
			fmt.Fprintf(&query, ", $%d", i)
		}
		query.WriteString(")")
	}
	if _, err := tx.Exec(ctx, query.String(), args...); err != nil {
		return fmt.Errorf("write %s %s: %w", m.Entity.Name, m.EntityID, err)
	}
	return nil
}
