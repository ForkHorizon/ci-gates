// The requests of a run: its three reads at once, the owner requests and opening one.
package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
)

const api = "/api/ci/v2"

// Run is what the server knows of a repository, in the shapes gates read.
type Run struct {
	Config        map[string]any // numbers are json.Number, as the server wrote them
	Baseline      []gate.File
	Approved      []gate.File // protected contents approved for pull requests that are not merged yet
	ApprovedTests []gate.File
}

// FetchRun reads the config (a past version unless 0), the baseline and the approved test edits at once. It returns
// when all three have ended, each with its own retries, and reports the config's error before the baseline's.
func (c *Client) FetchRun(ctx context.Context, repository string, version int) (Run, error) {
	query := "?repository=" + quote(repository)
	pinned := query
	if version != 0 {
		pinned += "&version=" + strconv.Itoa(version)
	}
	var run Run
	var configErr, baselineErr error
	var group sync.WaitGroup
	group.Go(func() { run.Config, configErr = c.config(ctx, api+"/projects/config"+pinned) })
	group.Go(func() { run.Baseline, run.Approved, baselineErr = c.baseline(ctx, api+"/projects/baseline"+query) })
	group.Go(func() { run.ApprovedTests = c.approvedTests(ctx, api+"/changes/test-approved"+query) })
	group.Wait()
	if ctx.Err() != nil { // a stopped run must not go on as if nothing were approved
		return Run{}, stopped()
	}
	if configErr != nil {
		return Run{}, configErr
	}
	if baselineErr != nil {
		return Run{}, baselineErr
	}
	return run, nil
}

func (c *Client) config(ctx context.Context, path string) (map[string]any, error) {
	reply, err := c.timed(ctx, "config", path)
	if err != nil {
		return nil, err
	}
	config, ok := reply["config"].(map[string]any)
	if !ok {
		return nil, invalidReply(path)
	}
	text, err := Canonical(config)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(text))
	if hex.EncodeToString(sum[:]) != reply["digest"] {
		return nil, &Error{Message: "the config digest does not match; refusing to use it"}
	}
	return config, nil
}

func (c *Client) baseline(ctx context.Context, path string) (saved, approved []gate.File, err error) {
	reply, err := c.timed(ctx, "baseline", path)
	if err != nil {
		return nil, nil, err
	}
	baseline, _ := reply["baseline"].(map[string]any)
	saved, savedOK := files(baseline["files"])
	approved, approvedOK := files(reply["approved"])
	if _, sent := reply["approved"]; !savedOK || sent && !approvedOK {
		return nil, nil, invalidReply(path)
	}
	return saved, approved, nil
}

// approvedTests is empty when the server cannot say: the edits then still wait for the owner.
func (c *Client) approvedTests(ctx context.Context, path string) []gate.File {
	reply, err := c.timed(ctx, "test-approved", path)
	if err != nil {
		return nil
	}
	approved, _ := files(reply["approved"])
	return approved
}

// files reads [{path, fingerprint}]; one bad item makes the whole list invalid.
func files(value any) ([]gate.File, bool) {
	items, ok := value.([]any)
	if !ok {
		return nil, false
	}
	found := make([]gate.File, 0, len(items))
	for _, item := range items {
		entry, _ := item.(map[string]any)
		path, isPath := entry["path"].(string)
		value, sent := entry["fingerprint"]
		file := gate.File{Path: path}
		if text, ok := value.(string); ok {
			file.Fingerprint = &text
		} else if value != nil {
			return nil, false
		}
		if !isPath || !sent {
			return nil, false
		}
		found = append(found, file)
	}
	return found, true
}

// RequestStatus lists what happened to the owner requests of a repository, newest first; head may be empty.
func (c *Client) RequestStatus(ctx context.Context, repository, head string) ([]map[string]any, error) {
	path := api + "/changes/status?repository=" + quotePlus(repository)
	if head != "" {
		path += "&head=" + quotePlus(head)
	}
	reply, err := c.get(ctx, path)
	if err != nil {
		return nil, err
	}
	rows, ok := reply["requests"].([]any)
	requests := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		request, isObject := row.(map[string]any)
		ok = ok && isObject
		requests = append(requests, request)
	}
	if !ok {
		return nil, invalidReply(path)
	}
	return requests, nil
}

// TestEdit is one file of a request to the owner; a nil fingerprint means the file is not there.
type TestEdit struct {
	Path        string  `json:"path"`
	Kind        string  `json:"kind"` // modified, added or deleted
	Fingerprint *string `json:"fingerprint"`
	Previous    *string `json:"previous"`
}

// OpenTestRequest asks the owner to approve edits to existing tests and returns the request's number. It is sent
// once: a repeated POST could open a second request.
func (c *Client) OpenTestRequest(ctx context.Context, repository string, items []TestEdit, reason string) (int64, error) {
	body, err := json.Marshal(struct {
		Repository string     `json:"repository"`
		Items      []TestEdit `json:"items"`
		Reason     string     `json:"reason"`
	}{repository, items, reason})
	if err != nil {
		return 0, &Error{Message: err.Error()}
	}
	path := api + "/changes/test-request"
	c.http.CloseIdleConnections() // the checks ran since the last request: a dead connection would lose this one try
	reply, failure := c.once(ctx, http.MethodPost, path, body)
	if failure != nil {
		return 0, failure
	}
	number, _ := reply["id"].(json.Number)
	id, err := number.Int64()
	if err != nil {
		return 0, invalidReply(path)
	}
	return id, nil
}

// quotePlus is Python's quote_plus(text, safe="/"), quote is quote(text, safe="/").
func quotePlus(text string) string { return strings.ReplaceAll(url.QueryEscape(text), "%2F", "/") }
func quote(text string) string     { return strings.ReplaceAll(quotePlus(text), "+", "%20") }
