package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jjordanxstw/fieldsync/server/internal/auth"
	"github.com/jjordanxstw/fieldsync/server/internal/store"
	"github.com/jjordanxstw/fieldsync/server/internal/store/storetest"
)

const testCode = "7KQF-9M2X-T4BD"

// enrolledServer returns a server on a real store with an enrollment code
// for two devices of the test clinic.
func enrolledServer(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	s := storetest.New(t)
	code, _ := auth.NormalizeEnrollmentCode(testCode)
	if err := s.CreateEnrollmentCode(t.Context(), testClinic, auth.Hash(code), 2, time.UnixMilli(testNow).Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return newPushServer(t, s), s
}

// postJSON posts a JSON body and returns the status and decoded body.
func postJSON(t *testing.T, srv *httptest.Server, path, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode %s response: %v", path, err)
	}
	return resp.StatusCode, out
}

func errorCode(body map[string]any) string {
	detail, _ := body["error"].(map[string]any)
	code, _ := detail["code"].(string)
	return code
}

func TestRegisterAndRefreshToken(t *testing.T) {
	srv, s := enrolledServer(t)

	status, body := postJSON(t, srv, "/v2/devices/register",
		fmt.Sprintf(`{"device_id":%q,"enrollment_code":"7kqf 9m2x t4bd"}`, testDevice))
	if status != http.StatusCreated {
		t.Fatalf("register: status %d, body %v", status, body)
	}
	secret, _ := body["device_secret"].(string)
	token, _ := body["access_token"].(string)
	if body["clinic_id"] != testClinic || body["token_type"] != "Bearer" || body["expires_in"] != float64(900) || secret == "" {
		t.Errorf("register response = %v", body)
	}
	if id, err := testSigner(t).Verify(token); err != nil || id.DeviceID != testDevice || id.ClinicID != testClinic {
		t.Errorf("the issued token is %+v, %v", id, err)
	}

	status, body = postJSON(t, srv, "/v2/devices/token",
		fmt.Sprintf(`{"device_id":%q,"device_secret":%q}`, testDevice, secret))
	if status != http.StatusOK || body["access_token"] == "" {
		t.Fatalf("token: status %d, body %v", status, body)
	}

	// The secret is the only way back in: a wrong one, an unknown device and
	// a revoked device all get the same answer.
	for name, req := range map[string]string{
		"wrong secret":   fmt.Sprintf(`{"device_id":%q,"device_secret":"nope"}`, testDevice),
		"unknown device": fmt.Sprintf(`{"device_id":%q,"device_secret":%q}`, "01a23933-6800-7000-8000-0000000000ee", secret),
	} {
		status, body := postJSON(t, srv, "/v2/devices/token", req)
		if status != http.StatusUnauthorized || errorCode(body) != "invalid_credentials" {
			t.Errorf("%s: status %d, body %v", name, status, body)
		}
	}
	if err := s.RevokeDevice(t.Context(), testDevice); err != nil {
		t.Fatal(err)
	}
	status, body = postJSON(t, srv, "/v2/devices/token", fmt.Sprintf(`{"device_id":%q,"device_secret":%q}`, testDevice, secret))
	if status != http.StatusUnauthorized || errorCode(body) != "invalid_credentials" {
		t.Errorf("revoked device: status %d, body %v", status, body)
	}
}

func TestRegisterRejectsBadRequests(t *testing.T) {
	srv, _ := enrolledServer(t)
	register := func(device, code string) (int, string) {
		status, body := postJSON(t, srv, "/v2/devices/register",
			fmt.Sprintf(`{"device_id":%q,"enrollment_code":%q}`, device, code))
		return status, errorCode(body)
	}
	if status, code := register("not-a-uuid", testCode); status != http.StatusBadRequest || code != "invalid_request" {
		t.Errorf("bad device ID: %d %s", status, code)
	}
	if status, code := register(testDevice, "short"); status != http.StatusUnauthorized || code != "invalid_enrollment_code" {
		t.Errorf("malformed code: %d %s", status, code)
	}
	if status, code := register(testDevice, "0000-0000-0000"); status != http.StatusUnauthorized || code != "invalid_enrollment_code" {
		t.Errorf("unknown code: %d %s", status, code)
	}
	if status, _ := register(testDevice, testCode); status != http.StatusCreated {
		t.Fatalf("first registration: %d", status)
	}
	if status, code := register(testDevice, testCode); status != http.StatusConflict || code != "device_exists" {
		t.Errorf("registering twice: %d %s", status, code)
	}

	status, body := postJSON(t, srv, "/v2/devices/register", `{"device_id":"x","enrollment_code":"y","extra":1}`)
	if status != http.StatusBadRequest || errorCode(body) != "invalid_request" {
		t.Errorf("unknown member: %d %v", status, body)
	}
	status, body = postJSON(t, srv, "/v2/devices/token", `{"device_id":"`+strings.Repeat("x", 5000)+`"}`)
	if status != http.StatusRequestEntityTooLarge || errorCode(body) != "payload_too_large" {
		t.Errorf("large body: %d %v", status, body)
	}
}

