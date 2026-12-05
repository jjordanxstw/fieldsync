package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jjordanxstw/fieldsync/server/internal/auth"
	"github.com/jjordanxstw/fieldsync/server/internal/domain"
	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
	"github.com/jjordanxstw/fieldsync/server/internal/store"
	"github.com/jjordanxstw/fieldsync/server/internal/store/storetest"
)

const (
	testDevice = "01a23933-6800-7000-8000-0000000000a1"
	testNow    = int64(1_796_342_400_000)
)

// fakeStore records pushes and returns canned results.
type fakeStore struct {
	calls   int
	device  string
	clinic  string
	results []store.PushResult
	err     error
}

func (f *fakeStore) Push(_ context.Context, clinicID, deviceID string, mutations []json.RawMessage) ([]store.PushResult, error) {
	f.clinic = clinicID
	f.calls++
	f.device = deviceID
	if f.err != nil {
		return nil, f.err
	}
	if f.results != nil {
		return f.results, nil
	}
	out := make([]store.PushResult, len(mutations))
	for i, raw := range mutations {
		id, _ := domain.MutationID(raw)
		out[i] = store.PushResult{MutationID: id, Status: store.StatusApplied}
	}
	return out, nil
}

func (f *fakeStore) Pull(context.Context, string, int64, int) (store.PullPage, error) {
	return store.PullPage{}, nil
}

func (f *fakeStore) Ping(context.Context) error {
	return f.err
}

func (f *fakeStore) RegisterDevice(context.Context, string, []byte, []byte, time.Time) (string, error) {
	return "", store.ErrEnrollmentInvalid
}

func (f *fakeStore) Credentials(context.Context, string) (store.DeviceCredentials, error) {
	return store.DeviceCredentials{}, store.ErrUnknownDevice
}

// testClinic is the clinic every test store has.
const testClinic = storetest.Clinic

// testSigner signs tokens with a fixed test key at the test time.
func testSigner(t testing.TB) *auth.Signer {
	t.Helper()
	signer, err := auth.NewSigner([]byte(strings.Repeat("k", auth.MinKeyLen)), 15*time.Minute,
		func() time.Time { return time.UnixMilli(testNow) })
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

// testToken is an access token for testDevice.
func testToken(t testing.TB) string {
	t.Helper()
	return tokenFor(t, testDevice)
}

// tokenFor is an access token for a device of the test clinic.
func tokenFor(t testing.TB, device string) string {
	t.Helper()
	token, err := testSigner(t).Issue(auth.Identity{DeviceID: device, ClinicID: testClinic})
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// postPushAs pushes a JSON body with the access token of device.
func postPushAs(t *testing.T, srv *httptest.Server, device, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v2/sync/push", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tokenFor(t, device))
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("POST /v2/sync/push: %v", err)
	}
	return resp
}

func newPushServer(t *testing.T, s Store) *httptest.Server {
	t.Helper()
	clock, err := hlc.NewClock("server",
		hlc.WithMaxDrift(5*time.Minute),
		hlc.WithPhysicalClock(func() int64 { return testNow }))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(NewHandler(slog.New(slog.NewTextHandler(io.Discard, nil)), s, clock, testSigner(t)))
	t.Cleanup(srv.Close)
	return srv
}

func postPush(t *testing.T, srv *httptest.Server, contentType, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v2/sync/push", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Authorization", "Bearer "+testToken(t))
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("POST /v2/sync/push: %v", err)
	}
	return resp
}

func mutationJSON(id string, wall int64) string {
	return fmt.Sprintf(`{"id":%q,"entity":"patient","entity_id":"01a23e22-d580-7000-8000-000000000001",`+
		`"op":"create","hlc":"%013d:00000:%s","fields":{"given_name":"Amara","family_name":"Okafor","sex":"female"}}`,
		id, wall, testDevice)
}

func pushBody(mutations ...string) string {
	return fmt.Sprintf(`{"device_id":%q,"mutations":[%s]}`, testDevice, strings.Join(mutations, ","))
}

func decodeError(t *testing.T, resp *http.Response) errorDetail {
	t.Helper()
	var body errorBody
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	return body.Error
}

func TestPushReturnsResultsAndServerHLC(t *testing.T) {
	fake := &fakeStore{}
	srv := newPushServer(t, fake)
	id := "01a23e59-c400-7000-8000-000000000101"
	resp := postPush(t, srv, "application/json; charset=utf-8", pushBody(mutationJSON(id, testNow)))
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var body pushResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if len(body.Results) != 1 || body.Results[0] != (pushResult{MutationID: id, Status: "applied"}) {
		t.Errorf("results = %+v", body.Results)
	}
	// The clock merged the pushed HLC (wall testNow, counter 0) and then
	// issued a fresh timestamp after it.
	if body.ServerHLC != fmt.Sprintf("%013d:00002:server", testNow) {
		t.Errorf("server_hlc = %q", body.ServerHLC)
	}
	if fake.calls != 1 || fake.device != testDevice {
		t.Errorf("store called %d times for %q", fake.calls, fake.device)
	}
}

