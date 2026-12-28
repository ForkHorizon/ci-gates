// The HTTP side: device settings and one request with its retries.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/timings"
)

const (
	tokenHeader    = "x-ci-scope-config-token"
	attemptTimeout = 15 * time.Second
	maxReply       = 2_000_000
	maxNotFound    = 10_000
)

// About 7 s of retries covers a server restart; a longer outage still fails the run.
var retryDelays = []time.Duration{2 * time.Second, 5 * time.Second}

// Client talks to the CI Scope server with the device's read token.
type Client struct {
	base, token string
	secrets     []string
	http        *http.Client
	Timings     *timings.Recorder // gets the reads of FetchRun
}

// Load makes a client from the environment or the device file.
func Load() (*Client, error) {
	settings, secrets, err := core.LoadSettings()
	if errors.Is(err, core.ErrNoDevice) {
		return nil, &Error{Kind: Unavailable, Message: "this device is not set up: missing " + core.DevicePath()}
	}
	if err != nil {
		return nil, &Error{Message: err.Error()}
	}
	return newClient(settings, secrets), nil
}

func newClient(settings core.Settings, secrets []string) *Client {
	http1 := new(http.Protocols) // an HTTP/2 connection that went silent stays in use after a timeout
	http1.SetHTTP1(true)
	return &Client{
		base: settings.URL, token: settings.ReadToken, secrets: append([]string{settings.ReadToken}, secrets...),
		http: &http.Client{
			Timeout:   attemptTimeout,
			Transport: direct{&http.Transport{Proxy: http.ProxyFromEnvironment, Protocols: http1, DisableCompression: true}},
		},
	}
}

// direct drops the address of a redirect, so http.Client returns it like any refusal: following it would send the
// token there.
type direct struct{ *http.Transport }

func (d direct) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := d.Transport.RoundTrip(request)
	if err == nil {
		response.Header.Del("Location")
	}
	return response, err
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}

// get repeats a read that hits a restarting server; anything else fails at once.
func (c *Client) get(ctx context.Context, path string) (map[string]any, error) {
	for _, delay := range retryDelays {
		reply, err := c.once(ctx, http.MethodGet, path, nil)
		if err == nil || !err.restarting {
			return reply, plain(err)
		}
		sleep(ctx, delay)
		c.http.CloseIdleConnections() // the server restarted or the network changed: ask on a new connection
	}
	reply, err := c.once(ctx, http.MethodGet, path, nil)
	return reply, plain(err)
}

// timed is get for a read of a run: one entry, with its retries.
func (c *Client) timed(ctx context.Context, name, path string) (map[string]any, error) {
	started := c.Timings.Now()
	reply, err := c.get(ctx, path)
	status := timings.OK
	if err != nil {
		status = timings.Error
	}
	c.Timings.Add(timings.Request, name, status, started, c.Timings.Now())
	return reply, err
}

// once sends one request. Whatever failed after the caller stopped is a stop.
func (c *Client) once(ctx context.Context, method, path string, body []byte) (map[string]any, *Error) {
	reply, err := c.attempt(ctx, method, path, body)
	if err != nil && ctx.Err() != nil {
		return nil, stopped()
	}
	return reply, err
}

func (c *Client) attempt(ctx context.Context, method, path string, body []byte) (map[string]any, *Error) {
	request, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return nil, &Error{Message: "the CI Scope server address is malformed"}
	}
	request.Header.Set(tokenHeader, c.token)
	request.Header.Set("accept", "application/json")
	if body != nil {
		request.Header.Set("content-type", "application/json")
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, c.unreachable(err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode/100 != 2 {
		return nil, refusal(method, response)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxReply))
	var network net.Error
	if errors.As(err, &network) {
		return nil, c.unreachable(err)
	}
	if err != nil { // cut off or garbled: asked again, but no reason for a git hook to skip
		failure := invalidReply(path)
		failure.restarting = true
		return nil, failure
	}
	reply, ok := decode(raw).(map[string]any)
	if !ok {
		return nil, invalidReply(path)
	}
	return reply, nil
}

func (c *Client) unreachable(err error) *Error {
	var wrapped *url.Error
	if errors.As(err, &wrapped) {
		err = wrapped.Err // without the address
	}
	message := core.Redact("cannot reach the CI Scope server: "+err.Error(), c.secrets)
	return &Error{Kind: Unavailable, Message: message, restarting: true}
}

func refusal(method string, response *http.Response) *Error {
	code := response.StatusCode
	if code == http.StatusNotFound && method == http.MethodGet {
		return &Error{Kind: NotRegistered, Message: notFoundMessage(response.Body)}
	}
	restarting := code == http.StatusBadGateway || code == http.StatusServiceUnavailable || code == http.StatusGatewayTimeout
	return &Error{Kind: Unavailable, Message: fmt.Sprintf("the server refused the request (%d)", code), restarting: restarting}
}

// notFoundMessage: the server answers 404 for two reasons; a registered project must not be called unregistered.
func notFoundMessage(body io.Reader) string {
	raw, _ := io.ReadAll(io.LimitReader(body, maxNotFound))
	if reply, _ := decode(raw).(map[string]any); reply["error"] == "baseline_not_found" {
		return "this repository is registered with CI Scope but has no protected-files baseline yet: " +
			"the owner saves one on the website (Projects, then the repository)"
	}
	return "this repository is not registered with CI Scope"
}

// decode reads one JSON value with its numbers as written; nil for anything else.
func decode(raw []byte) any {
	if !utf8.Valid(raw) { // the decoder would replace the bytes, not refuse them
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return nil
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil
	}
	return value
}