func TestSyncEndpointsRequireAValidToken(t *testing.T) {
	srv := newPushServer(t, &fakeStore{})
	expired, _ := auth.NewSigner([]byte(strings.Repeat("k", auth.MinKeyLen)), time.Minute,
		func() time.Time { return time.UnixMilli(testNow).Add(-time.Hour) })
	oldToken, _ := expired.Issue(auth.Identity{DeviceID: testDevice, ClinicID: testClinic})

	for name, header := range map[string]string{
		"no header":     "",
		"other scheme":  "Basic " + testToken(t),
		"garbage token": "Bearer nope",
		"expired token": "Bearer " + oldToken,
	} {
		t.Run(name, func(t *testing.T) {
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				path := map[string]string{http.MethodGet: "/v2/sync/pull", http.MethodPost: "/v2/sync/push"}[method]
				req, _ := http.NewRequestWithContext(t.Context(), method, srv.URL+path, strings.NewReader(pushBody(mutationJSON("01a23e59-c400-7000-8000-000000000101", testNow))))
				req.Header.Set("Content-Type", "application/json")
				if header != "" {
					req.Header.Set("Authorization", header)
				}
				resp, err := srv.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				if resp.StatusCode != http.StatusUnauthorized || !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer") {
					t.Errorf("%s %s: status %d, WWW-Authenticate %q", method, path, resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
				}
				if got := decodeError(t, resp); got.Code != "unauthorized" {
					t.Errorf("%s %s: code %s", method, path, got.Code)
				}
				_ = resp.Body.Close()
			}
		})
	}
}

func TestPushRejectsAnotherDevicesID(t *testing.T) {
	fake := &fakeStore{}
	srv := newPushServer(t, fake)
	other := "01a23933-6800-7000-8000-0000000000b2"
	resp := postPushAs(t, srv, other, pushBody(mutationJSON("01a23e59-c400-7000-8000-000000000101", testNow)))
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}
	if got := decodeError(t, resp); got.Code != "device_mismatch" || fake.calls != 0 {
		t.Errorf("error = %+v, store calls = %d", got, fake.calls)
	}
}

// TestTokensScopeSyncToTheirClinic pushes as devices of two clinics over
// HTTP and checks that each pulls only its own clinic's changes.
func TestTokensScopeSyncToTheirClinic(t *testing.T) {
	s := storetest.New(t)
	const otherClinic = "01a23933-6800-7000-8000-0000000000cb"
	if err := s.CreateClinic(t.Context(), otherClinic, "Hilltop"); err != nil {
		t.Fatal(err)
	}
	srv := newPushServer(t, s)
	other := "01a23933-6800-7000-8000-0000000000b2"
	otherToken, err := testSigner(t).Issue(auth.Identity{DeviceID: other, ClinicID: otherClinic})
	if err != nil {
		t.Fatal(err)
	}

	resp := postPush(t, srv, "application/json", pushBody(mutationJSON("01a23e59-c400-7000-8000-000000000101", testNow)))
	_ = resp.Body.Close()

	pullAs := func(token string) int {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v2/sync/pull", http.NoBody)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var page pullResponse
		if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
			t.Fatal(err)
		}
		return len(page.Changes)
	}
	if got := pullAs(testToken(t)); got != 1 {
		t.Errorf("the pushing clinic pulled %d changes, want 1", got)
	}
	if got := pullAs(otherToken); got != 0 {
		t.Errorf("the other clinic pulled %d changes, want 0", got)
	}
}
