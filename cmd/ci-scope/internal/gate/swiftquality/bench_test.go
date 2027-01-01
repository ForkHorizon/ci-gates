// One run of the gate in folders of its own, with stand-ins for the tools it starts.
package swiftquality

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// run is one start of the gate, or of one function of it.
type run struct {
	Name, Op, Cwd        string
	Says                 string // for a failure of the installed git, whose words are not in the table: a part of them
	Args, Apps, Programs []string
	Env, Tools           map[string]string
	Steps                [][]string
	Want                 struct {
		Stdout, Stderr, Log, Crash string
		Code                       int
	}
}

// stand is a program that writes down how it was started and answers what the files $FAKE/<name>.* say.
const stand = `#!/bin/sh
name=${0##*/}
{ printf %s "$name"; for word; do printf ' [%s]' "$word"; done
  printf ' in %s SDKROOT=%s CPATH=%s LIBRARY_PATH=%s DEVELOPER_DIR=%s LC_CTYPE=%s\n' "$PWD" "${SDKROOT-}" "${CPATH-}" "${LIBRARY_PATH-}" "${DEVELOPER_DIR-unset}" "${LC_CTYPE-}"; } >> "$FAKE/log"
[ "${1-}" = -list ] && name=$name.list
[ -f "$FAKE/$name.out" ] && /bin/cat "$FAKE/$name.out"
[ -f "$FAKE/$name.err" ] && /bin/cat "$FAKE/$name.err" >&2
[ -f "$FAKE/$name.signal" ] && kill -"$(/bin/cat "$FAKE/$name.signal")" $$
[ -f "$FAKE/$name.code" ] && exit "$(/bin/cat "$FAKE/$name.code")"
exit 0
`

var gitSettings = []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t",
	"GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
	"GIT_CONFIG_COUNT=3", "GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0=/dev/null", "GIT_CONFIG_KEY_1=gc.auto",
	"GIT_CONFIG_VALUE_1=0", "GIT_CONFIG_KEY_2=maintenance.auto", "GIT_CONFIG_VALUE_2=false"}

// bytesOf turns the characters of the table into the bytes they stand for.
func bytesOf(text string) string {
	raw := make([]byte, 0, len(text))
	for _, char := range text {
		raw = append(raw, byte(char))
	}
	return string(raw)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, []byte(text), mode))
}

// withoutGit drops every variable of git. A commit hook and the agent run these tests, and with the GIT_DIR or
// GIT_INDEX_FILE of a hook the commits of a row would land in the repository of the caller.
func withoutGit(env []string) []string {
	return slices.DeleteFunc(env, func(entry string) bool { return strings.HasPrefix(entry, "GIT_") })
}

// do makes the files and commits of a row.
func do(t *testing.T, project string, steps [][]string) {
	t.Helper()
	for _, step := range steps {
		words := make([]string, len(step))
		for index, word := range step {
			words[index] = bytesOf(word)
		}
		path := project + "/" + words[1]
		switch words[0] {
		case "write":
			write(t, path, words[2], 0o600)
		case "folder":
			must(t, os.MkdirAll(path, 0o700))
		case "remove":
			must(t, os.Remove(path))
		case "link":
			must(t, os.Symlink(words[2], path))
		case "git":
			git := exec.Command("git", words[1:]...)
			git.Dir, git.Env = project, append(withoutGit(os.Environ()), gitSettings...)
			if output, err := git.CombinedOutput(); err != nil {
				t.Fatalf("git %q: %v: %s", words[1:], err, output)
			}
		default:
			t.Fatalf("unknown step %q", step)
		}
	}
}

// bench is the folders of one row and the gate that runs in them.
type bench struct {
	*gate
	top string
}

func set(t *testing.T, row run) bench {
	t.Helper()
	top := realPath("/", t.TempDir())
	for _, folder := range append([]string{"project", "bin", "fake", "apps"}, row.Apps...) {
		if slices.Contains(row.Apps, folder) {
			folder = "apps/" + folder
		}
		must(t, os.MkdirAll(filepath.Join(top, folder), 0o700))
	}
	do(t, filepath.Join(top, "project"), row.Steps)
	programs := row.Programs
	if programs == nil {
		programs = []string{"swift", "xcodebuild", "xcode-select"}
	}
	for _, name := range programs {
		write(t, filepath.Join(top, "bin", name), stand, 0o700)
	}
	for name, text := range row.Tools {
		write(t, filepath.Join(top, "fake", name), bytesOf(text), 0o600)
	}
	env := []string{"FAKE=" + top + "/fake"}
	if row.Op == "files" || row.Op == "names" {
		env = append(env, gitSettings...)
	}
	if (row.Op == "files" || row.Op == "names") && !slices.Contains(row.Programs, "git") {
		env = append(env, "PATH="+os.Getenv("PATH"))
	} else if row.Env["PATH"] == "" {
		env = append(env, "PATH="+top+"/bin")
	}
	for name, value := range row.Env {
		env = append(env, name+"="+strings.ReplaceAll(value, "{T}", top))
	}
	output := [2]*os.File{}
	for index, name := range []string{"stdout", "stderr"} {
		file, err := os.Create(filepath.Join(top, name))
		must(t, err)
		t.Cleanup(func() { _ = file.Close() })
		output[index] = file
	}
	folder := filepath.Join(top, "project", row.Cwd)
	return bench{&gate{ctx: t.Context(), folder: folder, root: folder, env: utf8Locale(env), applications: top + "/apps",
		stdout: output[0], errOut: output[1]}, top}
}

// read is a file of the bench with {T} for the folder, in the characters of the table.
func (b bench) read(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(b.top, name))
	if err != nil && name != "fake/log" {
		t.Fatal(err)
	}
	var text strings.Builder
	for _, char := range []byte(strings.ReplaceAll(string(raw), b.top, "{T}")) {
		text.WriteRune(rune(char))
	}
	return text.String()
}

// call does what a row asks for, by the same way as the script that wrote the table.
func (b bench) call(op string, args []string) int {
	if op == "run" {
		return b.main(args)
	}
	name := ".swift-quality-gate.json"
	if op == "config" && len(args) > 1 {
		name = args[1]
	}
	lines, err := []string(nil), b.loadConfig(joinPath(b.root, name))
	if err == nil {
		switch op {
		case "config":
			lines = []string{repr(b.config)}
		case "files":
			lines, err = b.swiftFiles(args[0], args[1], args[2])
		case "names":
			lines, err = b.gitNames(args[0], args[1], args[2])
			for index, name := range lines {
				lines[index] = joinPath(b.root, name)
			}
		case "format-config":
			lines = []string{b.formatConfig()}
		case "periphery":
			lines = make([]string, 1)
			lines[0], err = b.periphery()
		}
	}
	return b.end(err, lines)
}

// end is the exit code; the lines are printed when there was no error.
func (b bench) end(err error, lines []string) int {
	if code, ended := err.(exit); ended {
		return int(code)
	}
	if err != nil {
		_, _ = b.errOut.WriteString("swift-quality: " + err.Error() + "\n")
		return 1
	}
	for _, line := range lines {
		b.print(line)
	}
	return 0
}
