// Statuses, texts, the other two requests, the transport and the token.
package server

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func TestARefusalIsNotAskedAgain(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		reply answer
		kind  Kind
		text  string
	}{
		"401":                          {answer{status: 401}, Unavailable, "the server refused the request (401)"},
		"403":                          {answer{status: 403}, Unavailable, "the server refused the request (403)"},
		"408":                          {answer{status: 408}, Unavailable, "the server refused the request (408)"},
		"429":                          {answer{status: 429}, Unavailable, "the server refused the request (429)"},
		"500":                          {answer{status: 500, body: "{}"}, Unavailable, "the server refused the request (500)"},
		"404 no config":                {answer{status: 404, body: `{"error":"project_config_not_found"}`}, NotRegistered, notRegistered},
		"404 no baseline":              {answer{status: 404, body: `{"error":"baseline_not_found"}`}, NotRegistered, noBaseline},
		"404 unreadable":               {answer{status: 404, body: "<html>"}, NotRegistered, notRegistered},
		"404 not an object":            {answer{status: 404, body: `["baseline_not_found"]`}, NotRegistered, notRegistered},
		"redirect to another host":     {answer{status: 302, location: "http://evil.example/"}, Unavailable, "the server refused the request (302)"},
		"redirect to a broken address": {answer{status: 302, location: "http://%zz/"}, Unavailable, "the server refused the request (302)"},
		"redirect to the same host":    {answer{status: 307, location: approvedRoute}, Unavailable, "the server refused the request (307)"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFake().on(statusRoute, test.reply)
			inBubble(t, f, func(t *testing.T, c *Client) {
				_, err := c.RequestStatus(context.Background(), repo, "")
				wantError(t, err, test.kind, test.text)
				if err.Error() != test.text {
					t.Fatalf("text = %q, want %q", err, test.text)
				}
			})
			if f.count(statusRoute) != 1 || f.count(approvedRoute) != 0 {
				t.Fatalf("calls: %v", f.calls)
			}
		})
	}
}

func TestRequestStatus(t *testing.T) {
	t.Parallel()
	f := newFake().on(statusRoute, ok(`{"requests":[{"id":12,"pullRequest":null},{"id":11}]}`), ok(`{"requests":[]}`), ok(`{}`), ok(`{"requests":[1]}`))
	inBubble(t, f, func(t *testing.T, c *Client) {
		found, err := c.RequestStatus(context.Background(), "o/a b", "abc&x=1")
		want := []map[string]any{{"id": json.Number("12"), "pullRequest": nil}, {"id": json.Number("11")}}
		if err != nil || !reflect.DeepEqual(found, want) {
			t.Fatalf("found %v, error %v", found, err)
		}
		if found, err = c.RequestStatus(context.Background(), repo, ""); err != nil || len(found) != 0 {
			t.Fatalf("found %v, error %v", found, err)
		}
		for range 2 {
			_, err = c.RequestStatus(context.Background(), repo, "")
			wantError(t, err, Failed, "invalid reply for "+statusRoute)
		}
	})
	if got, want := f.calls[statusRoute][0].uri, statusRoute+"?repository=o/a+b&head=abc%26x%3D1"; got != want {
		t.Errorf("asked %s, want %s", got, want)
	}
	if got, want := f.calls[statusRoute][1].uri, statusRoute+"?repository="+repo; got != want {
		t.Errorf("asked %s, want %s", got, want)
	}
}

func TestOpenTestRequest(t *testing.T) {
	t.Parallel()
	f := newFake().on(requestRoute, ok(`{"id":41,"status":"pending"}`))
	items := []TestEdit{{Path: "a_test.go", Kind: "modified", Fingerprint: print1("new"), Previous: print1("old")}, {Path: "b_test.go", Kind: "deleted", Previous: print1("old")}, {Path: "c_test.go", Kind: "added", Fingerprint: print1("new")}}
	inBubble(t, f, func(t *testing.T, c *Client) {
		if id, err := c.OpenTestRequest(context.Background(), repo, items, "why <é>"); err != nil || id != 41 {
			t.Fatalf("id %d, error %v", id, err)
		}
	})
	call := f.calls[requestRoute][0]
	if call.method != "POST" || call.uri != requestRoute || call.token != testToken || call.contentType != "application/json" || call.accept != "application/json" {
		t.Fatalf("call = %+v", call)
	}
	got, want := decode([]byte(call.body)), decode([]byte(`{"repository":"ForkHorizon/Example","reason":"why <é>","items":[
		{"path":"a_test.go","kind":"modified","fingerprint":"new","previous":"old"},
		{"path":"b_test.go","kind":"deleted","fingerprint":null,"previous":"old"},
		{"path":"c_test.go","kind":"added","fingerprint":"new","previous":null}]}`))
	if want == nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("body = %s", call.body)
	}
}

func TestOpenTestRequestIsSentOnce(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		reply answer
		kind  Kind
		text  string
	}{
		"restarting":  {answer{status: 503}, Unavailable, "the server refused the request (503)"},
		"too many":    {answer{status: 429}, Unavailable, "the server refused the request (429)"},
		"not found":   {answer{status: 404}, Unavailable, "the server refused the request (404)"},
		"breaks":      {answer{}, Unavailable, "cannot reach the CI Scope server: "},
		"no number":   {ok(`{"status":"pending"}`), Failed, "invalid reply for " + requestRoute},
		"not integer": {ok(`{"id":1.5}`), Failed, "invalid reply for " + requestRoute},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFake().on(requestRoute, test.reply)
			inBubble(t, f, func(t *testing.T, c *Client) {
				_, err := c.OpenTestRequest(context.Background(), repo, []TestEdit{{Path: "a", Kind: "added"}}, "why")
				wantError(t, err, test.kind, test.text)
			})
			if f.count(requestRoute) != 1 {
				t.Fatalf("sent %d times", f.count(requestRoute))
			}
		})
	}
}

