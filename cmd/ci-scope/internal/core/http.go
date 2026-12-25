// Loads device settings and makes bounded HTTP requests.
package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const configHeader = "x-ci-scope-config-token"
const AgentHeader = "x-ci-scope-agent-token"

type Settings struct{ URL, ReadToken, AgentToken string }

var PrintableToken = regexp.MustCompile(`^[!-~]+$`)

type Server struct {
	Base string
	Read string
	Ctx  context.Context
}

// ErrNoDevice: the home folder shows no device file, so a git hook skips; any other settings problem is an error.
var ErrNoDevice = errors.New("this device is not set up")

// DevicePath is where the owner's setup writes the server address and the tokens.
func DevicePath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config/ci-scope/device.json")
}

func noDevice(path string) bool {
	info, err := os.Stat(path)
	return filepath.IsAbs(path) && (err != nil || !info.Mode().IsRegular())
}

func LoadSettings() (Settings, []string, error) {
	envURL, envRead := os.Getenv("CI_SCOPE_URL"), os.Getenv("CI_SCOPE_CONFIG_TOKEN")
	envAgent := os.Getenv("CI_SCOPE_AGENT_TOKEN")
	secrets := []string{envRead, envAgent}
	device := map[string]any{}
	path := DevicePath()
	deviceSecure := false
	if data, secure, err := readDevice(path); err == nil {
		device, deviceSecure = data, secure
		secrets = append(secrets, StringValue(device["token"]), StringValue(device["agentToken"]))
	}
	u, read, agent := envURL, envRead, envAgent
	if u == "" || read == "" {
		if noDevice(path) {
			return Settings{}, secrets, fmt.Errorf("CI Scope settings (~/.config/ci-scope/device.json or CI_SCOPE_URL): %w: tell the owner", ErrNoDevice)
		} else if len(device) == 0 {
			return Settings{}, secrets, fmt.Errorf("CI Scope settings (~/.config/ci-scope/device.json or CI_SCOPE_URL): this device is not set up: tell the owner")
		} else if !deviceSecure {
			return Settings{}, secrets, fmt.Errorf("CI Scope settings (~/.config/ci-scope/device.json): must not be readable by other users (chmod 600): tell the owner")
		}
		u, read = StringValue(device["url"]), StringValue(device["token"])
	}
	if agent == "" && deviceSecure {
		agent = StringValue(device["agentToken"])
	}
	parsed, err := url.Parse(u)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Scheme != "https" && (parsed.Scheme != "http" || strings.ToLower(parsed.Hostname()) != "localhost") || !PrintableToken.MatchString(read) {
		return Settings{}, secrets, fmt.Errorf("CI Scope settings (~/.config/ci-scope/device.json or CI_SCOPE_URL): malformed URL or read token: tell the owner")
	}
	if parsed.Scheme == "http" { // Go keeps only the lower-case name away from HTTP_PROXY, which would get the token
		parsed.Host = strings.ToLower(parsed.Host)
		u = parsed.String()
	}
	return Settings{strings.TrimRight(u, "/"), read, agent}, secrets, nil
}

func (s Server) Fetch(path string, timeout time.Duration) (map[string]any, error) {
	status, body, err := s.Request(http.MethodGet, s.Base+path, Credential{Header: configHeader, Token: s.Read}, nil, timeout)
	if err != nil {
		return nil, err
	}
	if status == 401 {
		return nil, rejectedError{"the server refused this device's read token (401): tell the owner"}
	}
	if status >= 400 && status < 500 && status != 408 && status != 429 {
		code := fmt.Sprint(status)
		if e := StringValue(body["error"]); serverErrorCode.MatchString(e) {
			code += ", " + e
		}
		return nil, rejectedError{"the CI Scope server refused the request (" + code + "): tell the owner"}
	}
	if status != 200 || body == nil {
		return nil, fmt.Errorf("the CI Scope server answered %d for %s", status, path)
	}
	return body, nil
}

