// Tests the file with the output of a pull request run, and that nothing of it goes anywhere else.
package run

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/hold"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/teststep"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/timings"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

// keeping runs the program as Main does, with every local file, as the agent of a pull request; stderr has the events too.
func (w *world) keeping(args ...string) (code int, stdout, stderr string) {
	var out strings.Builder
	var errOut lines
	p := program{stdin: strings.NewReader(""), stdout: &out, stderr: &errOut, activity: &errOut, gates: w.gates, copy: w.copy,
		hold: hold.Wait, save: (*timings.Recorder).Save, totals: &teststep.Totals{}, keep: kept.write}
	code = p.main(context.Background(), append([]string{"--root", w.root}, args...))
	return code, out.String(), errOut.text.String()
}

func pullRequest(more ...string) []string {
	return append([]string{"--event", "pull_request", "--base", "HEAD", "--head", sha}, more...)
}

// keptIn are the kept files of the repository, by name.
func keptIn(t *testing.T, cache string) (folder string, files map[string]string) {
	t.Helper()
	folder = filepath.Join(cache, "ci-scope", "output", timings.RepoKey("ForkHorizon/Example"))
	entries, err := os.ReadDir(folder)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	files = map[string]string{}
	for _, entry := range entries {
		text, err := os.ReadFile(filepath.Join(folder, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = string(text)
	}
	return folder, files
}

func only(t *testing.T, files map[string]string) (name, text string) {
	t.Helper()
	if len(files) != 1 {
		t.Fatalf("%d files: %q", len(files), files)
	}
	for name, text = range files {
	}
	return name, text
}

func TestAnAgentRunKeepsTheOutputOfPassedAndFailedChecks(t *testing.T) {
	w, cache := newWorld(t), newCache(t)
	const secret = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"
	w.gate("code-linter", "echo lint "+secret)
	w.lanes("echo 'ok  \tdemo\t(cached)'; printf 'no end'; exit 3", true)
	code, stdout, stderr := w.keeping(pullRequest("--json")...)
	folder, files := keptIn(t, cache)
	name, text := only(t, files)
	if want := "== code-linter:1 exit 0\nlint " + secret + "\n== project-tests:1 exit 3\nok  \tdemo\t(cached)\nno end\n"; code != 1 || text != want {
		t.Errorf("exit %d, %q\nwant %q", code, text, want)
	}
	if !regexp.MustCompile(`^\d{13}-0123456789ab\.log$`).MatchString(name) {
		t.Errorf("the name %s", name)
	}
	if strings.Contains(stdout+stderr, "ghp_") || strings.Contains(stderr, "saved") {
		t.Errorf("stdout %s\nstderr %s", stdout, stderr)
	}
	for path, mode := range map[string]fs.FileMode{folder: 0o700, filepath.Dir(folder): 0o700, filepath.Join(folder, name): 0o600} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != mode {
			t.Errorf("%s: %v, error %v", path, info, err)
		}
	}
}

// TestTheKeptOutputHasTheOrderOfTheChecks: ruff ends only after the check that is listed behind it.
func TestTheKeptOutputHasTheOrderOfTheChecks(t *testing.T) {
	w, cache := newWorld(t), newCache(t)
	w.lanes("", false)
	w.config["lanes"].(map[string]any)["language"] = map[string]any{"enabled": true, "adapters": []any{"python", "go"}}
	w.write("go.mod", "module x\n")
	w.program("go", "echo go $1")
	w.program("gofmt", "exit 0")
	w.program("golangci-lint", `echo linted; echo > "$W/go-ended"`)
	w.program("ruff", `n=0; until [ -e "$W/go-ended" ]; do n=$((n+1)); [ $n -gt 400 ] && exit 9; sleep 0.05; done; sleep 0.2; echo ruff $1`)
	code, stdout, _ := w.keeping(pullRequest()...)
	_, files := keptIn(t, cache)
	const want = "== python-quality:1 exit 0\nruff check\n== python-quality:2 exit 0\nruff format\n" +
		"== go-quality:1 exit 0\ngo mod\n== go-quality:2 exit 0\ngo vet\n== go-quality:3 exit 0\n== go-quality:4 exit 0\nlinted\n"
	if _, text := only(t, files); code != 0 || text != want {
		t.Errorf("exit %d, %s%s\nwant %s", code, stdout, text, want)
	}
}

func TestALocalRunAndOneWithoutAResultKeepNoOutput(t *testing.T) {
	w, cache := newWorld(t), newCache(t)
	w.keeping()
	w.answers[configRoute] = refusing(500, "")
	w.keeping(pullRequest()...)
	if _, err := os.Stat(cache + "/ci-scope/output"); err == nil {
		t.Error("the folder was made")
	}
}

func TestOutputThatCannotBeSavedChangesNothing(t *testing.T) {
	w, cache := newWorld(t), newCache(t)
	for want, tests := range []string{"echo '--- PASS: TestA (0s)'", "echo ghp_secret; exit 1"} {
		w.lanes(tests, true)
		wantCode, wantOut, _ := w.keeping(pullRequest("--json")...)
		folder, before := keptIn(t, cache)
		if err := os.Chmod(folder, 0o500); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr := w.keeping(pullRequest("--json")...)
		if err := os.Chmod(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		if withoutTimes(stdout) != withoutTimes(wantOut) || code != want || wantCode != want {
			t.Errorf("exit %d, %s\nwant %d, %s", code, stdout, want, wantOut)
		}
		var told []string
		for line := range strings.Lines(stderr) {
			if !strings.HasPrefix(line, "@@activity ") {
				told = append(told, line)
			}
		}
		if len(told) != 1 || !regexp.MustCompile(`^CI Scope: output not saved: [^\n]*permission denied\n$`).MatchString(told[0]) {
			t.Errorf("stderr %q", told)
		}
		if _, after := keptIn(t, cache); len(after) != len(before) {
			t.Errorf("%d files, then %d", len(before), len(after))
		}
	}
}

func withoutTimes(stdout string) string { return stdout[:strings.Index(stdout, `"timings"`)] }

func TestOnlyTheEndOfALongOutputIsKept(t *testing.T) {
	w, cache := newWorld(t), newCache(t)
	w.lanes(`printf x; printf '%015999d' 0; printf 'é'`, false)
	w.keeping(pullRequest()...)
	_, files := keptIn(t, cache)
	_, text := only(t, files)
	if want := "== project-tests:1 exit 0\n" + strings.Repeat("0", 15999) + "é\n"; text != want {
		t.Errorf("%d bytes, want %d: %.60q", len(text), len(want), text)
	}
}

func TestTheNewestTwentyFilesStay(t *testing.T) {
	folder := filepath.Join(newCache(t), "ci-scope", "output", timings.RepoKey("o/r"))
	foreign := []string{"notes.log", "1700000000000-0123456789abc.log", "170000000000-abc.log", "1700000000000-abc.log.tmp", "1700000000000-a.b.log"}
	if err := os.MkdirAll(filepath.Join(folder, "1600000000000-folder.log"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range foreign {
		if err := os.WriteFile(filepath.Join(folder, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	at := func(n int) time.Time { return time.UnixMilli(1_800_000_000_000 + int64(n)) }
	for n := range 21 {
		if entries, _ := os.ReadDir(folder); len(entries) != len(foreign)+1+n {
			t.Fatalf("run %d finds %d files", n, len(entries))
		}
		if err := (kept{"O/R", sha, at(n), "text"}).write(); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(folder)
	if err != nil || len(entries) != len(foreign)+1+20 {
		t.Errorf("%d files, error %v", len(entries), err)
	}
	for name, want := range map[string]bool{"1800000000000-0123456789ab.log": false, "1800000000001-0123456789ab.log": true, "1800000000020-0123456789ab.log": true} {
		if _, err := os.Stat(filepath.Join(folder, name)); (err == nil) != want {
			t.Errorf("%s is there: %v, want %v", name, err == nil, want)
		}
	}
}

func TestABranchAsHeadLeavesTheFolderNever(t *testing.T) {
	cache := newCache(t)
	for _, head := range []string{"../../../x", "feature/a b", "HEAD~1", "é"} {
		if err := (kept{"ForkHorizon/Example", head, time.UnixMilli(1_800_000_000_000), "t"}).write(); err != nil {
			t.Errorf("%s: %v", head, err)
		}
	}
	_, files := keptIn(t, cache)
	for name := range files {
		if !keptName.MatchString(name) {
			t.Errorf("%s would stay for ever", name)
		}
	}
	if len(files) != 4 {
		t.Errorf("%q", files)
	}
}

func TestARunRemembersItsTestsUnderTheRepository(t *testing.T) {
	w, cache := newWorld(t), newCache(t)
	w.lanes("echo '--- PASS: TestA (0s)'; echo '--- PASS: TestB (0s)'", false)
	if code, stdout, stderr := w.keeping(); code != 0 || strings.Contains(stderr, "saved") {
		t.Fatalf("exit %d, %s%s", code, stdout, stderr)
	}
	totals := &teststep.Totals{}
	if got := totals.Count(teststep.StepKey("ForkHorizon/Example", "tests", "tests")); got == nil || *got != 2 {
		t.Errorf("remembered %v", got)
	}
	file := filepath.Join(cache, "ci-scope", "test-totals.json")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0o700); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := w.keeping(); code != 0 || strings.Count(stderr, "CI Scope: test total not saved: ") != 1 {
		t.Errorf("exit %d, %s", code, stderr)
	}
}

func TestTheRealProgramKeepsItsLocalFiles(t *testing.T) {
	w, cache := newWorld(t), newCache(t)
	w.lanes("echo '--- PASS: TestA (0s)'", false)
	var stdout, stderr strings.Builder
	p := wired(strings.NewReader(""), &stdout, &stderr)
	p.gates, p.copy = w.gates, w.copy
	if code := p.main(t.Context(), append([]string{"--root", w.root}, pullRequest()...)); code != 0 || stderr.String() != "" {
		t.Errorf("exit %d, %s%s", code, &stdout, &stderr)
	}
	_, files := keptIn(t, cache)
	if _, text := only(t, files); !strings.Contains(text, "TestA") {
		t.Errorf("kept %q", text)
	}
	if _, err := os.Stat(filepath.Join(cache, "ci-scope", "test-totals.json")); err != nil {
		t.Error(err)
	}
}

func TestChecksThatEndAtOnceLoseNoOutput(t *testing.T) {
	var all outputs
	var checks sync.WaitGroup
	for at := range 16 {
		checks.Go(func() {
			for range 200 {
				all.add(string(rune('a'+at)), command.Outcome{})
			}
		})
	}
	checks.Wait()
	for id, ended := range all.ended {
		if len(ended) != 200 {
			t.Errorf("%s has %d", id, len(ended))
		}
	}
	if len(all.ended) != 16 {
		t.Errorf("%d checks", len(all.ended))
	}
}

func TestTheKeptFileIsNamedByTheStart(t *testing.T) {
	w, cache := newWorld(t), newCache(t)
	w.lanes(`echo > "$W/ran"; sleep 0.1`, false)
	before := time.Now().UnixMilli()
	w.keeping(pullRequest()...)
	ran, err := os.Stat(filepath.Join(w.folder, "ran"))
	if err != nil {
		t.Fatal(err)
	}
	_, files := keptIn(t, cache)
	name, _ := only(t, files)
	if at, err := strconv.ParseInt(name[:13], 10, 64); err != nil || at < before || at > ran.ModTime().UnixMilli() {
		t.Errorf("%s, want between %d and %d", name, before, ran.ModTime().UnixMilli())
	}
}
