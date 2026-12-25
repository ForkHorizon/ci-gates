// The retries of a run's reads: each request has its own, on a new connection.
package server

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetriesOfTheRequestsDoNotAddUp(t *testing.T) {
	t.Parallel()
	f := newFake()
	config, baseline := f.routes[configRoute][0], f.routes[baselineRoute][0]
	f.on(configRoute, answer{status: 503}, answer{status: 502}, config).on(baselineRoute, answer{status: 504}, baseline)
	inBubble(t, f, func(t *testing.T, c *Client) {
		start := time.Now()
		if _, err := c.FetchRun(context.Background(), repo, 0); err != nil {
			t.Fatal(err)
		}
		wantElapsed(t, start, 7*time.Second)
	})
	if f.count(configRoute) != 3 || f.count(baselineRoute) != 2 || f.count(approvedRoute) != 1 {
		t.Fatalf("calls: %v", f.calls)
	}
}

func TestAServerThatStaysDownFailsAfterTheSlowestRequest(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		down answer
		took time.Duration
		text string
	}{
		"restarting":         {answer{status: 503}, 7 * time.Second, "the server refused the request (503)"},
		"connection breaks":  {answer{}, 7 * time.Second, "cannot reach the CI Scope server: EOF"},
		"half a reply":       {answer{status: 200, body: `{"approved":[]}`, cut: true}, 7 * time.Second, "invalid reply for " + configRoute},
		"half, then silence": {answer{status: 200, body: `{"approved":[]}`, cut: true, stall: true}, 52 * time.Second, "cannot reach the CI Scope server: "},
		"no answer":          {answer{status: 200, delay: time.Hour}, 52 * time.Second, "cannot reach the CI Scope server: "}, // 15+2+15+5+15
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFake().on(configRoute, test.down).on(baselineRoute, test.down).on(approvedRoute, test.down)
			inBubble(t, f, func(t *testing.T, c *Client) {
				start := time.Now()
				_, err := c.FetchRun(context.Background(), repo, 0)
				kind := Unavailable
				if test.down.cut && !test.down.stall { // the server was reached: a git hook must not skip
					kind = Failed
				}
				wantError(t, err, kind, test.text)
				wantElapsed(t, start, test.took)
			})
			for _, route := range []string{configRoute, baselineRoute, approvedRoute} {
				if f.count(route) != 3 {
					t.Errorf("%s was asked %d times, want 3", route, f.count(route))
				}
			}
		})
	}
}

func TestARequestThatBreaksOnceIsAskedAgain(t *testing.T) {
	t.Parallel()
	for name, broken := range map[string]answer{"before the reply": {}, "in the middle of the reply": {status: 200, body: newFake().routes[configRoute][0].body, cut: true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			breaksOnce(t, broken)
		})
	}
}

func breaksOnce(t *testing.T, broken answer) {
	f := newFake()
	f.on(configRoute, broken, f.routes[configRoute][0])
	// The others hold their connections meanwhile: on a used one Go's transport repeats a broken GET by itself.
	f.routes[baselineRoute][0].delay, f.routes[approvedRoute][0].delay = time.Second, time.Second
	inBubble(t, f, func(t *testing.T, c *Client) {
		start := time.Now()
		if _, err := c.FetchRun(context.Background(), repo, 0); err != nil {
			t.Fatal(err)
		}
		wantElapsed(t, start, 2*time.Second)
	})
}

func TestARetryAndTheOwnerRequestUseANewConnection(t *testing.T) {
	t.Parallel()
	f := newFake().on(requestRoute, ok(`{"id":1}`))
	f.on(configRoute, answer{status: 503, delay: time.Second}, f.routes[configRoute][0])
	f.routes[baselineRoute][0].delay, f.routes[approvedRoute][0].delay = time.Second, time.Second // so all three overlap
	inBubble(t, f, func(t *testing.T, c *Client) {
		var dials atomic.Int32
		transport := c.http.Transport.(direct).Transport
		dial := transport.DialContext
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			dials.Add(1)
			return dial(ctx, network, address)
		}
		if _, err := c.FetchRun(context.Background(), repo, 0); err != nil {
			t.Fatal(err)
		}
		if got := dials.Load(); got != 4 {
			t.Fatalf("%d connections, want one per request and one for the retry", got)
		}
		if _, err := c.OpenTestRequest(context.Background(), repo, nil, "why"); err != nil {
			t.Fatal(err)
		}
		if got := dials.Load(); got != 5 {
			t.Fatalf("%d connections, want a new one for the owner request", got)
		}
	})
}
