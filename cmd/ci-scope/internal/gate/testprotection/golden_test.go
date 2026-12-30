// The gate on small git repositories. testdata/states.json has what the Python run path of commit 4304aa6, the last with
// test-protection in Python, gave for the same ones: the items, and the body of the request it sent.
package testprotection

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/server"
)

// state is a change set: Base and First are committed, then the disk is changed to Then, then the git commands run.
type state struct {
	Name                    string
	First, Then             map[string]*string // nil: the file is deleted
	Committed               map[string]*string // between them, in a commit of the branch: the base is behind HEAD
	Git                     [][]string
	Base                    string // instead of the commit before the change
	ApprovedTests, Approved []gate.File

	Local, PullRequest *result.Result // Local is without a reason for the owner
	Asked, Refused     *result.Result // with one: the server opened the request, or answered 500
	Body               string         // of the request
}

// golden is the change sets, and a repository for each, which keeps its state from one eachState to the next.
type golden struct {
	Base   map[string]*string
	Reason string
	States []state

	base  string // the repository that the others are copies of
	repos []string
}

func readGolden(t *testing.T, name string, into any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err == nil {
		err = json.Unmarshal(raw, into)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func readStates(t *testing.T) *golden {
	t.Helper()
	all := &golden{}
	readGolden(t, "states.json", all)
	if len(all.States) < 100 {
		t.Fatalf("%d change sets", len(all.States))
	}
	t.Setenv("XDG_CONFIG_HOME", os.DevNull) // the developer's git/ignore could hide a file
	base := repo{t, t.TempDir()}
	base.git("init", "-q", "-b", "main")
	base.put(all.Base)
	base.commit()
	base.git("branch", "base")
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	all.base = base.root
	for at := range all.States {
		all.repos = append(all.repos, filepath.Join(folder, strconv.Itoa(at)))
	}
	return all
}

// eachState runs a step for all change sets at the same time, once this function has told what to do for each.
func (all *golden) eachState(t *testing.T, name string, step func(t *testing.T, row state) func(r repo)) {
	t.Run(name, func(t *testing.T) {
		for at, row := range all.States {
			if check := step(t, row); check != nil {
				t.Run(row.Name, func(t *testing.T) {
					t.Parallel()
					check(repo{t, all.repos[at]})
				})
			}
		}
	})
}

// change brings a copy of the base repository to the state.
func (all *golden) change(r repo, row state) {
	r.Helper()
	if err := os.CopyFS(r.root, os.DirFS(all.base)); err != nil {
		r.Fatal(err)
	}
	if len(row.First) != 0 {
		r.put(row.First)
		r.commit()
		r.git("branch", "-f", "base")
	}
	if len(row.Committed) != 0 {
		r.put(row.Committed)
		r.commit()
	}
	r.put(row.Then)
	for _, command := range row.Git {
		r.git(command...)
	}
}

func (r repo) put(files map[string]*string) {
	r.Helper()
	for _, path := range slices.Sorted(maps.Keys(files)) {
		if files[path] == nil {
			r.remove(path)
		} else {
			r.write(path, *files[path])
		}
	}
}

func (r repo) wantItem(in gate.Input, want *result.Result) {
	r.Helper()
	if got := (Gate{}).Run(r.Context(), in); got != *want {
		r.Errorf("%s: %+v\nwant %+v", in.Event, got, *want)
	}
}

// local is what a run in the git hook tells the gate.
func (r repo) local(row state) gate.Input {
	return gate.Input{Root: r.root, Base: "base", Head: "HEAD", Mode: gate.Worktree, Event: gate.Local,
		ApprovedTests: row.ApprovedTests, Approved: row.Approved}
}

func TestEveryChangeSetGivesPythonsItem(t *testing.T) {
	all := readStates(t)
	all.eachState(t, "local", func(t *testing.T, row state) func(repo) {
		t.Setenv(reasonVariable, " \u00a0") // none, as Python strips it
		return func(r repo) {
			all.change(r, row)
			if row.Local != nil {
				r.wantItem(r.local(row), row.Local)
			}
		}
	})
	requests := 0
	all.eachState(t, "asked", func(t *testing.T, row state) func(repo) {
		if row.Body == "" {
			return nil
		}
		requests++
		t.Setenv(reasonVariable, all.Reason)
		return asksTheOwner(t, row)
	})
	if requests < 40 {
		t.Errorf("%d requests", requests)
	}
	all.eachState(t, "pull request", func(_ *testing.T, row state) func(repo) {
		return func(r repo) {
			r.commit()
			in := r.local(row)
			in.Mode, in.Event, in.Base = gate.Committed, gate.PullRequest, cmp.Or(row.Base, "base")
			r.wantItem(in, row.PullRequest)
		}
	})
}

// ownerServer answers every request with this status and gives its body. The client knows no other server.
func ownerServer(t *testing.T, status int) (*server.Client, chan string) {
	t.Helper()
	bodies := make(chan string, 9)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil || request.Method != http.MethodPost || request.RequestURI != "/api/ci/v2/changes/test-request" {
			t.Errorf("%s %s: %v", request.Method, request.RequestURI, err)
		}
		bodies <- string(body)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"id": 12}`)
	}))
	t.Cleanup(api.Close)
	t.Setenv("HOME", t.TempDir()) // the settings also read the device file, which is the owner's
	t.Setenv("CI_SCOPE_URL", strings.Replace(api.URL, "127.0.0.1", "localhost", 1))
	t.Setenv("CI_SCOPE_CONFIG_TOKEN", "read-token")
	client, err := server.Load()
	if err != nil {
		t.Fatal(err)
	}
	return client, bodies
}

// asksTheOwner sends the edits of one look to both servers. What the refusing one gives stands where the number stood.
func asksTheOwner(t *testing.T, row state) func(r repo) {
	opens, opened := ownerServer(t, http.StatusOK)
	refuses, refused := ownerServer(t, http.StatusInternalServerError)
	return func(r repo) {
		var refusal error
		in := r.local(row)
		in.OpenRequest = func(ctx context.Context, edits []gate.TestEdit, reason string) (int64, error) {
			_, refusal = refuses.OpenTestRequest(ctx, "ForkHorizon/Example", edits, reason)
			return opens.OpenTestRequest(ctx, "ForkHorizon/Example", edits, reason)
		}
		r.wantItem(in, row.Asked)
		for _, bodies := range []chan string{opened, refused} {
			if len(bodies) != 1 {
				r.Fatalf("%d requests", len(bodies))
			}
			if body := <-bodies; body != row.Body {
				r.Errorf("sent %s\nwant %s", body, row.Body)
			}
		}
		const number = "request #12: owner approves in the Inbox, then commit again"
		got := *row.Asked
		got.Detail = strings.Replace(got.Detail, number, fmt.Sprintf("could not ask the owner: %v", refusal), 1)
		if got != *row.Refused {
			r.Errorf("refused: %+v\nwant %+v", got, *row.Refused)
		}
	}
}