func (s Server) Request(method, endpoint string, auth Credential, payload map[string]any, timeout time.Duration) (int, map[string]any, error) {
	if timeout <= 0 {
		return 0, nil, fmt.Errorf("the CI Scope server request timed out")
	}
	var body io.Reader
	if payload != nil {
		raw, _ := json.Marshal(payload)
		body = strings.NewReader(string(raw))
	}
	ctx := s.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set(auth.Header, auth.Token)
	req.Header.Set("accept", "application/json")
	if payload != nil {
		req.Header.Set("content-type", "application/json")
	}
	client := &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("cannot reach the CI Scope server (%s)", errorKind(err))
	}
	defer func() { _ = resp.Body.Close() }()
	limit := int64(2_000_000)
	if resp.StatusCode >= 400 {
		limit = 100_000
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, limit))
	if readErr != nil && resp.StatusCode == http.StatusOK {
		return resp.StatusCode, nil, fmt.Errorf("cannot read server response")
	}
	var data map[string]any
	if json.Unmarshal(raw, &data) != nil {
		data = nil
	}
	if data != nil {
		data["_date"] = resp.Header.Get("Date")
	}
	return resp.StatusCode, data, nil
}

func errorKind(err error) string {
	if err == nil {
		return ""
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return "ConnectError"
	}
	if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "timeout") {
		return "Timeout"
	}
	return "NetworkError"
}
func StringValue(v any) string { s, _ := v.(string); return s }
func IntValue(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	}
	return 0
}

func readDevice(path string) (map[string]any, bool, error) {
	if !filepath.IsAbs(path) { // without HOME a checkout could bring its own server and token
		return nil, false, fmt.Errorf("no home folder")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("device settings are not a regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 1_000_001))
	if err != nil || len(raw) > 1_000_000 {
		return nil, false, fmt.Errorf("cannot read device settings")
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, false, err
	}
	return data, info.Mode().Perm()&0o077 == 0, nil
}

func FetchJobs(api Server, t Target, timeout time.Duration) (map[string]any, error) {
	q := url.Values{"repository": {t.Repository}, "head": {t.Head}}
	return api.Fetch("/api/ci/v2/local-gates/jobs?"+strings.ReplaceAll(q.Encode(), "%2F", "/"), timeout)
}

func fetchRequestStatus(api Server, repository, head string, timeout time.Duration) ([]any, error) {
	q := url.Values{"repository": {repository}, "head": {head}}
	reply, err := api.Fetch("/api/ci/v2/changes/status?"+strings.ReplaceAll(q.Encode(), "%2F", "/"), timeout)
	if err != nil {
		return nil, err
	}
	requests, ok := reply["requests"].([]any)
	if !ok {
		return nil, fmt.Errorf("the server sent an invalid owner request reply")
	}
	return requests, nil
}

func RequestRowsForFailure(reply map[string]any, t Target, api Server, timeout time.Duration) ([]any, error) {
	job := CurrentJob(MatchingJobs(reply, t))
	if job != nil && job["status"] == "failed" {
		report, _ := job["report"].(map[string]any)
		if !BoolValue(report["environment"]) {
			return fetchRequestStatus(api, StringValue(job["repository"]), t.Head, timeout)
		}
	}
	return nil, nil
}

func RejectedRequest(err error) bool { var r rejectedError; return errors.As(err, &r) }

const PollInterval = 3 * time.Second

func MinDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func MatchingJobs(reply map[string]any, t Target) []map[string]any {
	rows, _ := reply["recent"].([]any)
	found := []map[string]any{}
	for _, row := range rows {
		job, ok := row.(map[string]any)
		if ok && job["headSha"] == t.Head && strings.EqualFold(StringValue(job["repository"]), t.Repository) {
			found = append(found, job)
		}
	}
	return found
}

func ExactInteger(v any) bool {
	switch n := v.(type) {
	case int, int64:
		return true
	case float64:
		return n == float64(int64(n))
	}
	return false
}
