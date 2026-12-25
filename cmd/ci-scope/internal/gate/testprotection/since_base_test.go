// The working tree is compared with the base too, so the hook asks the owner about what CI will report.
package testprotection

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
)

func (r repo) sinceBase() Scan {
	return Scan{Root: r.root, Changes: gitfiles.Changes{Base: "base"}}
}

func TestLinesAppendedToAnApprovedTestAreAskedAboutOnceCommitted(t *testing.T) {
	t.Parallel()
	r := editedRepo(t, nil)
	r.commit()
	approved := []gate.File{approval(daemon, newDaemon)}
	r.write(daemon, newDaemon+"fn added() {}\n")
	for _, state := range []string{"on disk", "committed"} {
		scan := r.sinceBase()
		scan.Approved = approved
		items := r.wantRules(scan, daemon+" test-modified")
		ci := r.committed() // also commits
		ci.Approved = approved
		asked, _ := json.Marshal(items)
		if want, _ := json.Marshal(r.wantRules(ci, daemon+" test-modified")); string(asked) != string(want) {
			t.Errorf("%s: the hook asks for %s, CI for %s", state, asked, want)
		}
		scan.Approved = approve(items...)
		r.wantRules(scan)
		ci.Approved = scan.Approved
		r.wantRules(ci)
	}
}

func TestWhatOnlyTheLastCommitShowsIsStillReported(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"a": ""})
	r.write("tests/new.py", "a\nb\n")
	r.commit()
	r.wantRules(r.sinceBase())
	r.write("tests/new.py", "a\n")
	r.wantRules(r.sinceBase(), "tests/new.py test-modified")
}

func TestAnEditBothComparisonsShowIsReportedOnce(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{daemon: "a\nb\nc\nd\ne\nf\n", "Makefile": "a:\n", "tests/gone.py": "x\n"})
	r.git("mv", daemon, "tests/moved.rs")
	r.commit()
	r.write("tests/moved.rs", "a\nb\nc\nd\ne\ng\n")
	r.write("Makefile", "b:\n")
	r.remove("tests/gone.py")
	items := r.wantRules(r.sinceBase(), daemon+" test-renamed", "tests/moved.rs test-modified", "tests/gone.py test-deleted",
		"Makefile runner-config-changed")
	var paths []string
	for _, item := range items {
		paths = append(paths, item.Path)
	}
	if want := []string{"tests/gone.py", daemon, "tests/moved.rs"}; !slices.Equal(paths, want) {
		t.Errorf("asks for %q, want %q", paths, want)
	}
}

func TestAnEditCommittedBeforeIsNamedSo(t *testing.T) {
	t.Parallel()
	r := editedRepo(t, map[string]string{"tests/b.py": "a\n"})
	r.commit()
	r.write("tests/b.py", "b\n")
	findings, _ := r.scan(r.sinceBase())
	const message = "existing test file has removed or changed lines"
	want := []Finding{{"high", daemon, "test-modified", message + committedBefore}, {"high", "tests/b.py", "test-modified", message}}
	if !slices.Equal(findings, want) {
		t.Errorf("findings %q", findings)
	}
	if length := len(message + committedBefore); length > 90 {
		t.Errorf("the hook cuts a message of %d characters", length)
	}
}

func TestTheCommandComparesTheWorkingTreeWithTheBaseItIsGiven(t *testing.T) {
	t.Parallel()
	r := editedRepo(t, nil)
	r.commit()
	for _, test := range []struct {
		args []string
		want int
	}{{nil, 0}, {[]string{"--base", "HEAD"}, 0}, {[]string{"--base", "base"}, 1}, {[]string{"--base", "no-such"}, 2},
		{[]string{"--git-mode", "committed"}, 1}} {
		if code, stdout, stderr := r.run(test.args...); code != test.want {
			t.Errorf("%q: exit %d, want %d\n%s%s", test.args, code, test.want, stdout, stderr)
		}
	}
	out := filepath.Join(t.TempDir(), "request.json")
	r.run("--base", "base", "--request-out", out)
	var items []Item
	if raw, err := os.ReadFile(out); err != nil || json.Unmarshal(raw, &items) != nil || len(items) != 1 || items[0].Path != daemon {
		t.Errorf("asks for %s: %v", raw, err)
	}
}
