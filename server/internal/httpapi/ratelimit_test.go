package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
	"github.com/jjordanxstw/fieldsync/server/internal/ratelimit"
)

// limitedServer returns a server whose enrollment and token endpoints allow
// perMinute requests per client and minute, on a clock that does not move.
func limitedServer(t *testing.T, perMinute int, trusted []netip.Prefix) *httptest.Server {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	clock, err := hlc.NewClock("server", hlc.WithMaxDrift(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	limiter := ratelimit.New(perMinute, func() time.Time { return now })
	srv := httptest.NewServer(NewHandler(logger, nil, clock, testSigner(t), WithAuthRateLimit(limiter, trusted)))
	t.Cleanup(srv.Close)
	return srv
}

// postText posts a plain-text body, which the device endpoints refuse with
// 415 before they reach the store, and returns the response.
func postText(t *testing.T, srv *httptest.Server, path, forwardedFor string) (int, http.Header, map[string]any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+path, strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "text/plain")
	if forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", forwardedFor)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode %s response: %v", path, err)
	}
	return resp.StatusCode, resp.Header, body
}

func TestEnrollmentAndTokenRequestsShareARateLimit(t *testing.T) {
	srv := limitedServer(t, 2, nil)
	for _, path := range []string{"/v2/devices/register", "/v2/devices/token"} {
		if status, _, body := postText(t, srv, path, ""); status != http.StatusUnsupportedMediaType {
			t.Fatalf("%s within the limit: status %d, body %v", path, status, body)
		}
	}
	status, header, body := postText(t, srv, "/v2/devices/register", "")
	if status != http.StatusTooManyRequests || errorCode(body) != codeRateLimited {
		t.Fatalf("over the limit: status %d, body %v", status, body)
	}
	if got := header.Get("Retry-After"); got != "30" {
		t.Errorf("Retry-After = %q, want 30", got)
	}
	detail, _ := body["error"].(map[string]any)
	if message, _ := detail["message"].(string); !strings.Contains(message, "retry in 30 s") {
		t.Errorf("message = %q", message)
	}
	if status, _, _ := postText(t, srv, "/v2/devices/token", ""); status != http.StatusTooManyRequests {
		t.Errorf("the token endpoint was not limited: status %d", status)
	}
}

func TestSyncEndpointsAreNotRateLimited(t *testing.T) {
	srv := limitedServer(t, 1, nil)
	for range 3 {
		resp := doRequest(t, srv, http.MethodGet, "/v2/sync/pull")
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("pull without a token: status %d, want 401", resp.StatusCode)
		}
	}
}

func TestRateLimitUsesTheForwardedAddressFromTrustedProxies(t *testing.T) {
	loopback := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	srv := limitedServer(t, 1, loopback)
	if status, _, _ := postText(t, srv, "/v2/devices/register", "198.51.100.1"); status != http.StatusUnsupportedMediaType {
		t.Fatalf("first client: status %d", status)
	}
	// Another client behind the same proxy has its own budget.
	if status, _, _ := postText(t, srv, "/v2/devices/register", "198.51.100.2"); status != http.StatusUnsupportedMediaType {
		t.Fatalf("second client: status %d", status)
	}
	if status, _, _ := postText(t, srv, "/v2/devices/register", "198.51.100.1"); status != http.StatusTooManyRequests {
		t.Fatalf("first client again: status %d, want 429", status)
	}

	// Without trust, every client behind the proxy shares the proxy's budget.
	untrusted := limitedServer(t, 1, nil)
	postText(t, untrusted, "/v2/devices/register", "198.51.100.1")
	if status, _, _ := postText(t, untrusted, "/v2/devices/register", "198.51.100.2"); status != http.StatusTooManyRequests {
		t.Fatalf("untrusted proxy: status %d, want 429", status)
	}
}

func TestNoRateLimitByDefault(t *testing.T) {
	srv := newTestServer(t)
	for range 5 {
		if status, _, _ := postText(t, srv, "/v2/devices/register", ""); status != http.StatusUnsupportedMediaType {
			t.Fatalf("status %d, want 415", status)
		}
	}
}
