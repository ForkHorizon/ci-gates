// Tests whole runs on copies of testdata/weak: the survivors, the output, and that files are always put back.
package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTheWeakTestIsFound(t *testing.T) {
	t.Parallel()
	dir, out := weak(t), filepath.Join(t.TempDir(), "out.jsonl")
	before := contents(t, dir)
	code, stdout, stderr := run(t, "--pkg", dir, "--out", out)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if want := dir + ": 4/6 caught (66.7%), 1 not compiled\n"; stdout != want {
		t.Errorf("got %q, want %q", stdout, want)
	}
	if after := contents(t, dir); !reflect.DeepEqual(before, after) {
		t.Errorf("files changed: %v", after)
	}
	var survivors []string
	for _, one := range rows(t, out) {
		if one.KilledBy == 0 {
			survivors = append(survivors, one.Kind+": "+one.After)
		}
		if one.File != "weak.go" || one.Tests == nil || len(one.Tests) != one.KilledBy {
			t.Errorf("bad line %+v", one)
		}
		if one.Line == 6 && one.Kind == comparison && !slices.Equal(one.Tests,
			[]string{"example.com/weak::TestLarger/first", "example.com/weak::TestLarger/second"}) {
			t.Errorf("tests %q", one.Tests)
		}
	}
	slices.Sort(survivors)
	expect(t, survivors, "comparison flipped: func Valid(n int) bool { return n < 0 }",
		"return value dropped: func Valid(n int) bool { return false }")
}

func TestTheOutputHasTheKeysOfMutatePy(t *testing.T) {
	var out bytes.Buffer
	place, kept := siteIn(t, weak(t), 0)
	survived := func(context.Context, string) (outcome, error) { return outcome{}, nil }
	if _, err := (campaign{kept, survived, &out, &bytes.Buffer{}}).run(t.Context(), []site{place}); err != nil {
		t.Fatal(err)
	}
	want := `{"file":"weak.go","line":6,"kind":"condition negated","before":"if a > b {","after":"if !(a > b) {",` +
		`"killed_by":0,"tests":[],"seconds":`
	if !strings.HasPrefix(out.String(), want) {
		t.Errorf("got  %swant %s...", out.String(), want)
	}
}

func TestAWrongCallIsRefused(t *testing.T) {
	t.Parallel()
	dir, out := weak(t), filepath.Join(t.TempDir(), "o")
	empty := filepath.Join(dir, "empty")
	write(t, filepath.Join(empty, "empty.go"), "package empty\n\nvar On = true\n")
	red := filepath.Join(dir, "red")
	write(t, filepath.Join(red, "red.go"), "package red\n\nvar On = true\n")
	write(t, filepath.Join(red, "red_test.go"), "package red\n\nimport \"testing\"\n\nfunc TestRed(t *testing.T) { t.Fail() }\n")
	noGo := filepath.Join(dir, "text")
	write(t, filepath.Join(noGo, "notes.txt"), "")
	locked := t.TempDir()
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		code    int
		message string
		args    []string
	}{
		{exitUsage, "--pkg and --out are required", []string{"--pkg", dir}},
		{exitUsage, "--count must be at least 1", []string{"--pkg", dir, "--out", out, "--count", "0"}},
		{exitUsage, "not defined: -nope", []string{"--pkg", dir, "--out", out, "--nope"}},
		{exitUsage, "unexpected argument", []string{"--pkg", dir, "--out", out, "more"}},
		{exitError, "no Go package in", []string{"--pkg", t.TempDir(), "--out", out}},
		{exitError, "no Go files in", []string{"--pkg", noGo, "--out", out}}, // go list's own words
		{exitError, "permission denied", []string{"--pkg", weak(t), "--out", filepath.Join(locked, "o")}},
		{exitError, "no test ran", []string{"--pkg", empty, "--out", out}},
		{exitError, "the unmutated tests fail: example.com/weak/red::TestRed", []string{"--pkg", red, "--out", out}},
	} {
		if code, _, stderr := run(t, test.args...); code != test.code || !strings.Contains(stderr, test.message) {
			t.Errorf("%q: exit %d, %s", test.args, code, stderr)
		}
		if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%q: an output was made: %v", test.args, err)
		}
	}
}

