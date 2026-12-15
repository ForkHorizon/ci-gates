// Loads device settings and makes bounded HTTP requests.
package main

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
	"time"
)

const configHeader = "x-ci-scope-config-token"
const agentHeader = "x-ci-scope-agent-token"

type settings struct{ url, readToken, agentToken string }

var printableToken = regexp.MustCompile(`^[!-~]+$`)

type server struct {
	base string
	read string
	ctx  context.Context
}

func loadSettings() (settings, []string, error) {
	envURL, envRead := os.Getenv("CI_SCOPE_URL"), os.Getenv("CI_SCOPE_CONFIG_TOKEN")
	envAgent := os.Getenv("CI_SCOPE_AGENT_TOKEN")
	secrets := []string{envRead, envAgent}
	device := map[string]any{}
	home, _ := os.UserHomeDir()
	path := filepath.Join(home, ".config/ci-scope/device.json")
	deviceSecure := false
	if data, secure, err := readDevice(path); err == nil {
		device, deviceSecure = data, secure
		secrets = append(secrets, stringValue(device["token"]), stringValue(device["agentToken"]))
	}
	u, read, agent := envURL, envRead, envAgent
	if u == "" || read == "" {
		if len(device) == 0 {
			return settings{}, secrets, fmt.Errorf("CI Scope settings (~/.config/ci-scope/device.json or CI_SCOPE_URL): this device is not set up: tell the owner")
		} else if !deviceSecure {
			return settings{}, secrets, fmt.Errorf("CI Scope settings (~/.config/ci-scope/device.json): must not be readable by other users (chmod 600): tell the owner")
		}
		u, read = stringValue(device["url"]), stringValue(device["token"])
	}
	if agent == "" && deviceSecure {
		agent = stringValue(device["agentToken"])
	}
	parsed, err := url.Parse(u)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Scheme != "https" && (parsed.Scheme != "http" || parsed.Hostname() != "localhost") || !printableToken.MatchString(read) {
		return settings{}, secrets, fmt.Errorf("CI Scope settings (~/.config/ci-scope/device.json or CI_SCOPE_URL): malformed URL or read token: tell the owner")
	}
	return settings{strings.TrimRight(u, "/"), read, agent}, secrets, nil
}

func (s server) fetch(path string, timeout time.Duration) (map[string]any, error) {
	status, body, err := s.request(http.MethodGet, s.base+path, credential{header: configHeader, token: s.read}, nil, timeout)
	if err != nil {
		return nil, err
	}
	if status == 401 {
		return nil, rejectedError{"the server refused this device's read token (401): tell the owner"}
	}
	if status >= 400 && status < 500 && status != 408 && status != 429 {
		code := fmt.Sprint(status)
		if e := stringValue(body["error"]); serverErrorCode.MatchString(e) {
			code += ", " + e
		}
		return nil, rejectedError{"the CI Scope server refused the request (" + code + "): tell the owner"}
	}
	if status != 200 || body == nil {
		return nil, fmt.Errorf("the CI Scope server answered %d for %s", status, path)
	}
	return body, nil
}

func (s server) request(method, endpoint string, auth credential, payload map[string]any, timeout time.Duration) (int, map[string]any, error) {
	if timeout <= 0 {
		return 0, nil, fmt.Errorf("the CI Scope server request timed out")
	}
	var body io.Reader
	if payload != nil {
		raw, _ := json.Marshal(payload)
		body = strings.NewReader(string(raw))
	}
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set(auth.header, auth.token)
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
func stringValue(v any) string { s, _ := v.(string); return s }
func intValue(v any) int64 {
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
