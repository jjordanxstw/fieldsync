package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	// Fields holds the fields that won, as a JSON object.
	Fields json.RawMessage
}

// PullPage is one page of the change log.
type PullPage struct {
	Changes []Change
	// HasMore reports whether more changes follow this page.
	HasMore bool
}

// Pull returns up to limit changes with a sequence number greater than
// after, in sequence order.
func (s *Store) Pull(ctx context.Context, after int64, limit int) (PullPage, error) {
	if after < 0 || limit < 1 {
		return PullPage{}, fmt.Errorf("store: invalid pull range after=%d limit=%d", after, limit)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT seq, mutation_id::text, entity, entity_id::text, op, hlc, fields
		FROM changes WHERE seq > $1 ORDER BY seq LIMIT $2`, after, limit+1)
	if err != nil {
		return PullPage{}, fmt.Errorf("read changes: %w", err)
	}
	defer rows.Close()

	page := PullPage{Changes: make([]Change, 0, limit)}
	for rows.Next() {
		var c Change
		if err := rows.Scan(&c.Seq, &c.MutationID, &c.Entity, &c.EntityID, &c.Op, &c.HLC, &c.Fields); err != nil {
			return PullPage{}, fmt.Errorf("read change: %w", err)
		}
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
		if err := s.pool.QueryRow(ctx, "SELECT coalesce(max(seq), 0) FROM changes").Scan(&last); err != nil {
			return PullPage{}, fmt.Errorf("read change log end: %w", err)
		}
		if after > last {
			return PullPage{}, ErrCursorAhead
		}
	}
	return page, nil
}
