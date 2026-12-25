// The three reads of a run: at once, and which error is reported.
package server

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
)

const (
	notRegistered = "this repository is not registered with CI Scope"
	noBaseline    = "this repository is registered with CI Scope but has no protected-files baseline yet: the owner saves one on the website (Projects, then the repository)"
)

// seen is one request as the fake server got it.
type seen struct{ method, uri, token, accept, contentType, body string }

func print1(text string) *string { return &text }

func TestTheThreeRequestsLeaveAtOnce(t *testing.T) {
	t.Parallel()
	f := newFake()
	for route, answers := range f.routes {
		answers[0].delay = 300 * time.Millisecond
		f.on(route, answers...)
	}
	inBubble(t, f, func(t *testing.T, c *Client) {
		start := time.Now()
		run, err := c.FetchRun(context.Background(), repo, 0)
		if err != nil {
			t.Fatal(err)
		}
		if took := time.Since(start); took >= 450*time.Millisecond {
			t.Fatalf("took %s: the requests went one after another", took)
		}
		if run.Config["version"] != json.Number("1") {
			t.Fatalf("version = %#v, want the number as written", run.Config["version"])
		}
		run.Config = nil
		want := Run{
			Baseline:      []gate.File{{Path: "Cargo.toml", Fingerprint: print1("f1")}},
			Approved:      []gate.File{{Path: "a", Fingerprint: print1("f2")}, {Path: "a"}},
			ApprovedTests: []gate.File{{Path: "x_test.go", Fingerprint: print1("f3")}},
		}
		if !reflect.DeepEqual(run, want) {
			t.Fatalf("run = %+v, want %+v", run, want)
		}
	})
	for _, route := range []string{configRoute, baselineRoute, approvedRoute} {
		want := []seen{{"GET", route + "?repository=" + repo, testToken, "application/json", "", ""}}
		if !reflect.DeepEqual(f.calls[route], want) {
			t.Errorf("%s got %+v, want %+v", route, f.calls[route], want)
		}
	}
}

func TestOnlyTheConfigIsPinnedToAVersionAndTheRepositoryIsEscaped(t *testing.T) {
	t.Parallel()
	f := newFake()
	inBubble(t, f, func(t *testing.T, c *Client) {
		if _, err := c.FetchRun(context.Background(), "o/a b&version=9+é~", 7); err != nil {
			t.Fatal(err)
		}
	})
	const query = "?repository=o/a%20b%26version%3D9%2B%C3%A9~"
	for route, uri := range map[string]string{configRoute: query + "&version=7", baselineRoute: query, approvedRoute: query} {
		if got := f.calls[route][0].uri; got != route+uri {
			t.Errorf("asked %s, want %s", got, route+uri)
		}
	}
}

func TestTheConfigErrorIsReportedBeforeTheBaselineError(t *testing.T) {
	t.Parallel()
	missing := answer{status: 404, body: `{"error":"project_config_not_found"}`}
	noFiles := answer{status: 404, body: `{"error":"baseline_not_found"}`}
	tampered := ok(`{"config":{"version":2},"digest":"` + serverDigest + `"}`)
	good := newFake().routes[configRoute][0]
	for name, test := range map[string]struct {
		config, baseline answer
		kind             Kind
		text             string
	}{
		"config missing, baseline down":  {missing, answer{status: 503}, NotRegistered, notRegistered},
		"config down, baseline missing":  {answer{status: 503}, noFiles, Unavailable, "(503)"},
		"config tampered, baseline down": {tampered, answer{status: 500}, Failed, "the config digest does not match; refusing to use it"},
		"baseline missing":               {good, noFiles, NotRegistered, noBaseline},
		"baseline refused":               {good, answer{status: 500}, Unavailable, "(500)"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFake().on(configRoute, test.config).on(baselineRoute, test.baseline)
			inBubble(t, f, func(t *testing.T, c *Client) {
				run, err := c.FetchRun(context.Background(), repo, 0)
				wantError(t, err, test.kind, test.text)
				if !reflect.DeepEqual(run, Run{}) {
					t.Fatalf("a failed read left data: %+v", run)
				}
			})
		})
	}
}

