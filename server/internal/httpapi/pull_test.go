package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jjordanxstw/fieldsync/server/internal/store"
	"github.com/jjordanxstw/fieldsync/server/internal/store/storetest"
)

// pullStore serves a fixed page and records the requested range.
type pullStore struct {
	fakeStore
	after int64
	limit int
	page  store.PullPage
	err   error
}

func (p *pullStore) Pull(_ context.Context, clinicID string, after int64, limit int) (store.PullPage, error) {
	p.clinic = clinicID
	p.after, p.limit = after, limit
	return p.page, p.err
}

func getPull(t *testing.T, srv interface{ Client() *http.Client }, base, query string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/v2/sync/pull"+query, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken(t))
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /v2/sync/pull%s: %v", query, err)
	}
	return resp
}

func TestPullReturnsAPage(t *testing.T) {
	fake := &pullStore{page: store.PullPage{
		Changes: []store.Change{{
			Seq: 41, MutationID: "01a23e59-c400-7000-8000-000000000101", Entity: "patient",
			EntityID: "01a23e22-d580-7000-8000-000000000001", Op: "update",
			HLC: "1796342400000:00000:" + testDevice, Fields: json.RawMessage(`{"phone": "+15550199"}`),
		}},
		HasMore: true,
	}}
	srv := newPushServer(t, fake)
	resp := getPull(t, srv, srv.URL, "?cursor=40&limit=1")
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if fake.after != 40 || fake.limit != 1 {
		t.Errorf("store asked for after=%d limit=%d", fake.after, fake.limit)
	}
	var body struct {
		Changes []map[string]any `json:"changes"`
		pullResponse
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.NextCursor != "41" || !body.HasMore || !strings.HasSuffix(body.ServerHLC, ":server") {
		t.Errorf("response = %+v", body.pullResponse)
	}
	want := map[string]any{
		"mutation_id": "01a23e59-c400-7000-8000-000000000101", "entity": "patient",
		"entity_id": "01a23e22-d580-7000-8000-000000000001", "op": "update",
		"hlc": "1796342400000:00000:" + testDevice, "fields": map[string]any{"phone": "+15550199"},
	}
	if len(body.Changes) != 1 || fmt.Sprint(body.Changes[0]) != fmt.Sprint(want) {
		t.Errorf("changes = %v", body.Changes)
	}
}

func TestPullDefaultsAndEmptyPages(t *testing.T) {
	tests := []struct {
		query      string
		wantAfter  int64
		wantCursor string
	}{
		{query: "", wantAfter: 0, wantCursor: ""},
		{query: "?cursor=", wantAfter: 0, wantCursor: ""},
		{query: "?cursor=0", wantAfter: 0, wantCursor: "0"},
		{query: "?cursor=17", wantAfter: 17, wantCursor: "17"},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			fake := &pullStore{}
			srv := newPushServer(t, fake)
			resp := getPull(t, srv, srv.URL, tt.query)
			defer func() { _ = resp.Body.Close() }()

			var body pullResponse
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if fake.after != tt.wantAfter || fake.limit != defaultPullLimit {
				t.Errorf("store asked for after=%d limit=%d", fake.after, fake.limit)
			}
			if body.NextCursor != tt.wantCursor || body.HasMore || body.Changes == nil || len(body.Changes) != 0 {
				t.Errorf("response = %+v; want an empty page with next_cursor %q", body, tt.wantCursor)
			}
		})
	}
}

func TestPullRejectsBadParameters(t *testing.T) {
	tests := []struct {
		query string
		code  string
	}{
		{"?cursor=-1", "invalid_cursor"},
		{"?cursor=%2B5", "invalid_cursor"},
		{"?cursor=abc", "invalid_cursor"},
		{"?cursor=99999999999999999999", "invalid_cursor"},
		{"?limit=0", "invalid_limit"},
		{"?limit=501", "invalid_limit"},
		{"?limit=ten", "invalid_limit"},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			srv := newPushServer(t, &pullStore{})
			resp := getPull(t, srv, srv.URL, tt.query)
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", resp.StatusCode)
			}
			if got := decodeError(t, resp); got.Code != tt.code {
				t.Errorf("code = %s, want %s", got.Code, tt.code)
			}
		})
	}
}

func TestPullMapsStoreErrors(t *testing.T) {
	tests := []struct {
		err    error
		status int
		code   string
	}{
		{store.ErrCursorAhead, http.StatusBadRequest, "invalid_cursor"},
		{errors.New("connection reset"), http.StatusInternalServerError, "internal"},
	}
	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			srv := newPushServer(t, &pullStore{err: tt.err})
			resp := getPull(t, srv, srv.URL, "?cursor=5")
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.status)
			}
			if got := decodeError(t, resp); got.Code != tt.code {
				t.Errorf("code = %s, want %s", got.Code, tt.code)
			}
		})
	}
}

// TestPushThenPullEndToEnd pushes over HTTP to a real store, then pulls
// every change back page by page.
func TestPushThenPullEndToEnd(t *testing.T) {
	srv := newPushServer(t, storetest.New(t))
	mutations := make([]string, 3)
	for i := range mutations {
		mutations[i] = strings.Replace(
			mutationJSON(fmt.Sprintf("01a23e59-c400-7000-8000-%012x", i+1), testNow),
			"01a23e22-d580-7000-8000-000000000001", fmt.Sprintf("01a23e22-d580-7000-8000-%012x", i+1), 1)
	}
	pushResp := postPush(t, srv, "application/json", pushBody(mutations...))
	defer func() { _ = pushResp.Body.Close() }()
	if pushResp.StatusCode != http.StatusOK {
		t.Fatalf("push status = %d", pushResp.StatusCode)
	}

	var pulled []string
	cursor := ""
	for range 10 {
		resp := getPull(t, srv, srv.URL, "?limit=2&cursor="+cursor)
		defer func() { _ = resp.Body.Close() }()
		var page pullResponse
		if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
			t.Fatal(err)
		}
		for _, c := range page.Changes {
			pulled = append(pulled, c.MutationID)
		}
		cursor = page.NextCursor
		if !page.HasMore {
			break
		}
	}
	want := []string{
		"01a23e59-c400-7000-8000-000000000001",
		"01a23e59-c400-7000-8000-000000000002",
		"01a23e59-c400-7000-8000-000000000003",
	}
	if fmt.Sprint(pulled) != fmt.Sprint(want) {
		t.Errorf("pulled %v, want %v", pulled, want)
	}
}
