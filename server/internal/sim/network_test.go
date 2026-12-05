package sim

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
)

// errLost is returned when the network drops a request or its response.
var errLost = errors.New("sim: message lost")

type pushResult struct {
	MutationID string `json:"mutation_id"`
	Status     string `json:"status"`
	Error      *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type pushResponse struct {
	Results   []pushResult `json:"results"`
	ServerHLC string       `json:"server_hlc"`
}

type pullResponse struct {
	Changes    []wireChange `json:"changes"`
	NextCursor string       `json:"next_cursor"`
	HasMore    bool         `json:"has_more"`
	ServerHLC  string       `json:"server_hlc"`
}

// stats counts what the network did, so a test can check that a run
// exercised the failure paths.
type stats struct {
	requests, lostRequests, lostResponses, duplicates, refreshes int
}

// statusError is a response with an error status.
type statusError struct {
	status int
	body   string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("status %d: %s", e.status, e.body)
}

// network sends requests to the real HTTP handler and may drop a request
// before the server sees it, drop the response after the server applied it,
// or deliver a push twice. It records the order in which the server applied
// mutations.
type network struct {
	ctx    context.Context
	srv    *httptest.Server
	random *rand.Rand
	// lossRate and duplicateRate are probabilities per request.
	lossRate, duplicateRate float64
	// applied lists writeKeys in the order the server applied them.
	applied  []string
	rejected []pushResult
	stats    stats
}

func (n *network) chance(p float64) bool {
	return p > 0 && n.random.Float64() < p
}

// register enrolls a device with an enrollment code and keeps its secret
// and first access token.
func (n *network) register(d *device, code string) error {
	body, err := json.Marshal(map[string]string{"device_id": d.id, "enrollment_code": code})
	if err != nil {
		return err
	}
	var resp struct {
		DeviceSecret string `json:"device_secret"`
		AccessToken  string `json:"access_token"`
	}
	if err := n.do(http.MethodPost, "/v2/devices/register", body, "", &resp); err != nil {
		return err
	}
	d.secret, d.token = resp.DeviceSecret, resp.AccessToken
	return nil
}

// authorized sends a request with the device's access token, and when the
// server answers 401, gets a new token with the device secret and retries.
func (n *network) authorized(d *device, method, path string, body []byte, out any) error {
	err := n.do(method, path, body, d.token, out)
	var status *statusError
	if !errors.As(err, &status) || status.status != http.StatusUnauthorized {
		return err
	}
	n.stats.refreshes++
	refresh, err := json.Marshal(map[string]string{"device_id": d.id, "device_secret": d.secret})
	if err != nil {
		return err
	}
	var resp struct {
		AccessToken string `json:"access_token"`
	}
	if err := n.do(http.MethodPost, "/v2/devices/token", refresh, "", &resp); err != nil {
		return err
	}
	d.token = resp.AccessToken
	return n.do(method, path, body, d.token, out)
}

func (n *network) push(d *device, mutations []json.RawMessage) (pushResponse, error) {
	if n.chance(n.lossRate / 2) {
		n.stats.lostRequests++
		return pushResponse{}, errLost
	}
	body, err := json.Marshal(map[string]any{"device_id": d.id, "mutations": mutations})
	if err != nil {
		return pushResponse{}, err
	}
	resp, err := n.sendPush(d, body)
	if err != nil {
		return pushResponse{}, err
	}
	if n.chance(n.duplicateRate) {
		// A client that timed out and retried: the server sees the batch again.
		n.stats.duplicates++
		if _, err := n.sendPush(d, body); err != nil {
			return pushResponse{}, err
		}
	}
	if n.chance(n.lossRate / 2) {
		n.stats.lostResponses++
		return pushResponse{}, errLost
	}
	return resp, nil
}

func (n *network) sendPush(d *device, body []byte) (pushResponse, error) {
	var resp pushResponse
	if err := n.authorized(d, http.MethodPost, "/v2/sync/push", body, &resp); err != nil {
		return resp, err
	}
	for _, r := range resp.Results {
		switch r.Status {
		case "applied":
			n.applied = append(n.applied, writeKey(d.clinic, r.MutationID))
		case "rejected":
			n.rejected = append(n.rejected, r)
		}
	}
	return resp, nil
}

func (n *network) pull(d *device, cursor string, limit int) (pullResponse, error) {
	if n.chance(n.lossRate / 2) {
		n.stats.lostRequests++
		return pullResponse{}, errLost
	}
	var resp pullResponse
	query := url.Values{"cursor": {cursor}, "limit": {fmt.Sprint(limit)}}
	if err := n.authorized(d, http.MethodGet, "/v2/sync/pull?"+query.Encode(), nil, &resp); err != nil {
		return resp, err
	}
	if n.chance(n.lossRate / 2) {
		n.stats.lostResponses++
		return pullResponse{}, errLost
	}
	return resp, nil
}

func (n *network) do(method, path string, body []byte, token string, out any) error {
	n.stats.requests++
	req, err := http.NewRequestWithContext(n.ctx, method, n.srv.URL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := n.srv.Client().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("%s %s: %w", method, path, &statusError{status: resp.StatusCode, body: string(raw)})
	}
	return json.Unmarshal(raw, out)
}