func TestApprovedTestEditsNeverFailTheRun(t *testing.T) {
	t.Parallel()
	for name, reply := range map[string]answer{
		"refused":         {status: 401},
		"not found":       {status: 404},
		"down":            {status: 503},
		"breaks":          {},
		"no answer":       {status: 200, delay: time.Hour},
		"not JSON":        ok("<html>"),
		"no list":         ok(`{}`),
		"null":            ok(`{"approved":null}`),
		"one item broken": ok(`{"approved":[{"path":"a","fingerprint":"f"},{"path":"b"}]}`),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inBubble(t, newFake().on(approvedRoute, reply), func(t *testing.T, c *Client) {
				run, err := c.FetchRun(context.Background(), repo, 0)
				if err != nil || len(run.ApprovedTests) != 0 || len(run.Baseline) != 1 {
					t.Fatalf("run = %+v, error %v", run, err)
				}
			})
		})
	}
}

func TestABrokenReplyIsRefusedNotUsed(t *testing.T) {
	t.Parallel()
	good := newFake()
	config, baseline := good.routes[configRoute][0].body, good.routes[baselineRoute][0].body
	const badConfig, badBaseline = "invalid reply for " + configRoute, "invalid reply for " + baselineRoute
	for name, test := range map[string]struct{ config, baseline, text string }{
		"config not JSON":           {"<html>", baseline, badConfig},
		"config empty":              {"", baseline, badConfig},
		"config is a list":          {"[]", baseline, badConfig},
		"config missing":            {`{"digest":"x"}`, baseline, badConfig},
		"text after the config":     {config + "{}", baseline, badConfig},
		"page after the config":     {config + "<html>", baseline, badConfig},
		"config with broken UTF-8":  {`{"config":{"a":"` + "\xff" + `"}}`, baseline, badConfig},
		"digest missing":            {`{"config":{}}`, baseline, "the config digest does not match"},
		"another letter case":       {`{"Config":{},"digest":"x"}`, baseline, badConfig},
		"no baseline":               {config, `{"approved":[]}`, badBaseline},
		"files not a list":          {config, `{"baseline":{"files":{}}}`, badBaseline},
		"file without path":         {config, `{"baseline":{"files":[{"fingerprint":"f"}]}}`, badBaseline},
		"file without fingerprint":  {config, `{"baseline":{"files":[{"path":"a"}]}}`, badBaseline},
		"fingerprint is a number":   {config, `{"baseline":{"files":[{"path":"a","fingerprint":1}]}}`, badBaseline},
		"approvals are not a list":  {config, `{"baseline":{"files":[]},"approved":null}`, badBaseline},
		"approval is not an object": {config, `{"baseline":{"files":[]},"approved":["a"]}`, badBaseline},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFake().on(configRoute, ok(test.config)).on(baselineRoute, ok(test.baseline))
			inBubble(t, f, func(t *testing.T, c *Client) {
				_, err := c.FetchRun(context.Background(), repo, 0)
				wantError(t, err, Failed, test.text)
			})
			if f.count(configRoute) != 1 || f.count(baselineRoute) != 1 {
				t.Fatal("a broken reply was asked for again")
			}
		})
	}
}

func TestABaselineWithoutApprovalsIsValid(t *testing.T) {
	t.Parallel()
	f := newFake().on(baselineRoute, ok(`{"baseline":{"files":[]}}`))
	inBubble(t, f, func(t *testing.T, c *Client) {
		if run, err := c.FetchRun(context.Background(), repo, 0); err != nil || len(run.Approved) != 0 {
			t.Fatalf("run = %+v, error %v", run, err)
		}
	})
}

func TestAStoppedRunIsAnErrorNotAnUnavailableServer(t *testing.T) {
	t.Parallel()
	for name, f := range map[string]*fake{
		"during a request":       newFake().on(configRoute, answer{status: 200, delay: time.Hour}),
		"during a retry's delay": newFake().on(configRoute, answer{status: 503}),
		"only approvals left":    newFake().on(approvedRoute, answer{status: 200, delay: time.Hour}),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inBubble(t, f, func(t *testing.T, c *Client) {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				start := time.Now()
				_, err := c.FetchRun(ctx, repo, 0)
				wantError(t, err, Failed, "stopped while waiting for the CI Scope server")
				wantElapsed(t, start, time.Second)
			})
		})
	}
}
