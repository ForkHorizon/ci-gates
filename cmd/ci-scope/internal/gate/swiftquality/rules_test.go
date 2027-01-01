// The rules of the gate one by one, each with the smallest case that shows it.
package swiftquality

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var build = []string{"--stage", "build"}

func TestASetProjectAndSchemeAreTaken(t *testing.T) {
	t.Parallel()
	b := set(t, run{Steps: [][]string{{"folder", "App.xcodeproj"}, {"folder", "Other.xcodeproj"},
		{"write", ".swift-quality-gate.json", `{"xcode_project": "App.xcodeproj", "xcode_scheme": "Mac"}`}}})
	must(t, b.loadConfig(b.root+"/.swift-quality-gate.json"))
	want := project{xcodeProject, "App.xcodeproj", "Mac", "generic/platform=macOS", "Debug"}
	if got, err := b.detectProject(); err != nil || got != want {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestTheOnlySchemeIsReadFromXcodebuild(t *testing.T) {
	t.Parallel()
	b := set(t, run{Tools: map[string]string{"xcodebuild.list.out": `{"project":{"schemes":["App"]}}`}})
	if got, err := b.detectScheme("project", "App.xcodeproj"); err != nil || got != "App" {
		t.Errorf("%q, %v", got, err)
	}
}

func TestAPathFromGitKeepsItsBytes(t *testing.T) {
	t.Parallel()
	const name = "src/bad\xff.swift"
	b := set(t, run{Op: "names", Steps: [][]string{{"git", "init", "-q"},
		{"git", "update-index", "--add", "--cacheinfo", "100644,e69de29bb2d1d6434b8b29ae775ad8c2e48c5391,src/bad\u00ff.swift"}}})
	if got, err := b.gitNames("all", "", ""); err != nil || !slices.Equal(got, []string{name}) {
		t.Fatalf("%q, %v", got, err)
	}
	must(t, os.WriteFile(filepath.Join(b.top, "bin", "tool"), []byte("#!/bin/sh\nprintf %s \"$1\" > \"$FAKE/got\"\n"), 0o700))
	must(t, b.run([]string{filepath.Join(b.top, "bin", "tool"), name}, b.root))
	if raw, err := os.ReadFile(filepath.Join(b.top, "fake", "got")); err != nil || string(raw) != name {
		t.Errorf("the tool got %q, %v", raw, err)
	}
}

func TestGitsWordsAreShownWhenTheyAreNotUTF8(t *testing.T) {
	t.Parallel()
	b := set(t, run{Programs: []string{"git"}, Tools: map[string]string{"git.err": "git failed: \u00ff\n", "git.code": "1"}})
	if _, err := b.gitNames("changed", "base", "head"); err != exit(2) {
		t.Errorf("%v", err)
	}
	if got := b.read(t, "stderr"); got != "::error::git failed: \\xff\n" {
		t.Errorf("%q", got)
	}
}

func TestIgnoredFoldersAndFileNames(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		path, pattern string
		want          bool
	}{
		{"Pods/A/x.swift", "Pods", true},
		{"Sources/x.swift", "Pods", false},
		{"Sources/Foo.generated.swift", "*.generated.swift", true},
		{"Sources/Foo.swift", "*.generated.swift", false},
	} {
		if got := shouldIgnore(row.path, []any{row.pattern}); got != row.want {
			t.Errorf("shouldIgnore(%q, %q) is %v", row.path, row.pattern, got)
		}
	}
}

func TestWordsAreQuotedForTheShell(t *testing.T) {
	t.Parallel()
	for word, want := range map[string]string{"abc": "abc", "a b": "'a b'", "it's": `'it'\''s'`} {
		if got := shellDisplay(word); got != want {
			t.Errorf("shellDisplay(%q) is %s", word, got)
		}
	}
}

func TestStagesThatAreNotPortedFail(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{"all": nil, "format": {"--stage", "format"}, "dead-code": {"--stage=dead-code"}} {
		b := set(t, run{Steps: [][]string{{"write", "Package.swift", ""}}})
		code := b.main(args)
		want := "CI Scope: FAILED — swift-quality stage " + name + " is not ported yet\n"
		if raw, err := os.ReadFile(filepath.Join(b.top, "stdout")); err != nil || code != 2 || string(raw) != want {
			t.Errorf("exit %d: %s%v", code, raw, err)
		}
	}
}

func TestHelpIsNoError(t *testing.T) {
	t.Parallel()
	b := set(t, run{})
	if code := b.main([]string{"--help", "--stage"}); code != 0 || !strings.Contains(b.read(t, "stdout"), "--stage {all,build,format,dead-code}") {
		t.Errorf("exit %d: %s", code, b.read(t, "stdout"))
	}
}

func TestAStoppedGateStopsItsBuildAndFails(t *testing.T) {
	t.Parallel()
	b := set(t, run{Steps: [][]string{{"write", "Package.swift", ""}}})
	// A tool that ends well when it is stopped, which must not count as a pass.
	write(t, filepath.Join(b.top, "bin", "swift"), "#!/bin/sh\ntrap 'echo stopped; exit 0' TERM\n: > \"$FAKE/ready\"\nwhile :; do /bin/sleep 0.05; done\n", 0o700)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	b.ctx = ctx
	ended := make(chan int, 1)
	go func() { ended <- b.main(build) }()
	for start := time.Now(); !exists(filepath.Join(b.top, "fake", "ready")); time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > time.Minute {
			t.Fatal("the build did not start")
		}
	}
	stop()
	if code := <-ended; code != 1 {
		t.Errorf("exit %d", code)
	}
	if got := b.read(t, "stdout"); got != "::group::Build\n$ swift build\nstopped\n::endgroup::\n" {
		t.Errorf("%q", got)
	}
}

