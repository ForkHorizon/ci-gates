// Runs a test against the fake server inside a synctest bubble, so the clock is fake too.
package server

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

// memory is a listener without sockets: a real one would stop the bubble's clock.
type memory struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (m *memory) Accept() (net.Conn, error) {
	select {
	case conn := <-m.conns:
		return conn, nil
	case <-m.done:
		return nil, net.ErrClosed
	}
}
func (m *memory) Close() error   { m.once.Do(func() { close(m.done) }); return nil }
func (m *memory) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1} }

func (m *memory) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	here, there := net.Pipe()
	select {
	case m.conns <- there:
		return here, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// inBubble runs a test against f with a fake clock: time passes only while everything waits.
func inBubble(t *testing.T, f *fake, test func(t *testing.T, c *Client)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		listener := &memory{conns: make(chan net.Conn), done: make(chan struct{})}
		ts := httptest.NewUnstartedServer(f)
		_ = ts.Listener.Close()
		ts.Listener = listener
		ts.Start()
		defer ts.Close()
		c := newClient(core.Settings{URL: "http://localhost", ReadToken: testToken}, nil)
		transport := &http.Transport{DialContext: listener.dial}
		defer transport.CloseIdleConnections()
		c.http.Transport = direct{transport}
		test(t, c)
	})
}
