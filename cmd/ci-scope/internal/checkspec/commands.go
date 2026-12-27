// The commands of a check: of the gates' own scripts and of the project's tests. The languages are in languages.go.
package checkspec

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// Target is what the checks of a run look at. Only Listing may be empty, and its paths are absolute: the commands run in
// the project, where a relative one finds the project's own files.
type Target struct {
	Root, Gates string // the project and the gates copy
	Base, Head  string
	Event       string // pull_request, merge_group, local or push
	Listing     string // the file with the run's one git file list, NUL-separated; "" lets every gate ask git itself
}

// Command is one external command of a check, to be run in the project's root.
type Command struct {
	Argv  []string
	Extra []string // variables for command.Spec.Extra; without them the tests do not know what they check
	Heavy bool     // it builds or runs tests
}

// The gates' own scripts that print one finding per line.
var gateScripts = map[string]string{
	"forbidden-constructs": "forbidden_constructs.py",
	"duplicate-blocks":     "duplicate_blocks.py",
	"file-roles":           "file_roles.py",
	"agent-docs-stable":    "agent_docs_stable.py",
}

// PrintsFindings says whether the check is one of the gates' own scripts that print one finding per line.
func PrintsFindings(id string) bool { return gateScripts[id] != "" || id == "test-protection" }

// Commands are the commands of a check in order; the first that fails ends it. A check with nothing to run has the one
// command that Skipped knows. What is on the disk at this moment decides the commands, so a command that already runs, such
// as the project's tests, can change those of the checks that are asked for later.
func Commands(ctx context.Context, spec Spec, run Target) ([]Command, error) {
	if slices.Contains([]string{run.Root, run.Gates, run.Base, run.Head, run.Event}, "") { // a gate without a base sees no change
		return nil, fmt.Errorf("%s needs the root, the gates, the base, the head and the event of the run", spec.ID)
	}
	if !slices.Contains([]string{gate.PullRequest, "merge_group", gate.Local, "push"}, run.Event) { // it would count as a push
		return nil, fmt.Errorf("%s does not know the event %q", spec.ID, run.Event)
	}
	if !filepath.IsAbs(run.Root) || !filepath.IsAbs(run.Gates) || run.Listing != "" && !filepath.IsAbs(run.Listing) {
		return nil, fmt.Errorf("%s needs absolute paths: %q, %q, %q", spec.ID, run.Root, run.Gates, run.Listing)
	}
	var argvs [][]string
	var extra []string
	var err error
	switch spec.ID {
	case "code-linter":
		argvs = codeLinter(spec, run)
	case "forbidden-constructs", "duplicate-blocks", "file-roles", "agent-docs-stable", "test-protection":
		argvs = shapeCheck(spec, run)
	case "swift-quality":
		argvs = swiftQuality(run)
	case "swift-compile":
		argvs = [][]string{script(run, "swift-compile-gate.py")}
	case "python-quality":
		argvs, err = pythonQuality(run)
	case "go-quality":
		argvs, err = goQuality(ctx, run)
	case "web-quality":
		argvs, err = webQuality(run.Root)
	case "rust-quality":
		argvs = rustQuality(run.Root)
	case "project-tests":
		extra = []string{"CI_SCOPE_BASE_SHA=" + run.Base, "CI_SCOPE_HEAD_SHA=" + run.Head}
		for _, step := range spec.Steps {
			argvs = append(argvs, []string{"/bin/sh", "-c", step.Command})
		}
	default:
		err = fmt.Errorf("unsupported executor adapter: %s", spec.ID)
	}
	if err == nil && len(argvs) == 0 { // it would pass without running anything
		err = fmt.Errorf("%s has no command to run", spec.ID)
	}
	if err != nil {
		return nil, err
	}
	commands := make([]Command, 0, len(argvs))
	for _, argv := range argvs {
		commands = append(commands, Command{Argv: argv, Extra: extra, Heavy: heavy(spec.ID, argv)})
	}
	return commands, nil
}