// Not parallel: it runs the gate with the environment and the folder of this process, as `ci-scope gate` does.
func TestOnlyTheCommandsSeeTheDeveloperFolder(t *testing.T) {
	b := set(t, run{Steps: [][]string{{"write", "Package.swift", ""}}, Tools: map[string]string{"swift.code": "65",
		"xcode-select.out": "/Applications/Xcode.app/Contents/Developer\n"}})
	for name, value := range map[string]string{"PATH": b.top + "/bin", "FAKE": b.top + "/fake", "CPATH": "/c", "LC_ALL": "",
		"LC_CTYPE": "en_US.UTF-8",
		"SDKROOT":  "/Library/Developer/CommandLineTools/SDKs/MacOSX.sdk", "LIBRARY_PATH": "/l", "DEVELOPER_DIR": "/d"} {
		t.Setenv(name, value)
	}
	t.Chdir(b.root)
	before := os.Environ()
	if code := Main(t.Context(), build, nil, b.stdout, b.errOut); code != 65 {
		t.Errorf("exit %d", code)
	}
	if after := os.Environ(); !slices.Equal(before, after) {
		t.Errorf("the environment of the process changed: %q", after)
	}
	if got := b.read(t, "fake/log"); got != "swift [build] in {T}/project SDKROOT= CPATH= LIBRARY_PATH= DEVELOPER_DIR=/d LC_CTYPE=en_US.UTF-8\n" {
		t.Errorf("started %q", got)
	}
}

// Not parallel: it sets what git sets for a hook. They name a repository that only this test has.
func TestTheRowsNeverTouchTheRepositoryOfTheCaller(t *testing.T) {
	caller := t.TempDir()
	// Empty commits are allowed, so that a commit in the wrong repository is made and then seen.
	commit := [][]string{{"git", "init", "-q", "-b", "main"}, {"write", "a.swift", "a"}, {"git", "add", "-A"},
		{"git", "commit", "-q", "--allow-empty", "-m", "1"}}
	do(t, caller, commit)
	state := func() map[string]string {
		files := map[string]string{}
		must(t, filepath.WalkDir(caller, func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			raw, err := os.ReadFile(path)
			files[path] = string(raw)
			return err
		}))
		return files
	}
	before := state()
	for name, value := range map[string]string{"GIT_DIR": caller + "/.git", "GIT_WORK_TREE": caller, "GIT_INDEX_FILE": caller + "/.git/index",
		"GIT_COMMON_DIR": caller + "/.git", "GIT_OBJECT_DIRECTORY": caller + "/.git/objects"} {
		t.Setenv(name, value)
	}
	b := set(t, run{Op: "files", Steps: append(slices.Clone(commit), [][]string{{"write", "b.swift", "b"}, {"git", "add", "-A"},
		{"git", "commit", "-q", "--allow-empty", "-m", "2"}, {"git", "checkout", "-qb", "two"}}...)})
	if after := state(); !maps.Equal(before, after) {
		t.Errorf("the repository of the caller changed: %d files, now %d", len(before), len(after))
	}
	b.config = defaultConfig()
	want := []string{b.root + "/a.swift", b.root + "/b.swift"}
	if got, err := b.swiftFiles("all", "", ""); err != nil || !slices.Equal(got, want) {
		t.Errorf("%q, %v", got, err)
	}
	if got, err := b.gitNames("changed", "HEAD~1", "two"); err != nil || !slices.Equal(got, []string{"b.swift"}) {
		t.Errorf("%q, %v", got, err)
	}
}
