// Package httpapi exposes the server's HTTP endpoints.
package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
	"github.com/jjordanxstw/fieldsync/server/internal/store"
)

// SyncStore applies pushed mutations and serves the change log.
// *store.Store implements it.
type SyncStore interface {
	Push(ctx context.Context, deviceID string, mutations []json.RawMessage) ([]store.PushResult, error)
	Pull(ctx context.Context, after int64, limit int) (store.PullPage, error)
}

// NewHandler returns the root HTTP handler with every route registered.
// clock is the server's HLC; it must have a drift bound, which limits how far
// ahead pushed timestamps may be.
func NewHandler(logger *slog.Logger, sync SyncStore, clock *hlc.Clock) http.Handler {
	api := &api{logger: logger, sync: sync, clock: clock}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", api.handleHealth)
	mux.HandleFunc("POST /v1/sync/push", api.handlePush)
	mux.HandleFunc("GET /v1/sync/pull", api.handlePull)
	return mux
}

type api struct {
	logger *slog.Logger
	sync   SyncStore
	clock  *hlc.Clock
}

type healthResponse struct {
	Status string `json:"status"`
}

// handleHealth reports that the process is up and able to serve requests.
func (a *api) handleHealth(w http.ResponseWriter, _ *http.Request) {
	a.writeJSON(w, http.StatusOK, healthResponse{Status: "ok"})
}

func (a *api) writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		a.logger.Error("write JSON response", "error", err)
	}
}

// Request-level error codes from docs/sync-protocol.md#errors.
const (
	codeInvalidRequest       = "invalid_request"
	codeInvalidCursor        = "invalid_cursor"
	codeInvalidLimit         = "invalid_limit"
	codePayloadTooLarge      = "payload_too_large"
	codeUnsupportedMediaType = "unsupported_media_type"
	codeClockDrift           = "clock_drift"
	codeInternal             = "internal"
)

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (a *api) writeError(w http.ResponseWriter, status int, code, message string) {
	a.writeJSON(w, status, errorBody{Error: errorDetail{Code: code, Message: message}})
}
