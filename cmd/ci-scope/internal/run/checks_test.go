// Whole runs of `ci-scope check` against a server and a project of their own.
package run

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

const failed = "CI Scope: FAILED — "

var fast = []string{"protected-files", "code-linter", "forbidden-constructs", "duplicate-blocks", "file-roles"}

// ids are the checks of a --json answer.
func ids(t *testing.T, stdout string) (found []string) {
	t.Helper()
	_, line, _ := strings.Cut(stdout, "\n")
	var answer struct {
		Results       []result.Result
		ConfigVersion int
	}
	if err := json.Unmarshal([]byte(line), &answer); err != nil || answer.ConfigVersion != 7 {
		t.Fatalf("%q: config version %d, error %v", stdout, answer.ConfigVersion, err)
	}
	for _, item := range answer.Results {
		found = append(found, item.ID)
	}
	return found
}

func TestTheTierDecidesTheChecks(t *testing.T) {
	w := newWorld(t)
	for tier, want := range map[string][]string{"commit": fast, "push": append(slices.Clone(fast), "project-tests")} {
		code, stdout, stderr := w.check("--tier", tier, "--json")
		if got := ids(t, stdout); code != 0 || stderr != "" || !slices.Equal(got, want) {
			t.Errorf("%s: exit %d, checks %q, stderr %q", tier, code, got, stderr)
		}
	}
	w.want(0, "CI Scope: PASSED — 5 of 5 checks passed\n", "", "--tier", "commit")
}

// Python runs every check of the tier in the hook too; task 031 changes that.
func TestAFailingFastCheckStopsNoOtherWithAndWithoutTheHook(t *testing.T) {
	w := newWorld(t)
	w.lanes("echo ran >> $W/tests.log", true)
	w.gate("code-linter", "echo broken; exit 1")
	w.goGate("file-roles", func(gate.Input) result.Result {
		time.Sleep(200 * time.Millisecond)
		return result.Result{ID: "file-roles", Status: result.Failed, Detail: "last"}
	})
	for _, args := range [][]string{{"--hook"}, {"--event", "pull_request", "--base", "HEAD", "--head", "HEAD"}, nil} {
		w.remove("tests.log")
		code, stdout, _ := w.check(append(args, "--json")...)
		if got := ids(t, stdout); code != 1 || !slices.Equal(got, append(slices.Clone(fast), "project-tests")) {
			t.Errorf("%q: exit %d, checks %q", args, code, got)
		}
		if want := failed + "code-linter: broken; file-roles: last\n"; !strings.HasPrefix(stdout, want) || w.log("tests.log") != "ran\n" {
			t.Errorf("%q: %q, tests %q", args, stdout, w.log("tests.log"))
		}
	}
}

func TestTheRequestsAndGitWorkOverlap(t *testing.T) {
	w := newWorld(t)
	// git ls-files ends only after merge-base began and the three requests came, which are answered only after it began.
	w.slowGit(`case "$*" in *merge-base*) touch "$W/base";; *ls-files*) touch "$W/listing"; n=0; while [ ! -e "$W/asked" ] || [ ! -e "$W/base" ]; do n=$((n+1)); [ $n -gt 400 ] && exit 9; sleep 0.05; done;; esac`)
	usual := &world{t: t, config: w.config}
	for _, route := range []string{configRoute, baselineRoute, approvedRoute} {
		w.answers[route] = func(reply http.ResponseWriter) {
			w.until("git lists the files", func() bool { return w.exists("listing") })
			w.until("the three requests", w.allAsked)
			if err := os.WriteFile(filepath.Join(w.folder, "asked"), nil, 0o600); err != nil {
				t.Error(err)
			}
			request, _ := http.NewRequest(http.MethodGet, route, nil)
			usual.ServeHTTP(reply, request)
		}
	}
	w.want(0, "CI Scope: PASSED — 5 of 5 checks passed\n", "", "--tier", "commit")
	if calls := strings.Count(w.log("git.log"), "ls-files"); calls != 1 {
		t.Errorf("git listed the files %d times", calls)
	}
}