func TestTheOtherRequestsStopWithTheRun(t *testing.T) {
	t.Parallel()
	slow := answer{status: 200, delay: time.Hour}
	inBubble(t, newFake().on(statusRoute, slow).on(requestRoute, slow), func(t *testing.T, c *Client) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		start := time.Now()
		_, err := c.RequestStatus(ctx, repo, "")
		wantError(t, err, Failed, "stopped while waiting for the CI Scope server")
		_, err = c.OpenTestRequest(ctx, repo, nil, "why")
		wantError(t, err, Failed, "stopped while waiting for the CI Scope server")
		wantElapsed(t, start, time.Second)
	})
}

func TestAStopInTheMiddleOfAReplyIsAStop(t *testing.T) {
	t.Parallel()
	for _, status := range []int{200, 404} {
		stalled := answer{status: status, body: `{"error":"x"}`, cut: true, stall: true}
		inBubble(t, newFake().on(statusRoute, stalled), func(t *testing.T, c *Client) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(time.Second, cancel)
			_, err := c.RequestStatus(ctx, repo, "")
			wantError(t, err, Failed, "stopped while waiting for the CI Scope server")
			_, err = c.OpenTestRequest(ctx, repo, nil, "why")
			wantError(t, err, Failed, "stopped while waiting for the CI Scope server")
		})
	}
}

func TestAGarbledBodyIsNoReasonToSkip(t *testing.T) {
	t.Parallel()
	inBubble(t, newFake(), func(t *testing.T, c *Client) {
		c.http.Transport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
			here, there := net.Pipe()
			go func() {
				defer func() { _ = there.Close() }()
				if _, err := http.ReadRequest(bufio.NewReader(there)); err == nil {
					_, _ = io.WriteString(there, "HTTP/1.1 200 OK\r\ntransfer-encoding: chunked\r\n\r\nzz\r\n")
				}
			}()
			return here, nil
		}}
		start := time.Now()
		_, err := c.RequestStatus(context.Background(), repo, "")
		wantError(t, err, Failed, "invalid reply for "+statusRoute)
		wantElapsed(t, start, 7*time.Second)
	})
}

func TestOnlyTheStartOfAHugeReplyIsRead(t *testing.T) {
	t.Parallel()
	const list, missing = `{"requests":[]}`, `{"error":"baseline_not_found"}`
	f := newFake().on(statusRoute,
		ok(strings.Repeat(" ", 2_000_000-len(list))+list), ok(strings.Repeat(" ", 2_000_000)+list),
		answer{status: 404, body: strings.Repeat(" ", 10_000-len(missing)) + missing}, answer{status: 404, body: strings.Repeat(" ", 10_000) + missing})
	inBubble(t, f, func(t *testing.T, c *Client) {
		if _, err := c.RequestStatus(context.Background(), repo, ""); err != nil {
			t.Fatal(err)
		}
		for _, want := range []Error{{Kind: Failed, Message: "invalid reply"}, {Kind: NotRegistered, Message: noBaseline}, {Kind: NotRegistered, Message: notRegistered}} {
			_, err := c.RequestStatus(context.Background(), repo, "")
			wantError(t, err, want.Kind, want.Message)
		}
	})
}

func TestNoTokenInAConnectionError(t *testing.T) {
	t.Parallel()
	const device = "agent-token-of-this-device"
	c := newClient(core.Settings{URL: "http://localhost/" + testToken, ReadToken: testToken}, []string{device})
	c.http.Transport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("proxy said: x-ci-scope-config-token " + testToken + " or " + device)
	}}
	_, err := c.OpenTestRequest(context.Background(), repo, nil, "why")
	wantError(t, err, Unavailable, "cannot reach the CI Scope server: proxy said")
	if text := err.Error(); strings.Contains(text, device) || strings.Contains(text, "localhost") {
		t.Fatalf("error text = %q", text)
	}
}

func TestTheClientAsksPlainHTTP1AndKnowsProxies(t *testing.T) {
	t.Parallel()
	var proto, encoding atomic.Value
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proto.Store(r.Proto)
		encoding.Store(r.Header.Get("accept-encoding"))
		_, _ = w.Write([]byte(`{"requests":[]}`))
	}))
	ts.EnableHTTP2 = true
	ts.StartTLS()
	defer ts.Close()
	c := newClient(core.Settings{URL: ts.URL, ReadToken: testToken}, nil)
	transport := c.http.Transport.(direct).Transport
	if transport.Proxy == nil {
		t.Error("the client ignores HTTPS_PROXY")
	}
	transport.TLSClientConfig = &tls.Config{RootCAs: ts.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}
	transport.ForceAttemptHTTP2 = true // a TLSClientConfig alone turns HTTP/2 off, which would hide a missing guard
	if _, err := c.RequestStatus(context.Background(), repo, ""); err != nil {
		t.Fatal(err)
	}
	if proto.Load() != "HTTP/1.1" {
		t.Fatalf("asked over %v", proto.Load())
	}
	if encoding.Load() != "" {
		t.Fatalf("asked for %v, which adds ways for a reply to break", encoding.Load())
	}
}