// heavy is the one rule for which commands build or run tests.
func heavy(check string, argv []string) bool {
	switch check {
	case "project-tests", "swift-compile":
		return true
	case "swift-quality":
		return argv[slices.Index(argv, "--stage")+1] != "format"
	case "rust-quality":
		return argv[1] == "clippy"
	case "web-quality": // the install and tsc; the other tools are started by path
		return slices.Contains([]string{"pnpm", "npm", "yarn", "node"}, argv[0])
	}
	return false
}

// script is a gate that is still Python; python3 comes from PATH.
func script(run Target, name string) []string {
	return []string{"python3", filepath.Join(run.Gates, "scripts", name), "--root", run.Root}
}

// lintMode: a local run (git hook) checks what is being committed, so old code that predates the project cannot block it.
func lintMode(event string) string {
	switch event {
	case gate.PullRequest, "merge_group":
		return "changed"
	case gate.Local:
		return "worktree"
	}
	return "all"
}

func codeLinter(spec Spec, run Target) [][]string {
	mode := lintMode(run.Event)
	argv := append(script(run, "code-linter.py"), "--mode", mode)
	if mode == "changed" {
		argv = append(argv, "--base", run.Base, "--head", run.Head)
	}
	argv = append(argv, "--config", spec.Config)
	if filepath.IsAbs(spec.Config) {
		argv = append(argv, "--trusted-config")
	}
	return [][]string{argv}
}

func shapeCheck(spec Spec, run Target) [][]string {
	var argv []string
	if name, python := gateScripts[spec.ID]; python {
		argv = script(run, name)
	} else {
		argv = append(goCommand(run.Gates, "gate", spec.ID), "--root", run.Root)
	}
	mode := gate.Committed
	if run.Event == gate.Local {
		mode = gate.Worktree
	}
	argv = append(argv, "--mode", "new", "--git-mode", mode, "--base", run.Base, "--head", run.Head)
	if spec.ID == "duplicate-blocks" {
		argv = append(argv, "--min-lines", "10", "--config", spec.Config)
	}
	if run.Listing != "" && spec.ID != "test-protection" { // it asks git for the changed files only
		argv = append(argv, "--files", run.Listing)
	}
	return [][]string{argv}
}

// goCommand is `ci-scope <arguments>` of the gates copy, which go builds once and keeps in its cache. The caller's Go
// settings are put aside: GOFLAGS=-n or a go.work above the copy would turn a gate into a pass.
func goCommand(gates string, arguments ...string) []string {
	return append([]string{
		"/usr/bin/env", "GOENV=off", "GOFLAGS=", "GOWORK=off", "GO111MODULE=on", "GOOS=", "GOARCH=",
		goProgram(goFolders(os.LookupEnv("PATH"))), "-C", gates, "tool", "ci-scope",
	}, arguments...)
}

// goFolders is more than PATH: a git hook started by an app has the short system PATH, without Homebrew.
func goFolders(path string, set bool) []string {
	if !set {
		path = "/bin:/usr/bin"
	}
	return append(filepath.SplitList(path), "/opt/homebrew/bin", "/usr/local/go/bin", "/usr/local/bin")
}

func goProgram(folders []string) string {
	for _, folder := range folders {
		if program, err := exec.LookPath(folder + "/go"); err == nil {
			return program
		}
	}
	return "go"
}

const skipFlag = "--ci-scope-skipped"

// skipped is a check with nothing to run. Whoever runs its command anyway sees why.
func skipped(reason string) [][]string {
	return [][]string{{"python3", "-c", "print('" + reason + "')", skipFlag, reason}}
}

// Skipped is the result of a check with nothing to run: skipped, not passed, so the server fails a required check that
// did not run.
func Skipped(id string, commands []Command) (result.Result, bool) {
	if len(commands) != 1 {
		return result.Result{}, false
	}
	argv := commands[0].Argv
	if len(argv) < 2 || argv[len(argv)-2] != skipFlag {
		return result.Result{}, false
	}
	return result.Result{ID: id, Status: result.Skipped, Detail: argv[len(argv)-1]}, true
}
