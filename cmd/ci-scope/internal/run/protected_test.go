// Whole runs with the real gate of the protected files.
package run

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/protectedfiles"
)

const guarded = "guard/ключ é\".sh"

// newProtected protects guard/** in a project that has one such file.
func newProtected(t *testing.T) *world {
	w := newWorld(t)
	t.Setenv("XDG_CONFIG_HOME", os.DevNull) // the developer's git/ignore could hide the file
	w.gates[0] = protectedfiles.Gate{}
	w.config["protectedFiles"] = []any{"guard/**"}
	w.write(guarded, "x\n")
	return w
}

// owner sets the content the owner saved and the one approved, "" for none.
func (w *world) owner(saved, approved string) {
	files := func(content string) string {
		if content == "" {
			return "[]"
		}
		listed, err := json.Marshal([]map[string]string{{"path": guarded, "fingerprint": protectedfiles.Fingerprint(guarded, content)}})
		if err != nil {
			w.t.Fatal(err)
		}
		return string(listed)
	}
	w.answers[baselineRoute] = func(reply http.ResponseWriter) {
		_, _ = fmt.Fprintf(reply, `{"baseline":{"files":%s},"approved":%s}`, files(saved), files(approved))
	}
}

func TestAProtectedFileFailsTheRunUntilTheOwnerApprovesIt(t *testing.T) {
	const hint = " | Protected files need the owner's approval: push the branch and open a PR, then approve it in the CI Scope Inbox.\n"
	const passed = "CI Scope: PASSED — 5 of 5 checks passed\n"
	w := newProtected(t)
	w.owner("x\n", "")
	w.want(0, passed, "", "--tier", "commit")
	w.owner("old\n", "")
	w.want(1, failed+"protected-files: modified "+guarded+hint, "", "--tier", "commit")
	w.want(0, failed+"protected-files: modified "+guarded+hint, "", "--tier", "commit", "--hook")
	w.owner("old\n", "x\n")
	w.want(0, passed, "", "--tier", "commit")
	w.owner("old\n", "other\n")
	w.want(1, failed+"protected-files: modified "+guarded+hint, "", "--tier", "commit")
	w.owner("", "")
	_, stdout, _ := w.check("--tier", "commit", "--json")
	if want := `{"results": [{"id": "protected-files", "status": "failed", "detail": "added guard/ключ é\".sh"}, `; !strings.Contains(stdout, want) {
		t.Errorf("no %s in %s", want, stdout)
	}
}

func TestNoCommitGoesThroughWhenGitOrTheDiskGivesNoAnswer(t *testing.T) {
	w := newProtected(t)
	w.owner("x\n", "")
	if err := os.Chmod(w.root+"/"+guarded, 0); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ := w.check("--tier", "commit", "--hook")
	if code != 2 || !strings.HasPrefix(stdout, failed+"the gate protected-files crashed: open ") || !strings.HasSuffix(stdout, "permission denied\n") {
		t.Errorf("exit %d, %q", code, stdout)
	}
	w.slowGit(`case "$*" in *ls-files*) echo "fatal: index file corrupt" >&2; exit 128;; esac`)
	w.want(2, failed+"cannot list the files of the repository: fatal: index file corrupt\n", "", "--tier", "commit", "--hook")
	if w.exists("python.log") {
		t.Errorf("a check ran: %s", w.log("python.log"))
	}
}
