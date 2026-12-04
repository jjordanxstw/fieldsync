package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jjordanxstw/fieldsync/server/internal/store"
	"github.com/jjordanxstw/fieldsync/server/internal/store/storetest"
)

func TestPullReturnsBaseAndConflictsOnlyWhenSet(t *testing.T) {
	fake := &pullStore{page: store.PullPage{Changes: []store.Change{
		{
			Seq: 1, MutationID: "01a23e59-c400-7000-8000-000000000101", Entity: "patient",
			EntityID: "01a23e22-d580-7000-8000-000000000001", Op: "update",
			HLC: "1796342400000:00000:" + testDevice, Fields: json.RawMessage(`{"phone":"+15550199"}`),
		},
		{
			Seq: 2, MutationID: "01a23e59-c400-7000-8000-000000000102", Entity: "patient",
			EntityID: "01a23e22-d580-7000-8000-000000000001", Op: "update",
			HLC:       "1796342400001:00000:" + testDevice,
			Fields:    json.RawMessage(`{"tags":{"remove":["follow-up"]}}`),
			Base:      json.RawMessage(`{"tags":["1796342300000:00000:a"]}`),
			Conflicts: json.RawMessage(`{"allergies":[]}`),
		},
	}}}
	srv := newPushServer(t, fake)
	resp := getPull(t, srv, srv.URL, "")
	defer func() { _ = resp.Body.Close() }()

	var body struct {
		Changes []map[string]json.RawMessage `json:"changes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if len(body.Changes) != 2 {
		t.Fatalf("got %d changes", len(body.Changes))
	}
	if _, ok := body.Changes[0]["base"]; ok {
		t.Error("a change without base has a base member")
	}
	if _, ok := body.Changes[0]["conflicts"]; ok {
		t.Error("a change without conflicts has a conflicts member")
	}
	if got := string(body.Changes[1]["base"]); got != `{"tags":["1796342300000:00000:a"]}` {
		t.Errorf("base = %s", got)
	}
	if got := string(body.Changes[1]["conflicts"]); got != `{"allergies":[]}` {
		t.Errorf("conflicts = %s", got)
	}
}

func TestVersionOneRoutesAreGone(t *testing.T) {
	srv := newPushServer(t, &fakeStore{})
	for _, path := range []string{"/v1/sync/pull", "/v1/sync/push"} {
		resp := doRequest(t, srv, http.MethodGet, path)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, resp.StatusCode)
		}
	}
}

// TestConflictEndToEnd pushes two concurrent allergy edits over HTTP to a
// real store and pulls the conflict back.
func TestConflictEndToEnd(t *testing.T) {
	srv := newPushServer(t, storetest.New(t))
	const patient = "01a23e22-d580-7000-8000-000000000001"
	other := "01a23933-6800-7000-8000-0000000000b2"
	h0 := fmt.Sprintf("%013d:00000:%s", testNow-60_000, testDevice)
	create := fmt.Sprintf(`{"id":"01a23e59-c400-7000-8000-000000000001","entity":"patient","entity_id":%q,`+
		`"op":"create","hlc":%q,"fields":{"given_name":"Amara","family_name":"Okafor","sex":"female","allergies":["penicillin"]}}`,
		patient, h0)
	edit := func(id, device string, wall int64, allergies string) string {
		return fmt.Sprintf(`{"id":%q,"entity":"patient","entity_id":%q,"op":"update","hlc":"%013d:00000:%s",`+
			`"fields":{"allergies":%s},"base":{"allergies":[%q]}}`, id, patient, wall, device, allergies, h0)
	}

	pushAs := func(device string, mutations ...string) {
		t.Helper()
		body := fmt.Sprintf(`{"device_id":%q,"mutations":[%s]}`, device, strings.Join(mutations, ","))
		resp := postPush(t, srv, "application/json", body)
		defer func() { _ = resp.Body.Close() }()
		var got pushResponse
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		for _, r := range got.Results {
			if r.Status != "applied" {
				t.Fatalf("push result %+v", r)
			}
		}
	}
	pushAs(testDevice, create, edit("01a23e59-c400-7000-8000-000000000002", testDevice, testNow-1000, `["penicillin","latex"]`))
	pushAs(other, edit("01a23e59-c400-7000-8000-000000000003", other, testNow, `[]`))

	resp := getPull(t, srv, srv.URL, "")
	defer func() { _ = resp.Body.Close() }()
	var page struct {
		Changes []struct {
			MutationID string `json:"mutation_id"`
			Conflicts  map[string][]struct {
				HLC   string   `json:"hlc"`
				Value []string `json:"value"`
			} `json:"conflicts"`
		} `json:"changes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		t.Fatal(err)
	}
	if len(page.Changes) != 3 {
		t.Fatalf("got %d changes, want 3", len(page.Changes))
	}
	last := page.Changes[2]
	if candidates := last.Conflicts["allergies"]; len(candidates) != 2 ||
		strings.Join(candidates[0].Value, ",") != "penicillin,latex" || len(candidates[1].Value) != 0 {
		t.Errorf("conflicts = %+v", last.Conflicts)
	}
}