// The test is in a package that does not import the program, so its own test binary is the same for every mutant: the
// go tool would answer from its cache with the result of the first survivor.
func TestAMutantSeenOnlyThroughAProgramIsTestedEachTime(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.com/program\n\ngo 1.26\n")
	write(t, filepath.Join(dir, "main.go"), `package main

import "os"

func main() {
	if len(os.Args) == 1 {
		os.Exit(3)
	}
	os.Exit(4)
}
`)
	write(t, filepath.Join(dir, "unseen.go"), "package main\n\nfunc unseen(a, b int) bool { return a == b }\n\nvar _ = unseen\n")
	write(t, filepath.Join(dir, "sub", "sub_test.go"), `package sub

import (
	"os/exec"
	"testing"
)

func TestProgram(t *testing.T) {
	binary := t.TempDir() + "/program"
	build := exec.Command("go", "build", "-o", binary, ".")
	build.Dir = ".."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	command := exec.Command(binary)
	_ = command.Run()
	if command.ProcessState.ExitCode() != 3 {
		t.Fatal("wrong exit")
	}
}
`)
	expectSummary(t, dir, "2/4 caught (50.0%), 0 not compiled")
}

func TestAMutantThatEndsTheTestsEarlyIsCaught(t *testing.T) {
	t.Parallel()
	dir := scratch(t, "import \"os\"\n\nvar quit = false\n\nfunc init() {\n\tif quit {\n\t\tos.Exit(0)\n\t}\n}\n\nfunc main() {}\n",
		"import \"testing\"\n\nfunc TestNone(t *testing.T) {}\n")
	for _, one := range expectSummary(t, dir, "2/2 caught (100.0%), 0 not compiled") {
		if !slices.Equal(one.Tests, []string{"example.com/scratch" + notRun}) {
			t.Errorf("tests %q", one.Tests)
		}
	}
}

func TestOnlyWholeTestsThatDidNotRunAreACatch(t *testing.T) {
	base := outcome{ran: []string{"p::A", "p::B", "q::C"}}
	for _, test := range []struct{ found, want outcome }{
		{outcome{ran: base.ran, passed: 1}, outcome{ran: base.ran, passed: 1}},
		{outcome{ran: []string{"q::C"}}, outcome{ran: []string{"q::C"}, failed: []string{"p" + notRun}}},
		{outcome{failed: []string{"p::A"}}, outcome{failed: []string{"p::A"}}},
		{outcome{notCompiled: true}, outcome{notCompiled: true}},
	} {
		if got := test.found.against(base); !reflect.DeepEqual(got, test.want) {
			t.Errorf("got %+v, want %+v", got, test.want)
		}
	}
}

func TestTheLimitIsTenTimesTheSlowestPackageAndAtLeastTenSeconds(t *testing.T) {
	for slowest, want := range map[time.Duration]time.Duration{
		0: 10 * time.Second, time.Second: 10 * time.Second, 3 * time.Second: 30 * time.Second,
	} {
		if got := limitFor(slowest); got != want {
			t.Errorf("%s: %s, want %s", slowest, got, want)
		}
	}
}

func TestNothingIsPutBesideTheSource(t *testing.T) {
	t.Parallel()
	dir := scratch(t, "func weak(a, b int) bool { return a == b }\n\nfunc main() {}\n", `import (
	"os"
	"testing"
)

func TestFolder(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil || len(entries) != 4 { // the marker is there in the unmutated run too
		t.Fatal(entries, err)
	}
	weak(1, 1)
}
`)
	expectSummary(t, dir, "0/2 caught (0.0%), 0 not compiled")
}

func TestASourceThatCannotBeReadIsAnError(t *testing.T) {
	if files, err := read(listed{Dir: t.TempDir(), GoFiles: []string{"none.go"}}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%v, %v", files, err)
	}
}
