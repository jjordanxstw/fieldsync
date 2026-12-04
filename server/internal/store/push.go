package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/jjordanxstw/fieldsync/server/internal/domain"
	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
)

// changeLogLock is the key of the transaction-level advisory lock that
// serializes writers of the change log, so changes commit in sequence order
// and a pull cursor never skips one (docs/sync-protocol.md#why-pushes-are-serialized).
const changeLogLock int64 = 0x6669656c6473796e // "fieldsyn"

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

// Push validates and applies mutations from one device, in order, in a single
// transaction. It returns one result per mutation. An error means nothing was
// applied, and the whole batch can be retried.
func (s *Store) Push(ctx context.Context, deviceID string, mutations []json.RawMessage) ([]PushResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin push: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", changeLogLock); err != nil {
		return nil, fmt.Errorf("lock change log: %w", err)
	}

	results := make([]PushResult, len(mutations))
	applied := make(map[string]bool, len(mutations))
	for i, raw := range mutations {
		res, err := pushOne(ctx, tx, deviceID, raw, applied)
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

func pushOne(ctx context.Context, tx pgx.Tx, deviceID string, raw json.RawMessage, applied map[string]bool) (PushResult, error) {
	id, hasID := domain.MutationID(raw)
	if hasID {
		seen := applied[id]
		if !seen {
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM mutations WHERE id = $1)", id).Scan(&seen); err != nil {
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
	if m.HLC.Node != deviceID {
		return reject(&domain.ValidationError{Code: domain.CodeInvalidHLC, Field: "hlc", Message: "node must be the device ID"})
	}

	verr, err := apply(ctx, tx, deviceID, &m)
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
// field-level last-writer-wins, records its ID and appends a change if any
// field won. A non-nil *domain.ValidationError means m was rejected and
// nothing was written.
func apply(ctx context.Context, tx pgx.Tx, deviceID string, m *domain.Mutation) (*domain.ValidationError, error) {
	table := pgx.Identifier{m.Entity.Table}.Sanitize()

	var stored map[string]string
	err := tx.QueryRow(ctx, "SELECT field_hlcs FROM "+table+" WHERE id = $1 FOR UPDATE", m.EntityID).Scan(&stored)
	exists := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("load %s %s: %w", m.Entity.Name, m.EntityID, err)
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

	clocks := make(domain.FieldClocks, len(stored))
	for name, s := range stored {
		ts, err := hlc.Parse(s)
		if err != nil {
			return nil, fmt.Errorf("stored clock of %s.%s: %w", m.Entity.Name, name, err)
		}
		clocks[name] = ts
	}
	won := domain.ApplyLWW(clocks, m.Fields, m.HLC)

	if err := writeRecord(ctx, tx, m, won, clocks, exists); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx,
		"INSERT INTO mutations (id, device_id, entity, entity_id, hlc) VALUES ($1, $2, $3, $4, $5)",
		m.ID, deviceID, m.Entity.Name, m.EntityID, m.HLC.String()); err != nil {
		return nil, fmt.Errorf("record mutation: %w", err)
	}
	if len(won) == 0 {
		return nil, nil
	}
	fields, err := json.Marshal(won)
	if err != nil {
		return nil, fmt.Errorf("encode change: %w", err)
	}
	if _, err := tx.Exec(ctx,
		"INSERT INTO changes (mutation_id, entity, entity_id, op, hlc, fields) VALUES ($1, $2, $3, $4, $5, $6)",
		m.ID, m.Entity.Name, m.EntityID, string(m.Op), m.HLC.String(), fields); err != nil {
		return nil, fmt.Errorf("append change: %w", err)
	}
	return nil, nil
}

// checkReferences rejects a create whose ref fields point to missing records.
func checkReferences(ctx context.Context, tx pgx.Tx, m *domain.Mutation) (*domain.ValidationError, error) {
	for _, name := range m.FieldNames() {
		f, _ := m.Entity.Field(name)
		if f.Type != domain.TypeRef {
			continue
		}
		target, _ := domain.LookupEntity(f.Ref)
		var found bool
		query := "SELECT EXISTS (SELECT 1 FROM " + pgx.Identifier{target.Table}.Sanitize() + " WHERE id = $1)"
		if err := tx.QueryRow(ctx, query, m.Fields[name]).Scan(&found); err != nil {
			return nil, fmt.Errorf("check reference %s: %w", name, err)
		}
		if !found {
			return &domain.ValidationError{Code: domain.CodeInvalidReference, Field: name, Message: fmt.Sprintf("%s %v does not exist", f.Ref, m.Fields[name])}, nil
		}
	}
	return nil, nil
}

// writeRecord inserts the record or updates its winning fields. Column names
// come from the domain schema.
func writeRecord(ctx context.Context, tx pgx.Tx, m *domain.Mutation, won map[string]any, clocks domain.FieldClocks, exists bool) error {
	columns := make([]string, 0, len(won))
	args := []any{m.EntityID}
	for _, f := range m.Entity.Fields {
		if value, ok := won[f.Name]; ok {
			columns = append(columns, pgx.Identifier{f.Name}.Sanitize())
			args = append(args, value)
		}
	}
	if len(columns) == 0 {
		return nil
	}
	encodedClocks := make(map[string]string, len(clocks))
	for name, ts := range clocks {
		encodedClocks[name] = ts.String()
	}
	args = append(args, encodedClocks)
	table := pgx.Identifier{m.Entity.Table}.Sanitize()

	var query strings.Builder
	if exists {
		query.WriteString("UPDATE " + table + " SET ")
		for i, c := range columns {
			fmt.Fprintf(&query, "%s = $%d, ", c, i+2)
		}
		fmt.Fprintf(&query, "field_hlcs = $%d WHERE id = $1", len(args))
	} else {
		query.WriteString("INSERT INTO " + table + " (id, " + strings.Join(columns, ", ") + ", field_hlcs) VALUES ($1")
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
