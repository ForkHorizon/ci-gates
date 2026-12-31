// Tests through the whole program that only the folder which the caller named is ever cleaned: canaries lie everywhere else.
package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
)

// disposableWorld has a project with a folder "job" in it and a clone beside it, each with an ignored file of its owner, and
// a test that passes the second time.
func disposableWorld(t *testing.T) (w *world, canaries []string) {
	t.Helper()
	w = newWorld(t)
	newCache(t)
	t.Setenv(command.Disposable, "1")
	w.lanes(flaky, false)
	tests := w.config["lanes"].(map[string]any)["tests"].(map[string]any)
	tests["steps"] = []any{map[string]any{"name": "unit", "runner": "go", "command": flaky}}
	w.write(".gitignore", ".env\n")
	w.write("job/file", "x")
	w.git("add", ".")
	w.git("commit", "-qm", "second")
	w.git("clone", "-q", w.root, w.folder+"/decoy")
	for _, path := range []string{w.root + "/.env", w.root + "/job/.env", w.folder + "/decoy/.env"} {
		if err := os.WriteFile(path, []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		canaries = append(canaries, path)
	}
	return w, canaries
}

func TestOnlyTheNamedCheckoutIsCleaned(t *testing.T) {
	const notWhole = "no rerun: the folder is not a full clone"
	for name, row := range map[string]struct {
		root string // in the project
		set  func(w *world)
		want string // "": it passes, and the canary of the project is gone
	}{
		"the project": {"", func(*world) {}, ""},
		"no .git":     {"job", func(*world) {}, notWhole},
		"a broken clone": {"job", func(w *world) {
			if err := os.Mkdir(w.root+"/job/.git", 0o700); err != nil {
				w.t.Fatal(err)
			}
		}, notWhole},
		"another work tree": {"", func(w *world) { w.t.Setenv("GIT_WORK_TREE", w.folder+"/decoy") }, "no rerun: the commands run in another folder than the one that was named"},
		"another repository": {"", func(w *world) {
			w.t.Setenv("GIT_WORK_TREE", w.folder+"/decoy")
			w.t.Setenv("GIT_DIR", w.folder+"/decoy/.git")
		}, "no rerun: the commands run in another folder than the one that was named"},
		"another git folder": {"", func(w *world) { w.t.Setenv("GIT_DIR", w.folder+"/decoy/.git") }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w, canaries := disposableWorld(t)
			head := w.git("rev-parse", "HEAD")
			row.set(w)
			code, stdout, _ := w.under([]float64{4, 107, 41}, append(pullRequest("--head", head), "--root", filepath.Join(w.root, row.root))...)
			if row.want == "" {
				if code != 0 || !strings.Contains(stdout, "1 unstable under load") {
					t.Errorf("%s: exit %d, %s", name, code, stdout)
				}
				if _, err := os.Stat(canaries[0]); err == nil {
					t.Errorf("%s: the checkout was not cleaned", name)
				}
				canaries = canaries[2:]
			} else if code != 1 || !strings.Contains(stdout, row.want) {
				t.Errorf("%s: exit %d, %s", name, code, stdout)
			}
			for _, path := range canaries {
				if text, err := os.ReadFile(path); err != nil || string(text) != "mine" {
					t.Errorf("%s: %q, %v", name, text, err)
				}
			}
		})
	}
}

func TestWithoutTheVariableOrAtAnotherCommitNothingIsCleaned(t *testing.T) {
	for name, want := range map[string]string{"another commit": "no rerun: the checkout is not at --head", "not declared": "FAILED"} {
		w, canaries := disposableWorld(t)
		head := w.git("rev-parse", "HEAD~1")
		if name == "not declared" {
			head = w.git("rev-parse", "HEAD")
			t.Setenv(command.Disposable, "true")
		}
		code, stdout, _ := w.under([]float64{4, 107, 41}, pullRequest("--head", head)...)
		if code != 1 || !strings.Contains(stdout, want) || name == "not declared" && strings.Contains(stdout, "rerun") {
			t.Errorf("%s: exit %d, %s", name, code, stdout)
		}
		for _, path := range canaries {
			if _, err := os.Stat(path); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
}

// TestPackagesKeptFromAnEarlierRunComeBack: the first run finds node_modules, so web-quality plans no install; the clean
// deletes the folder, and the second plan has the install, as in a fresh clone.
func TestPackagesKeptFromAnEarlierRunComeBack(t *testing.T) {
	for name, row := range map[string]struct {
		install string
		code    int
		want    string
	}{
		"installed again":  {"mkdir -p node_modules/typescript/bin && touch node_modules/typescript/bin/tsc", 0, "CI Scope: PASSED (1 unstable under load; "},
		"no registry then": {"echo no registry; exit 1", 1, "--- FAIL: TestB (0s); no rerun: web-quality:1, run again after the clean, failed"},
	} {
		w, _ := disposableWorld(t)
		cache := newCache(t)
		w.program("npm", `echo "npm $*" >> "$W/web.log"; `+row.install)
		w.program("node", `echo "node" >> "$W/web.log"; [ -f "$1" ]`)
		lanes := w.config["lanes"].(map[string]any)
		lanes["language"] = map[string]any{"enabled": true, "adapters": []any{"web"}}
		lanes["tests"].(map[string]any)["steps"] = []any{map[string]any{"name": "unit", "runner": "go",
			"command": "[ -d node_modules ] || { echo 'Cannot find package'; exit 1; }; " + flaky}}
		w.write(".gitignore", ".env\nnode_modules/\n")
		w.write("package.json", "{}")
		w.write("package-lock.json", "{}")
		w.git("add", ".")
		w.git("commit", "-qm", "web")
		w.write("node_modules/typescript/bin/tsc", "kept")
		code, stdout, stderr := w.under([]float64{4, 107, 41}, pullRequest("--head", w.git("rev-parse", "HEAD"))...)
		if code != row.code || !strings.Contains(stdout, row.want) {
			t.Errorf("%s: exit %d, %s%s", name, code, stdout, stderr)
		}
		if got, want := w.log("web.log"), "node\nnpm ci --ignore-scripts\nnode\n"; row.code == 0 && got != want {
			t.Errorf("%s: ran %q", name, got)
		}
		_, files := keptIn(t, cache)
		if _, text := only(t, files); !strings.Contains(text, "== web-quality:1 rerun exit ") || row.code == 1 && !strings.Contains(text, "no registry") {
			t.Errorf("%s: kept %q", name, text)
		}
	}
}
