package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// ErrCursorAhead is returned by Pull when the cursor is beyond the end of the
// change log, which happens if the client talks to a different or restored
// database.
var ErrCursorAhead = errors.New("store: cursor is ahead of the change log")

// Change is one entry of the change log.
type Change struct {
	// Seq orders changes; pull cursors are sequence numbers.
	Seq        int64
	MutationID string
	Entity     string
	EntityID   string
	Op         string
	HLC        string
	// Fields holds what the mutation changed, as a JSON object.
	Fields json.RawMessage
	// Base holds the addition tags that removals cancelled, as a JSON
	// object, or nil.
	Base json.RawMessage
	// Conflicts holds the conflicts the mutation opened, changed or closed,
	// as a JSON object, or nil.
	Conflicts json.RawMessage
}

// PullPage is one page of the change log.
type PullPage struct {
	Changes []Change
	// HasMore reports whether more changes follow this page.
	HasMore bool
}

// Pull returns up to limit of a clinic's changes with a sequence number
// greater than after, in sequence order.
func (s *Store) Pull(ctx context.Context, clinicID string, after int64, limit int) (PullPage, error) {
	ctx, span := tracer.Start(ctx, "store.Pull", trace.WithAttributes(
		attribute.String("fieldsync.clinic.id", clinicID),
		attribute.Int64("fieldsync.cursor", after),
		attribute.Int("fieldsync.limit", limit),
	))
	defer span.End()
	page, err := s.pull(ctx, clinicID, after, limit)
	if err != nil && !errors.Is(err, ErrCursorAhead) {
		span.RecordError(err)
		span.SetStatus(codes.Error, "pull failed")
	}
	span.SetAttributes(attribute.Int("fieldsync.changes", len(page.Changes)), attribute.Bool("fieldsync.has_more", page.HasMore))
	return page, err
}

func (s *Store) pull(ctx context.Context, clinicID string, after int64, limit int) (PullPage, error) {
	if after < 0 || limit < 1 {
		return PullPage{}, fmt.Errorf("store: invalid pull range after=%d limit=%d", after, limit)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT seq, mutation_id::text, entity, entity_id::text, op, hlc, fields, base, conflicts
		FROM changes WHERE clinic_id = $1 AND seq > $2 ORDER BY seq LIMIT $3`, clinicID, after, limit+1)
	if err != nil {
		return PullPage{}, fmt.Errorf("read changes: %w", err)
	}
	defer rows.Close()

	page := PullPage{Changes: make([]Change, 0, limit)}
	for rows.Next() {
		var c Change
		var base, conflicts []byte
		if err := rows.Scan(&c.Seq, &c.MutationID, &c.Entity, &c.EntityID, &c.Op, &c.HLC, &c.Fields, &base, &conflicts); err != nil {
			return PullPage{}, fmt.Errorf("read change: %w", err)
		}
		c.Base, c.Conflicts = base, conflicts
		if len(page.Changes) == limit {
			page.HasMore = true
			break
		}
		page.Changes = append(page.Changes, c)
	}
	if err := rows.Err(); err != nil {
		return PullPage{}, fmt.Errorf("read changes: %w", err)
	}

	if len(page.Changes) == 0 && after > 0 {
		var last int64
		if err := s.pool.QueryRow(ctx, "SELECT coalesce(max(seq), 0) FROM changes WHERE clinic_id = $1", clinicID).Scan(&last); err != nil {
			return PullPage{}, fmt.Errorf("read change log end: %w", err)
		}
		if after > last {
			return PullPage{}, ErrCursorAhead
		}
	}
	return page, nil
}
