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
	requests, lostRequests, lostResponses, duplicates int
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
	// applied lists mutation IDs in the order the server applied them.
	applied  []string
	rejected []pushResult
	stats    stats
}

func (n *network) chance(p float64) bool {
	return p > 0 && n.random.Float64() < p
}

func (n *network) push(deviceID string, mutations []json.RawMessage) (pushResponse, error) {
	if n.chance(n.lossRate / 2) {
		n.stats.lostRequests++
		return pushResponse{}, errLost
	}
	body, err := json.Marshal(map[string]any{"device_id": deviceID, "mutations": mutations})
	if err != nil {
		return pushResponse{}, err
	}
	resp, err := n.sendPush(body)
	if err != nil {
		return pushResponse{}, err
	}
	if n.chance(n.duplicateRate) {
		// A client that timed out and retried: the server sees the batch again.
		n.stats.duplicates++
		if _, err := n.sendPush(body); err != nil {
			return pushResponse{}, err
		}
	}
	if n.chance(n.lossRate / 2) {
		n.stats.lostResponses++
		return pushResponse{}, errLost
	}
	return resp, nil
}

func (n *network) sendPush(body []byte) (pushResponse, error) {
	var resp pushResponse
	if err := n.do(http.MethodPost, "/v2/sync/push", body, &resp); err != nil {
		return resp, err
	}
	for _, r := range resp.Results {
		switch r.Status {
		case "applied":
			n.applied = append(n.applied, r.MutationID)
		case "rejected":
			n.rejected = append(n.rejected, r)
		}
	}
	return resp, nil
}

func (n *network) pull(cursor string, limit int) (pullResponse, error) {
	if n.chance(n.lossRate / 2) {
		n.stats.lostRequests++
		return pullResponse{}, errLost
	}
	var resp pullResponse
	query := url.Values{"cursor": {cursor}, "limit": {fmt.Sprint(limit)}}
	if err := n.do(http.MethodGet, "/v2/sync/pull?"+query.Encode(), nil, &resp); err != nil {
		return resp, err
	}
	if n.chance(n.lossRate / 2) {
		n.stats.lostResponses++
		return pullResponse{}, errLost
	}
	return resp, nil
}

func (n *network) do(method, path string, body []byte, out any) error {
	n.stats.requests++
	req, err := http.NewRequestWithContext(n.ctx, method, n.srv.URL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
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
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s: status %d: %s", method, path, resp.StatusCode, raw)
	}
	return json.Unmarshal(raw, out)
}
