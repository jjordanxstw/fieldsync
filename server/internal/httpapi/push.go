package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"

	"github.com/jjordanxstw/fieldsync/server/internal/domain"
	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
	"github.com/jjordanxstw/fieldsync/server/internal/store"
)

// Limits from docs/sync-protocol.md#limits.
const (
	maxPushBytes     = 1 << 20
	maxPushMutations = 200
)

type pushRequest struct {
	DeviceID  string            `json:"device_id"`
	Mutations []json.RawMessage `json:"mutations"`
}

type pushResponse struct {
	Results   []pushResult `json:"results"`
	ServerHLC string       `json:"server_hlc"`
}

type pushResult struct {
	MutationID string         `json:"mutation_id,omitempty"`
	Status     string         `json:"status"`
	Error      *mutationError `json:"error,omitempty"`
}

type mutationError struct {
	Code    string `json:"code"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

// handlePush implements POST /v2/sync/push.
func (a *api) handlePush(w http.ResponseWriter, r *http.Request) {
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		a.writeError(w, http.StatusUnsupportedMediaType, codeUnsupportedMediaType, "Content-Type must be application/json")
		return
	}

	req, status, err := decodePush(w, r)
	if err != nil {
		code := codeInvalidRequest
		if status == http.StatusRequestEntityTooLarge {
			code = codePayloadTooLarge
		}
		a.writeError(w, status, code, err.Error())
		return
	}
	id, _ := identityFrom(r.Context())
	if id.DeviceID != req.DeviceID {
		a.writeError(w, http.StatusForbidden, codeDeviceMismatch, "device_id must be the device the access token was issued to")
		return
	}

	// Reject the whole batch before applying anything if a device clock runs
	// too far ahead (docs/sync-protocol.md#clock-drift).
	for _, raw := range req.Mutations {
		ts, ok := domain.MutationHLC(raw)
		if !ok {
			continue // reported per mutation by the store
		}
		if _, err := a.clock.Recv(ts); err != nil {
			if errors.Is(err, hlc.ErrClockDrift) {
				a.writeError(w, http.StatusUnprocessableEntity, codeClockDrift, err.Error())
				return
			}
			a.logger.Warn("server clock could not merge a pushed timestamp", "error", err)
		}
	}

	results, err := a.sync.Push(r.Context(), id.ClinicID, req.DeviceID, req.Mutations)
	if err != nil {
		a.logger.Error("push failed", "device_id", req.DeviceID, "error", err)
		a.writeError(w, http.StatusInternalServerError, codeInternal, "the push could not be applied; retry later")
		return
	}

	resp := pushResponse{Results: make([]pushResult, len(results)), ServerHLC: a.serverHLC()}
	for i, res := range results {
		resp.Results[i] = pushResult{MutationID: res.MutationID, Status: string(res.Status)}
		if res.Error != nil {
			resp.Results[i].Error = &mutationError{Code: string(res.Error.Code), Field: res.Error.Field, Message: res.Error.Message}
		}
	}
	a.writeJSON(w, http.StatusOK, resp)
}

// decodePush reads and checks the request envelope. On error it returns the
// HTTP status to answer with.
func decodePush(w http.ResponseWriter, r *http.Request) (pushRequest, int, error) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxPushBytes))
	dec.DisallowUnknownFields()
	var req pushRequest
	if err := dec.Decode(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return req, http.StatusRequestEntityTooLarge, fmt.Errorf("the body must not be larger than %d bytes", maxPushBytes)
		}
		return req, http.StatusBadRequest, fmt.Errorf("the body is not a valid push request: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return req, http.StatusBadRequest, errors.New("the body must contain a single JSON object")
	}
	if !domain.ValidUUID(req.DeviceID) {
		return req, http.StatusBadRequest, errors.New("device_id must be a lower-case UUID")
	}
	if len(req.Mutations) == 0 || len(req.Mutations) > maxPushMutations {
		return req, http.StatusBadRequest, fmt.Errorf("mutations must contain 1 to %d items", maxPushMutations)
	}
	return req, http.StatusOK, nil
}

// serverHLC returns a fresh timestamp from the server clock, so clients can
// catch up with it.
func (a *api) serverHLC() string {
	ts, err := a.clock.Now()
	if err != nil {
		a.logger.Warn("server clock could not issue a timestamp", "error", err)
		return a.clock.Last().String()
	}
	return ts.String()
}

// Compile-time check that the store satisfies the interface.
var _ Store = (*store.Store)(nil)
