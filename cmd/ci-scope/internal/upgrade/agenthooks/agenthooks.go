// Package agenthooks registers the ci-scope hooks and instructions in the owner's personal Claude Code and Codex
// settings, or removes them: a port of scripts/hooks_installer/install_agent_hooks.py that writes the same bytes
// (task 386). Prepare reads and decides everything, Apply writes. It imports no other internal package.
package agenthooks

import (
	"errors"
	"fmt"
	"io"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const instructions = "Pull requests in ForkHorizon repositories are checked by CI Scope. After pushing, run `ci-scope wait` from the\n" +
	"repository (Bash timeout 600000 ms) and act on its `next:` line. Never ask the user to watch a check or restart" +
	" one; `ci-scope rerun` restarts it when the\n" +
	"`next:` line allows. A FAILED verdict is fixed with a commit, not a rerun.\n"

const codexTrust = "Codex runs new or changed hooks only after you trust them: open /hooks in Codex and review the" +
	" ci-scope ones and any listed as changed."

// Options is everything the installer takes from outside; the package itself reads no environment.
type Options struct {
	Home      string              // the home folder, absolute
	CLI       string              // ci-scope in the hooks folder; "" is the one in Home's default hooks folder
	Dir       string              // the current folder, absolute; a relative CLI or variable starts there
	Getenv    func(string) string // CLAUDE_CONFIG_DIR and CODEX_HOME
	Uninstall bool                // remove our entries and block instead; the files stay, even the ones we created

	now func() time.Time // the time in a backup's name; nil is the clock
}

// client is one program whose settings get the hooks: its folder in the home, the variable that moves the folder, the
// file with the hooks, the file with the instructions.
type client struct {
	folder, variable, settings, notes string
	hooks                             func(cli string) *object
}

var clients = []client{
	{".claude", "CLAUDE_CONFIG_DIR", "settings.json", "CLAUDE.md", claudeHooks},
	{".codex", "CODEX_HOME", "hooks.json", "AGENTS.md", codexHooks},
}

// Prepare reads and checks every file and decides every change. It writes nothing, so after an error all files are
// as they were.
func Prepare(options Options) (*Plan, error) {
	if !filepath.IsAbs(options.Home) || !filepath.IsAbs(options.Dir) {
		return nil, errors.New("the home folder and the current folder must be absolute paths")
	}
	home := cleanPath(options.Home)
	cli := join(home, ".config/ci-scope/hooks/ci-scope")
	if options.CLI != "" {
		cli = join(options.Dir, options.CLI)
	}
	plan := &Plan{disk: realDisk}
	if options.now != nil {
		plan.disk.now = options.now
	}
	for _, c := range clients {
		folder := join(home, c.folder)
		if err := c.checkNotMoved(options, folder); err != nil {
			return nil, err
		}
		if !isFolder(folder) {
			plan.skipped = append(plan.skipped, "~/"+c.folder+" not found: skipped")
			continue
		}
		wanted, body := c.hooks(surrogateEscape(cli)), instructions
		if options.Uninstall {
			wanted, body = &object{}, ""
		}
		if err := plan.addSettings(join(folder, c.settings), wanted); err != nil {
			return nil, err
		}
		if err := plan.addBlock(join(folder, c.notes), body); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

// checkNotMoved refuses when the client's variable names another folder: the owner would not expect an edit here.
func (c client) checkNotMoved(options Options, folder string) error {
	moved := options.Getenv(c.variable)
	if moved == "" {
		return nil
	}
	moved, err := expandUser(cleanPath(moved), options.Home)
	if err != nil {
		return err
	}
	if resolve(join(options.Dir, moved)) != resolve(folder) {
		return fmt.Errorf("%s is set; this installer writes only ~/%s; not changing anything", c.variable, c.folder)
	}
	return nil
}

// expandUser replaces a leading ~ or ~name with that home folder.
func expandUser(path, home string) (string, error) {
	first, rest, _ := strings.Cut(path, "/")
	if !strings.HasPrefix(first, "~") {
		return path, nil
	}
	if first != "~" {
		account, err := user.Lookup(first[1:])
		if err != nil {
			return "", fmt.Errorf("cannot find the home folder of %s", first)
		}
		home = account.HomeDir
	}
	return join(home, rest), nil
}

// Run does the whole --agents (or --agents --uninstall) step: it prints what was done, or `<command>: <reason>` on
// stderr, and returns the exit code.
func Run(options Options, command string, stdout, stderr io.Writer) int {
	plan, err := Prepare(options)
	if err == nil {
		err = plan.Apply()
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%s: %v\n", command, err)
		return 2
	}
	for _, line := range plan.Lines() {
		_, _ = fmt.Fprintln(stdout, line)
	}
	return 0
}

// Lines is what to print once Apply has succeeded.
func (p *Plan) Lines() []string {
	lines, codex := slices.Clone(p.skipped), false
	for _, change := range p.changes {
		lines = append(lines, "updated "+change.Path)
		codex = codex || slices.Contains(strings.Split(change.Path, "/"), ".codex")
	}
	if len(p.changes) == 0 {
		lines = append(lines, "nothing to change")
	}
	if codex {
		lines = append(lines, codexTrust)
	}
	return lines
}
