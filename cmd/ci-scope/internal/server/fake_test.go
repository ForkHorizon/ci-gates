// A CI Scope server for tests: it answers from a script.
package server

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testToken = "read-token-never-shown"
	repo      = "ForkHorizon/Example"

	configRoute   = "/api/ci/v2/projects/config"
	baselineRoute = "/api/ci/v2/projects/baseline"
	approvedRoute = "/api/ci/v2/changes/test-approved"
	statusRoute   = "/api/ci/v2/changes/status"
	requestRoute  = "/api/ci/v2/changes/test-request"

	// Config and digest produced by CI-Scope-Web defaultProjectConfig + canonicalConfig.
	serverConfig = `{"schema":1,"repository":"ForkHorizon/Example","version":1,"observeOnly":false,"lanes":{"code-rules":{"enabled":true,"params":{"maxFileLines":600,"maxFunctionLines":80,"maxNestingDepth":4,"maxParameters":5,"ignore":[],"forbidSuppressions":true}},"agent-guard":{"enabled":true},"language":{"enabled":false,"adapters":[]},"tests":{"enabled":false,"command":""}},"protectedFiles":["Cargo.toml","**/Cargo.toml","clippy.toml","rustfmt.toml","deny.toml","rust-toolchain.toml","tsconfig.json",".eslintrc*","eslint.config.*","package.json","ruff.toml",".ruff.toml","pyproject.toml",".swiftlint.yml",".swift-format",".golangci.yml",".github/**"],"mergeGate":{"requireGreen":true,"deleteBranchAfterMerge":false},"updatedBy":"owner","updatedAt":1700000000000}`
	serverDigest = "b0dc9ff8f006aaa056eb86aa2bb4a887e14ed7864e6cf462933ef82fecc7110f"
)

// answer is one reply of a route; the last one of a list repeats.
type answer struct {
	status   int // 0: the connection breaks
	body     string
	delay    time.Duration
	location string
	cut      bool // the connection breaks after the body's first half
	stall    bool // with cut: silence instead, the connection stays open
}

func ok(body string) answer { return answer{status: 200, body: body} }

type fake struct {
	routes map[string][]answer
	mu     sync.Mutex
	calls  map[string][]seen
}

func newFake() *fake {
	return &fake{calls: map[string][]seen{}, routes: map[string][]answer{
		configRoute:   {ok(`{"config":` + serverConfig + `,"digest":"` + serverDigest + `"}`)},
		baselineRoute: {ok(`{"baseline":{"files":[{"path":"Cargo.toml","fingerprint":"f1"}]},"approved":[{"path":"a","fingerprint":"f2"},{"path":"a","fingerprint":null}]}`)},
		approvedRoute: {ok(`{"approved":[{"path":"x_test.go","fingerprint":"f3"}]}`)},
	}}
}

func (f *fake) on(route string, answers ...answer) *fake {
	f.routes[route] = answers
	return f
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	answers, turn := f.routes[r.URL.Path], len(f.calls[r.URL.Path])
	f.calls[r.URL.Path] = append(f.calls[r.URL.Path], seen{r.Method, r.RequestURI, r.Header.Get("x-ci-scope-config-token"), r.Header.Get("accept"), r.Header.Get("content-type"), string(body)})
	f.mu.Unlock()
	if len(answers) == 0 {
		w.WriteHeader(http.StatusTeapot)
		return
	}
	next := answers[min(turn, len(answers)-1)]
	select {
	case <-time.After(next.delay):
	case <-r.Context().Done():
		return
	}
	if next.status == 0 {
		panic(http.ErrAbortHandler)
	}
	if next.location != "" {
		w.Header().Set("location", next.location)
	}
	if next.cut {
		w.Header().Set("content-length", strconv.Itoa(len(next.body)))
		w.WriteHeader(next.status)
		_, _ = io.WriteString(w, next.body[:len(next.body)/2])
		_ = http.NewResponseController(w).Flush()
		if next.stall {
			<-r.Context().Done()
		}
		panic(http.ErrAbortHandler)
	}
	w.WriteHeader(next.status)
	_, _ = io.WriteString(w, next.body)
}

func (f *fake) count(route string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls[route])
}

func wantError(t *testing.T, err error, kind Kind, text string) {
	t.Helper()
	failure, isOurs := err.(*Error)
	if !isOurs || failure == nil {
		t.Fatalf("error = %#v, want an *Error with %q", err, text)
	}
	if failure.Kind != kind || !strings.Contains(failure.Message, text) {
		t.Fatalf("error = kind %d %q, want kind %d with %q", failure.Kind, failure.Message, kind, text)
	}
	if strings.Contains(failure.Message, testToken) {
		t.Fatalf("the token is in the error text: %q", failure.Message)
	}
}

func wantElapsed(t *testing.T, start time.Time, want time.Duration) {
	t.Helper()
	if got := time.Since(start); got != want {
		t.Fatalf("took %s of the clock, want %s", got, want)
	}
}