func TestTheRepositoryComesFromTheOriginOrTheFlag(t *testing.T) {
	w := newWorld(t)
	w.check("--tier", "commit", "--config-version", "3")
	w.git("remote", "remove", "origin")
	w.check("--tier", "commit", "--repository", "Other/Name")
	got := w.requests()
	slices.Sort(got)
	want := []string{
		approvedRoute + "?repository=ForkHorizon/Example", approvedRoute + "?repository=Other/Name",
		baselineRoute + "?repository=ForkHorizon/Example", baselineRoute + "?repository=Other/Name",
		configRoute + "?repository=ForkHorizon/Example&version=3", configRoute + "?repository=Other/Name",
	}
	if !slices.Equal(got, want) {
		t.Errorf("asked %q, want %q", got, want)
	}
	const unknown = "cannot tell the GitHub repository from the origin remote"
	w.want(2, failed+unknown+"\n", "")
	w.want(0, "", "", "--hook")
}

func TestTheBaseOfTheChanges(t *testing.T) {
	w := newWorld(t)
	var in, later gate.Input
	w.goGate("file-roles", func(got gate.Input) result.Result {
		later = got
		return result.Result{ID: "file-roles", Status: result.Passed}
	})
	w.gates[0] = fakeGate{"protected-files", func(got gate.Input) result.Result {
		in = got
		return result.Result{ID: "protected-files", Status: result.Passed}
	}}
	sees := func(base, head, mode, event string, args ...string) {
		t.Helper()
		w.remove("python.log")
		if code, stdout, _ := w.check(append(args, "--tier", "commit")...); code != 0 {
			t.Fatalf("%q: %s", args, stdout)
		}
		if in.Base != base || in.Head != head || in.Mode != mode || in.Event != event {
			t.Errorf("%q: base %s, head %s, mode %s, event %s", args, in.Base, in.Head, in.Mode, in.Event)
		}
		if later.Base != base || later.Head != head || later.Mode != mode || later.Event != event {
			t.Errorf("%q: a check of the tier got base %s, head %s, mode %s, event %s", args, later.Base, later.Head, later.Mode, later.Event)
		}
	}
	sees("HEAD", "HEAD", "worktree", "local") // no origin/main
	first := w.git("rev-parse", "HEAD")
	w.git("update-ref", "refs/remotes/origin/main", first)
	w.git("commit", "-q", "--allow-empty", "-m", "second")
	sees(first, "HEAD", "worktree", "local", "--base", "ignored", "--hook")
	if !in.Hook {
		t.Error("the gate does not know that it runs in the hook")
	}
	sees("b1", "h1", "committed", "pull_request", "--event", "pull_request", "--base", "b1", "--head", "h1")
	if linter := "--mode changed --base b1 --head h1"; !strings.Contains(w.log("python.log"), linter) {
		t.Errorf("no %q in\n%s", linter, w.log("python.log"))
	}
	text := func(files []gate.File) (all []string) {
		for _, file := range files {
			all = append(all, file.Path+" "+*file.Fingerprint)
		}
		return all
	}
	got := [][]string{in.Files, text(in.Baseline), text(in.Approved), text(in.ApprovedTests), {in.Root}}
	if want := [][]string{{"a b.txt"}, {"Cargo.toml f1"}, {"a f2"}, {"x_test.go f3"}, {w.root}}; !reflect.DeepEqual(got, want) || in.Config["version"] != json.Number("7") {
		t.Errorf("the gate got %q, want %q", got, want)
	}
}

func TestTheRootIsTheTopFolderOfTheRepository(t *testing.T) {
	w := newWorld(t)
	w.write("sub/x.txt", "")
	w.lanes("pwd -P > $W/where", false)
	top := w.root
	w.root += "/sub"
	w.want(0, "CI Scope: PASSED — 2 of 2 checks passed\n", "")
	if w.log("where") != top+"\n" {
		t.Errorf("the tests ran in %q", w.log("where"))
	}
}

