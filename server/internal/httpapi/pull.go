package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/jjordanxstw/fieldsync/server/internal/store"
)

// Pull limits from docs/sync-protocol.md#limits.
const (
	defaultPullLimit = 100
	maxPullLimit     = 500
)

type pullResponse struct {
	Changes    []change `json:"changes"`
	NextCursor string   `json:"next_cursor"`
	HasMore    bool     `json:"has_more"`
	ServerHLC  string   `json:"server_hlc"`
}

type change struct {
	MutationID string          `json:"mutation_id"`
	Entity     string          `json:"entity"`
	EntityID   string          `json:"entity_id"`
	Op         string          `json:"op"`
	HLC        string          `json:"hlc"`
	Fields     json.RawMessage `json:"fields"`
	Base       json.RawMessage `json:"base,omitempty"`
	Conflicts  json.RawMessage `json:"conflicts,omitempty"`
}

// handlePull implements GET /v2/sync/pull.
func (a *api) handlePull(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	cursor := query.Get("cursor")
	after, ok := parseCursor(cursor)
	if !ok {
		a.writeError(w, http.StatusBadRequest, codeInvalidCursor, "cursor must be a value of next_cursor from an earlier pull")
		return
	}
	limit := defaultPullLimit
	if v := query.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxPullLimit {
			a.writeError(w, http.StatusBadRequest, codeInvalidLimit, "limit must be an integer from 1 to 500")
			return
		}
		limit = n
	}

	id, _ := identityFrom(r.Context())
	page, err := a.sync.Pull(r.Context(), id.ClinicID, after, limit)
	if errors.Is(err, store.ErrCursorAhead) {
		a.writeError(w, http.StatusBadRequest, codeInvalidCursor, "cursor is ahead of the server's change log")
		return
	}
	if err != nil {
		a.logger.Error("pull failed", "error", err)
		a.writeError(w, http.StatusInternalServerError, codeInternal, "changes could not be read; retry later")
		return
	}

	resp := pullResponse{
		Changes:    make([]change, len(page.Changes)),
		NextCursor: cursor,
		HasMore:    page.HasMore,
		ServerHLC:  a.serverHLC(),
	}
	for i, c := range page.Changes {
		resp.Changes[i] = change{
			MutationID: c.MutationID, Entity: c.Entity, EntityID: c.EntityID, Op: c.Op, HLC: c.HLC,
			Fields: c.Fields, Base: c.Base, Conflicts: c.Conflicts,
		}
	}
	if n := len(page.Changes); n > 0 {
		resp.NextCursor = strconv.FormatInt(page.Changes[n-1].Seq, 10)
	}
	a.writeJSON(w, http.StatusOK, resp)
}

// parseCursor decodes a cursor. Cursors are opaque to clients; this version
// of the server encodes a change sequence number in decimal. An empty cursor
// means the start of the log.
func parseCursor(cursor string) (int64, bool) {
	if cursor == "" {
		return 0, true
	}
	for i := range len(cursor) {
		if cursor[i] < '0' || cursor[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(cursor, 10, 64)
	return n, err == nil
}
