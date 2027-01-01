// Starts the tools of the gate.
package swiftquality

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// run shows a command and starts it with the gate's own output. When it fails, so does the gate, with the same code.
func (g *gate) run(argv []string, folder string) error {
	words := make([]string, len(argv))
	for index, word := range argv {
		words[index] = shellDisplay(word)
	}
	g.print("$ " + strings.Join(words, " "))
	command := g.command(argv, folder)
	command.Stdout, command.Stderr = g.stdout, g.errOut
	code, err := g.code(command)
	if err != nil || code == 0 {
		return err
	}
	return exit(code)
}

// capture is the exit code and the output of a command that runs in this folder.
func (g *gate) capture(folder string, argv ...string) (code int, stdout, stderr string, err error) {
	var out, errOut bytes.Buffer
	command := g.command(argv, folder)
	command.Stdout, command.Stderr = &out, &errOut
	code, err = g.code(command)
	return code, out.String(), errOut.String(), err
}

func (g *gate) command(argv []string, folder string) *exec.Cmd {
	path := argv[0]
	if !filepath.IsAbs(path) {
		path = g.which(path, folder)
	}
	command := exec.CommandContext(g.ctx, path)
	if command.Err = nil; path == "" { // "" makes os/exec look nowhere else, not even in the PATH of this process
		command.Err = exec.ErrNotFound
	}
	command.Args, command.Dir, command.Env, command.Stdin = argv, folder, g.env, g.stdin
	command.Cancel = func() error { return command.Process.Signal(syscall.SIGTERM) }
	command.WaitDelay = 10 * time.Second // for a tool that does not stop, or whose helper keeps the output open
	return command
}

// code runs a command to its end. An error means that it did not start, or that the gate was stopped.
func (g *gate) code(command *exec.Cmd) (int, error) {
	err := command.Run()
	if g.ctx.Err() != nil {
		return 0, fmt.Errorf("stopped: %w", context.Cause(g.ctx))
	}
	if command.ProcessState == nil {
		return 0, fmt.Errorf("cannot start %s: %w", command.Args[0], err)
	}
	if status, ok := command.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 256 - int(status.Signal()), nil // the exit code of sys.exit(-signal)
	}
	return command.ProcessState.ExitCode(), nil
}

// which finds a program in PATH, "" when it is not there. A relative folder in PATH is one of the folder given.
func (g *gate) which(name, folder string) string {
	path, set := g.variable("PATH")
	if !set {
		path = "/bin:/usr/bin"
	}
	for _, place := range strings.Split(path, ":") {
		file := name
		if place != "" {
			file = strings.TrimSuffix(place, "/") + "/" + name
		}
		if !filepath.IsAbs(file) {
			file = filepath.Join(folder, file)
		}
		if found, err := exec.LookPath(file); err == nil {
			return found
		}
	}
	return ""
}

func (g *gate) variable(name string) (string, bool) {
	for _, entry := range g.env {
		if value, found := strings.CutPrefix(entry, name+"="); found {
			return value, true
		}
	}
	return "", false
}

// developerDir gives the commands of this gate a full Xcode when only the Command Line Tools are selected. It changes
// nothing but g.env, which the gate passes to the commands it starts: the gate is a process of its own, and nobody else
// in it may see another environment.
func (g *gate) developerDir() error {
	if sdk, _ := g.variable("SDKROOT"); strings.Contains(sdk, "CommandLineTools") {
		// The /usr/bin/git shim exports the Command Line Tools SDK into hooks; it hides the SwiftUI macro plugins.
		g.env = slices.DeleteFunc(slices.Clone(g.env), func(entry string) bool {
			name, _, _ := strings.Cut(entry, "=")
			return slices.Contains([]string{"SDKROOT", "CPATH", "LIBRARY_PATH"}, name)
		})
	}
	if _, set := g.variable("DEVELOPER_DIR"); set {
		return nil
	}
	_, selected, _, err := g.capture(g.folder, "xcode-select", "-p")
	if g.ctx.Err() != nil {
		return err
	}
	if err != nil {
		selected = ""
	}
	if !utf8.ValidString(selected) {
		return fmt.Errorf("xcode-select -p: %w", errNotUTF8)
	}
	if selected = strip(selected); selected != "" && !strings.HasSuffix(selected, "CommandLineTools") {
		return nil
	}
	entries, _ := os.ReadDir(g.applications) // sorted by name
	for _, entry := range entries {
		name := entry.Name()
		folder := filepath.Join(g.applications, name, "Contents", "Developer")
		if strings.HasPrefix(name, "Xcode") && strings.HasSuffix(name, ".app") && exists(folder) {
			g.env = append(slices.Clone(g.env), "DEVELOPER_DIR="+folder)
			return nil
		}
	}
	return nil
}

// utf8Locale is what Python does at its start, and every tool it starts sees it: without a locale it asks for UTF-8.
func utf8Locale(env []string) []string {
	g := gate{env: env}
	all, _ := g.variable("LC_ALL")
	kind, _ := g.variable("LC_CTYPE")
	lang, _ := g.variable("LANG")
	if all != "" || !slices.Contains([]string{"", "C", "POSIX"}, cmp.Or(kind, lang)) {
		return env
	}
	env = slices.DeleteFunc(slices.Clone(env), func(entry string) bool { return strings.HasPrefix(entry, "LC_CTYPE=") })
	return append(env, "LC_CTYPE=C.UTF-8")
}

var errNotUTF8 = errors.New("the output is not UTF-8")