func TestTheGatesShareTheOneFileList(t *testing.T) {
	w := newWorld(t)
	w.write("new.txt", "")
	w.slowGit("")
	var projects []*gitfiles.Project
	for _, id := range []string{"protected-files", "file-roles"} {
		w.goGate(id, func(in gate.Input) result.Result {
			projects = append(projects, in.Project) // the first one ends before any other check starts
			files, err := in.Project.Files()
			want := []gitfiles.File{{Name: "a b.txt", Disk: "a b.txt"}, {Name: "new.txt", Disk: "new.txt"}}
			if err != nil || !slices.Equal(files, want) || !slices.Equal(in.Files, []string{"new.txt", "a b.txt"}) {
				t.Errorf("%s: %q, %q and error %v", id, in.Files, files, err)
			}
			return result.Result{ID: id, Status: result.Passed}
		})
	}
	w.want(0, "CI Scope: PASSED — 5 of 5 checks passed\n", "", "--tier", "commit")
	if len(projects) != 2 || projects[0] != projects[1] {
		t.Errorf("the gates have the projects %v", projects)
	}
	if calls := strings.Count(w.log("git.log"), "ls-files"); calls != 1 {
		t.Errorf("git listed the files %d times", calls)
	}
	if strings.Contains(w.log("python.log"), "--files") {
		t.Errorf("a command got the list as a file:\n%s", w.log("python.log"))
	}
}

func TestSkippedAndProtectedChecksBlockOnlyOutsideTheHook(t *testing.T) {
	w := newWorld(t)
	w.lanes("", false)
	w.config["lanes"].(map[string]any)["language"] = map[string]any{"enabled": true, "adapters": []any{"go"}}
	const goSkipped = failed + "go-quality: go-quality skipped: no go.mod in the project\n"
	w.want(1, goSkipped, "")
	w.want(0, goSkipped, "", "--hook")
	w.gates[0] = fakeGate{"protected-files", func(gate.Input) result.Result {
		return result.Result{ID: "protected-files", Status: result.Failed, Detail: "modified Cargo.toml"}
	}}
	for code, args := range [][]string{{"--hook"}, nil} {
		got, stdout, _ := w.check(append(args, "--tier", "commit")...)
		if got != code || !strings.HasPrefix(stdout, failed+"protected-files: modified Cargo.toml | Protected files need") {
			t.Errorf("%q: exit %d, %q", args, got, stdout)
		}
	}
}

func TestTheProtectedFilesAreReadBeforeAnyCommandStarts(t *testing.T) {
	w := newWorld(t)
	w.lanes("touch $W/started", true)
	w.gates[0] = fakeGate{"protected-files", func(gate.Input) result.Result {
		if w.exists("started") || w.exists("python.log") {
			t.Error("a command already runs: it could put a changed file back")
		}
		return result.Result{ID: "protected-files", Status: result.Passed}
	}}
	w.want(0, "CI Scope: PASSED — 6 of 6 checks passed\n", "")
}

func TestThePlanIsTheListOfTheResults(t *testing.T) {
	w := newWorld(t)
	w.write(".github/workflows/ci.yml", "")
	_, stdout, _ := w.check("--json")
	events := strings.Split(strings.TrimSpace(w.sent.text.String()), "\n")
	plan, _ := json.Marshal(map[string]any{"plan": ids(t, stdout)})
	want := []string{"@@activity " + string(plan), `@@activity {"check":"protected-files","state":"passed"}`, `@@activity {"check":"legacy-gates","state":"failed"}`}
	if !slices.Equal(events[:3], want) {
		t.Errorf("events %q, want %q", events[:3], want)
	}
	for _, id := range ids(t, stdout)[2:] {
		if !slices.Contains(events[3:], `@@activity {"check":"`+id+`","state":"passed"}`) {
			t.Errorf("no end of %s in %q", id, events)
		}
	}
}
