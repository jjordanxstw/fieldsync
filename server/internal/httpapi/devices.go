package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/jjordanxstw/fieldsync/server/internal/auth"
	"github.com/jjordanxstw/fieldsync/server/internal/domain"
	"github.com/jjordanxstw/fieldsync/server/internal/store"
)

// DeviceStore registers devices and keeps their credentials.
// *store.Store implements it.
type DeviceStore interface {
	RegisterDevice(ctx context.Context, deviceID string, codeHash, secretHash []byte, now time.Time) (string, error)
	Credentials(ctx context.Context, deviceID string) (store.DeviceCredentials, error)
}

// Error codes of the device endpoints and of authentication.
const (
	codeUnauthorized          = "unauthorized"
	codeInvalidEnrollmentCode = "invalid_enrollment_code"
	codeInvalidCredentials    = "invalid_credentials" //nolint:gosec // an error code, not a credential
	codeDeviceExists          = "device_exists"
	codeDeviceMismatch        = "device_mismatch"
)

// maxDeviceRequestBytes bounds the body of the device endpoints.
const maxDeviceRequestBytes = 4 << 10

type registerRequest struct {
	DeviceID       string `json:"device_id"`
	EnrollmentCode string `json:"enrollment_code"`
}

type registerResponse struct {
	DeviceID     string `json:"device_id"`
	ClinicID     string `json:"clinic_id"`
	DeviceSecret string `json:"device_secret"`
	tokenResponse
}

type tokenRequest struct {
	DeviceID     string `json:"device_id"`
	DeviceSecret string `json:"device_secret"`
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
}

// handleRegister implements POST /v2/devices/register.
func (a *api) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if !a.decodeSmall(w, r, &req) {
		return
	}
	code, ok := auth.NormalizeEnrollmentCode(req.EnrollmentCode)
	switch {
	case !domain.ValidUUID(req.DeviceID):
		a.writeError(w, http.StatusBadRequest, codeInvalidRequest, "device_id must be a lower-case UUID")
		return
	case !ok:
		a.writeError(w, http.StatusUnauthorized, codeInvalidEnrollmentCode, "the enrollment code is not valid")
		return
	}
	secret := auth.NewDeviceSecret()
	clinicID, err := a.devices.RegisterDevice(r.Context(), req.DeviceID, auth.Hash(code), auth.Hash(secret), a.tokens.Now())
	switch {
	case errors.Is(err, store.ErrEnrollmentInvalid):
		a.writeError(w, http.StatusUnauthorized, codeInvalidEnrollmentCode, "the enrollment code is unknown, expired or used up")
		return
	case errors.Is(err, store.ErrDeviceExists):
		a.writeError(w, http.StatusConflict, codeDeviceExists, "a device with this ID is already registered")
		return
	case err != nil:
		a.logger.Error("register device failed", "device_id", req.DeviceID, "error", err)
		a.writeError(w, http.StatusInternalServerError, codeInternal, "the device could not be registered; retry later")
		return
	}
	token, ok := a.issue(w, auth.Identity{DeviceID: req.DeviceID, ClinicID: clinicID})
	if !ok {
		return
	}
	a.logger.Info("device registered", "device_id", req.DeviceID, "clinic_id", clinicID)
	a.writeJSON(w, http.StatusCreated, registerResponse{
		DeviceID: req.DeviceID, ClinicID: clinicID, DeviceSecret: secret, tokenResponse: token,
	})
}

// handleToken implements POST /v2/devices/token.
func (a *api) handleToken(w http.ResponseWriter, r *http.Request) {
	var req tokenRequest
	if !a.decodeSmall(w, r, &req) {
		return
	}
	creds, err := a.devices.Credentials(r.Context(), req.DeviceID)
	if err != nil && !errors.Is(err, store.ErrUnknownDevice) {
		a.logger.Error("read device credentials failed", "error", err)
		a.writeError(w, http.StatusInternalServerError, codeInternal, "a token could not be issued; retry later")
		return
	}
	// Unknown devices, wrong secrets and revoked devices get the same answer.
	if err != nil || creds.Revoked || !auth.HashMatches(req.DeviceSecret, creds.SecretHash) {
		a.writeError(w, http.StatusUnauthorized, codeInvalidCredentials, "the device ID or secret is not valid")
		return
	}
	token, ok := a.issue(w, auth.Identity{DeviceID: req.DeviceID, ClinicID: creds.ClinicID})
	if ok {
		a.writeJSON(w, http.StatusOK, token)
	}
}

func (a *api) issue(w http.ResponseWriter, id auth.Identity) (tokenResponse, bool) {
	token, err := a.tokens.Issue(id)
	if err != nil {
		a.logger.Error("issue token failed", "error", err)
		a.writeError(w, http.StatusInternalServerError, codeInternal, "a token could not be issued; retry later")
		return tokenResponse{}, false
	}
	return tokenResponse{AccessToken: token, TokenType: "Bearer", ExpiresIn: int64(a.tokens.TTL() / time.Second)}, true
}

// decodeSmall reads a small JSON request body into v. On failure it writes
// the error response and returns false.
func (a *api) decodeSmall(w http.ResponseWriter, r *http.Request, v any) bool {
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		a.writeError(w, http.StatusUnsupportedMediaType, codeUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxDeviceRequestBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			a.writeError(w, http.StatusRequestEntityTooLarge, codePayloadTooLarge, fmt.Sprintf("the body must not be larger than %d bytes", maxDeviceRequestBytes))
			return false
		}
		a.writeError(w, http.StatusBadRequest, codeInvalidRequest, "the body is not a valid request: "+err.Error())
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		a.writeError(w, http.StatusBadRequest, codeInvalidRequest, "the body must contain a single JSON object")
		return false
	}
	return true
}

type identityKey struct{}

// identityFrom returns the authenticated device of a request.
func identityFrom(ctx context.Context) (auth.Identity, bool) {
	id, ok := ctx.Value(identityKey{}).(auth.Identity)
	return id, ok
}

// requireDevice rejects requests without a valid access token and passes the
// device's identity to next through the request context.
func (a *api) requireDevice(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if !strings.EqualFold(scheme, "Bearer") || token == "" {
			a.unauthorized(w, "an access token is required: send Authorization: Bearer <token>")
			return
		}
		id, err := a.tokens.Verify(token)
		if errors.Is(err, auth.ErrExpiredToken) {
			a.unauthorized(w, "the access token expired; get a new one from /v2/devices/token")
			return
		}
		if err != nil {
			a.unauthorized(w, "the access token is not valid")
			return
		}
		// IDs only: traces never carry patient data.
		trace.SpanFromContext(r.Context()).SetAttributes(
			attribute.String("fieldsync.device.id", id.DeviceID),
			attribute.String("fieldsync.clinic.id", id.ClinicID),
		)
		next(w, r.WithContext(context.WithValue(r.Context(), identityKey{}, id)))
	}
}

func (a *api) unauthorized(w http.ResponseWriter, message string) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="fieldsync"`)
	a.writeError(w, http.StatusUnauthorized, codeUnauthorized, message)
}
