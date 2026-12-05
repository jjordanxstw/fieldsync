package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
	"github.com/jjordanxstw/fieldsync/server/internal/store/storetest"
)

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	clock, err := hlc.NewClock("server", hlc.WithMaxDrift(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(NewHandler(logger, nil, clock, testSigner(t)))
	t.Cleanup(srv.Close)
	return srv
}

// doRequest sends a request without a body. Callers must close the response
// body.
func doRequest(t *testing.T, srv *httptest.Server, method, path string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func TestHealthz(t *testing.T) {
	srv := newTestServer(t)
	resp := doRequest(t, srv, http.MethodGet, "/healthz")
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}

	var body healthResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Status != "ok" {
		t.Errorf("status field = %q, want %q", body.Status, "ok")
	}
}

func TestHealthzRejectsOtherMethods(t *testing.T) {
	srv := newTestServer(t)
	resp := doRequest(t, srv, http.MethodPost, "/healthz")
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusMethodNotAllowed)
	}
}

func TestReadyz(t *testing.T) {
	tests := []struct {
		name   string
		store  Store
		status int
	}{
		{"database reachable", &fakeStore{}, http.StatusOK},
		{"database down", &fakeStore{err: errors.New("connection refused")}, http.StatusServiceUnavailable},
		{"no database", nil, http.StatusServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newPushServer(t, tt.store)
			resp := doRequest(t, srv, http.MethodGet, "/readyz")
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.status)
			}
			if tt.status != http.StatusOK {
				if got := decodeError(t, resp); got.Code != "unavailable" || strings.Contains(got.Message, "refused") {
					t.Errorf("error = %+v; want code unavailable without internal details", got)
				}
			}
		})
	}
}

func TestReadyzEndToEnd(t *testing.T) {
	srv := newPushServer(t, storetest.New(t))
	resp := doRequest(t, srv, http.MethodGet, "/readyz")
	defer func() { _ = resp.Body.Close() }()
	var body healthResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || body.Status != "ready" {
		t.Errorf("status %d, body %+v", resp.StatusCode, body)
	}
}