func TestPushReportsRejections(t *testing.T) {
	fake := &fakeStore{results: []store.PushResult{
		{Status: store.StatusRejected, Error: &domain.ValidationError{Code: domain.CodeInvalidMutation, Message: "must be a JSON object"}},
	}}
	srv := newPushServer(t, fake)
	resp := postPush(t, srv, "application/json", pushBody(`"nope"`))
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	// mutation_id and field are omitted when empty.
	want := `"results":[{"status":"rejected","error":{"code":"invalid_mutation","message":"must be a JSON object"}}]`
	if !strings.Contains(string(raw), want) {
		t.Errorf("body = %s, want it to contain %s", raw, want)
	}
}

func TestPushRejectsBadRequests(t *testing.T) {
	valid := mutationJSON("01a23e59-c400-7000-8000-000000000101", testNow)
	tooMany := make([]string, maxPushMutations+1)
	for i := range tooMany {
		tooMany[i] = `{}`
	}
	tests := []struct {
		name        string
		contentType string
		body        string
		status      int
		code        string
	}{
		{"missing content type", "", pushBody(valid), 415, "unsupported_media_type"},
		{"wrong content type", "text/plain", pushBody(valid), 415, "unsupported_media_type"},
		{"malformed JSON", "application/json", `{"device_id":`, 400, "invalid_request"},
		{"unknown member", "application/json", `{"device_id":"` + testDevice + `","mutations":[` + valid + `],"extra":1}`, 400, "invalid_request"},
		{"trailing data", "application/json", pushBody(valid) + `{}`, 400, "invalid_request"},
		{"missing device ID", "application/json", `{"mutations":[` + valid + `]}`, 400, "invalid_request"},
		{"upper-case device ID", "application/json", strings.Replace(pushBody(valid), testDevice, strings.ToUpper(testDevice), 1), 400, "invalid_request"},
		{"no mutations", "application/json", pushBody(), 400, "invalid_request"},
		{"too many mutations", "application/json", pushBody(tooMany...), 400, "invalid_request"},
		{"body over 1 MiB", "application/json", pushBody(`"` + strings.Repeat("x", maxPushBytes) + `"`), 413, "payload_too_large"},
		{"clock too far ahead", "application/json", pushBody(valid, mutationJSON("01a23e59-c400-7000-8000-000000000102", testNow+5*60_000+1)), 422, "clock_drift"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeStore{}
			srv := newPushServer(t, fake)
			resp := postPush(t, srv, tt.contentType, tt.body)
			defer func() { _ = resp.Body.Close() }()

			if resp.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.status)
			}
			if got := decodeError(t, resp); got.Code != tt.code || got.Message == "" {
				t.Errorf("error = %+v, want code %s", got, tt.code)
			}
			if fake.calls != 0 {
				t.Errorf("store was called for a rejected request")
			}
		})
	}
}

func TestPushAcceptsClockAtTheDriftBound(t *testing.T) {
	srv := newPushServer(t, &fakeStore{})
	resp := postPush(t, srv, "application/json", pushBody(mutationJSON("01a23e59-c400-7000-8000-000000000101", testNow+5*60_000)))
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
}

func TestPushReportsStoreFailures(t *testing.T) {
	srv := newPushServer(t, &fakeStore{err: errors.New("connection reset")})
	resp := postPush(t, srv, "application/json", pushBody(mutationJSON("01a23e59-c400-7000-8000-000000000101", testNow)))
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", resp.StatusCode)
	}
	if got := decodeError(t, resp); got.Code != "internal" || strings.Contains(got.Message, "connection reset") {
		t.Errorf("error = %+v; want code internal without internal details", got)
	}
}

func TestPushRejectsOtherMethods(t *testing.T) {
	srv := newPushServer(t, &fakeStore{})
	resp := doRequest(t, srv, http.MethodGet, "/v2/sync/push")
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", resp.StatusCode)
	}
}

// TestPushEndToEnd sends a push over HTTP to a real store.
func TestPushEndToEnd(t *testing.T) {
	srv := newPushServer(t, storetest.New(t))
	id := "01a23e59-c400-7000-8000-000000000101"
	body := pushBody(mutationJSON(id, testNow), mutationJSON(id, testNow))

	for attempt, want := range [][]string{{"applied", "duplicate"}, {"duplicate", "duplicate"}} {
		resp := postPush(t, srv, "application/json", body)
		defer func() { _ = resp.Body.Close() }()
		var got pushResponse
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if len(got.Results) != 2 || got.Results[0].Status != want[0] || got.Results[1].Status != want[1] {
			t.Errorf("attempt %d: results = %+v, want %v", attempt, got.Results, want)
		}
	}
}
