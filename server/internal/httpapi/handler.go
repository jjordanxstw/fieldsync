// Package httpapi exposes the server's HTTP endpoints.
package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/jjordanxstw/fieldsync/server/internal/auth"
	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
	"github.com/jjordanxstw/fieldsync/server/internal/store"
)

// SyncStore applies pushed mutations, serves the change log and reports
// whether its database is reachable. Every call is scoped to one clinic.
// *store.Store implements it.
type SyncStore interface {
	Push(ctx context.Context, clinicID, deviceID string, mutations []json.RawMessage) ([]store.PushResult, error)
	Pull(ctx context.Context, clinicID string, after int64, limit int) (store.PullPage, error)
	Ping(ctx context.Context) error
}

// readyTimeout bounds the database check of GET /readyz.
const readyTimeout = 2 * time.Second

// Store is everything the handlers need from storage. *store.Store
// implements it.
type Store interface {
	SyncStore
	DeviceStore
}

// NewHandler returns the root HTTP handler with every route registered.
// clock is the server's HLC; it must have a drift bound, which limits how far
// ahead pushed timestamps may be. tokens signs and checks device access
// tokens; the sync endpoints require one.
func NewHandler(logger *slog.Logger, s Store, clock *hlc.Clock, tokens *auth.Signer) http.Handler {
	api := &api{logger: logger, sync: s, devices: s, clock: clock, tokens: tokens}
	mux := http.NewServeMux()
	// Health checks run every few seconds and are not traced.
	mux.HandleFunc("GET /healthz", api.handleHealth)
	mux.HandleFunc("GET /readyz", api.handleReady)
	traced := func(pattern string, h http.HandlerFunc) {
		mux.Handle(pattern, otelhttp.NewHandler(h, pattern))
	}
	traced("POST /v2/devices/register", api.handleRegister)
	traced("POST /v2/devices/token", api.handleToken)
	traced("POST /v2/sync/push", api.requireDevice(api.handlePush))
	traced("GET /v2/sync/pull", api.requireDevice(api.handlePull))
	return mux
}

type api struct {
	logger  *slog.Logger
	sync    SyncStore
	devices DeviceStore
	clock   *hlc.Clock
	tokens  *auth.Signer
}

type healthResponse struct {
	Status string `json:"status"`
}

// handleHealth reports that the process is up and able to serve requests.
func (a *api) handleHealth(w http.ResponseWriter, _ *http.Request) {
	a.writeJSON(w, http.StatusOK, healthResponse{Status: "ok"})
}

// handleReady reports whether the server can serve sync requests: it pings
// the database. Load balancers and orchestrators use it to route traffic
// only to instances that are ready.
func (a *api) handleReady(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
	defer cancel()
	if a.sync == nil {
		a.writeError(w, http.StatusServiceUnavailable, codeUnavailable, "no database is configured")
		return
	}
	if err := a.sync.Ping(ctx); err != nil {
		a.logger.Warn("readiness check failed", "error", err)
		a.writeError(w, http.StatusServiceUnavailable, codeUnavailable, "the database is not reachable")
		return
	}
	a.writeJSON(w, http.StatusOK, healthResponse{Status: "ready"})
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
	codeUnavailable          = "unavailable"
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
