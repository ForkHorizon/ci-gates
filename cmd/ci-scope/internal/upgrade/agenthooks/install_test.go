// What the golden homes cannot show: the plan itself, and edits between two runs. The cases are those of Python's tests/installer/test_install_agent_hooks*.py.
package agenthooks

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// home is a temporary home with both client folders.
type home struct {
	t    *testing.T
	path string
}

func newHome(t *testing.T, files map[string]string) home {
	t.Helper()
	h := home{t, tempFolder(t)}
	for _, folder := range []string{".claude", ".codex"} {
		check(t, os.Mkdir(filepath.Join(h.path, folder), 0o755))
	}
	for name, text := range files {
		h.write(name, text)
	}
	return h
}

func (h home) write(name, text string) {
	h.t.Helper()
	check(h.t, os.WriteFile(filepath.Join(h.path, name), []byte(text), 0o644))
}

func (h home) read(name string) string {
	h.t.Helper()
	data, err := os.ReadFile(filepath.Join(h.path, name))
	check(h.t, err)
	return string(data)
}

func (h home) options() Options {
	return Options{Home: h.path, Dir: h.path, Getenv: func(string) string { return "" }}
}

func (h home) prepare(options Options) *Plan {
	h.t.Helper()
	plan, err := Prepare(options)
	check(h.t, err)
	return plan
}

func (h home) install() {
	h.t.Helper()
	check(h.t, h.prepare(h.options()).Apply())
}

func (h home) uninstall() {
	h.t.Helper()
	options := h.options()
	options.Uninstall = true
	check(h.t, h.prepare(options).Apply())
}

// commands are the commands of one event, in order.
func (h home) commands(name, event string) (found []string) {
	h.t.Helper()
	value, err := decodeJSON(h.read(name))
	check(h.t, err)
	document, _ := value.(*object)
	hooks, _ := document.get("hooks").(*object)
	groups, _ := hooks.get(event).([]any)
	for _, entry := range groups {
		fields, _ := entry.(*object)
		handlers, _ := fields.get("hooks").([]any)
		for _, hook := range handlers {
			fields, _ := hook.(*object)
			command, _ := fields.get("command").(string)
			found = append(found, command)
		}
	}
	return found
}

// backups are the names of all backups, with the time left out.
func (h home) backups() (names []string) {
	h.t.Helper()
	for path := range snapshot(h.t, h.path) {
		if name, _, found := strings.Cut(path, ".ci-scope-backup-"); found {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func equalLists(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestPrepareWritesNothingAndListsEveryChange(t *testing.T) {
	t.Parallel()
	h := newHome(t, map[string]string{".claude/settings.json": "{}", ".codex/AGENTS.md": "mine\n"})
	before := snapshot(t, h.path)
	plan := h.prepare(h.options())
	compare(t, snapshot(t, h.path), before)
	var paths []string
	for _, change := range plan.Changes() {
		name := strings.TrimPrefix(change.Path, h.path+"/")
		paths = append(paths, name)
		if text, existed := before[name]; existed != change.Existed || existed && !strings.HasSuffix(text, "\n"+change.Old) {
			t.Errorf("%s: existed %v with %q", name, change.Existed, change.Old)
		}
	}
	equalLists(t, paths, ".claude/settings.json", ".claude/CLAUDE.md", ".codex/hooks.json", ".codex/AGENTS.md")
	check(t, plan.Apply())
	for _, change := range plan.Changes() {
		if h.read(strings.TrimPrefix(change.Path, h.path+"/")) != change.New {
			t.Errorf("%s is not what the plan said", change.Path)
		}
	}
	equalLists(t, plan.Lines(), "updated "+h.path+"/.claude/settings.json", "updated "+h.path+"/.claude/CLAUDE.md",
		"updated "+h.path+"/.codex/hooks.json", "updated "+h.path+"/.codex/AGENTS.md", codexTrust)
}

func TestTheTrustLineIsForCodexOnly(t *testing.T) {
	t.Parallel()
	h := newHome(t, nil)
	check(t, os.Remove(filepath.Join(h.path, ".codex")))
	equalLists(t, h.prepare(h.options()).Lines(), "~/.codex not found: skipped",
		"updated "+h.path+"/.claude/settings.json", "updated "+h.path+"/.claude/CLAUDE.md")
}

func TestAReinstallKeepsOurGroupWhereItWas(t *testing.T) {
	t.Parallel()
	h := newHome(t, nil)
	h.install()
	text := h.read(".codex/hooks.json")
	end := strings.LastIndex(text, "\n    ]")
	h.write(".codex/hooks.json", text[:end]+`, {"hooks": [{"type": "command", "command": "theirs.sh"}]}`+text[end:])
	options := h.options()
	options.CLI = "/moved/hooks/ci-scope"
	check(t, h.prepare(options).Apply())
	equalLists(t, h.commands(".codex/hooks.json", "Stop"), "/moved/hooks/ci-scope hook stop --agent codex", "theirs.sh")
}

func TestUninstallAfterAManualEditRemovesOnlyOurs(t *testing.T) {
	t.Parallel()
	h := newHome(t, map[string]string{".claude/CLAUDE.md": "mine\n"})
	h.install()
	edited := strings.Replace(h.read(".claude/CLAUDE.md"), "act on its", "ALWAYS act on its", 1)
	h.write(".claude/CLAUDE.md", "edited before\n"+edited+"added after\n")
	text := h.read(".claude/settings.json")
	end := strings.LastIndex(text, "\n    ]")
	h.write(".claude/settings.json", text[:end]+`, {"hooks": [{"command": "late.sh"}]}]}, "model": "opus"}`)
	h.uninstall()
	if got := h.read(".claude/CLAUDE.md"); got != "edited before\nmine\n\nadded after\n" {
		t.Errorf("the notes are %q", got)
	}
	want := "{\n  \"hooks\": {\n    \"Stop\": [\n      {\n        \"hooks\": [\n          {\n            \"command\": \"late.sh\"\n" +
		"          }\n        ]\n      }\n    ]\n  },\n  \"model\": \"opus\"\n}\n"
	if got := h.read(".claude/settings.json"); got != want {
		t.Errorf("the settings are %s", got)
	}
}

func TestUninstallCreatesNoFile(t *testing.T) {
	t.Parallel()
	h := newHome(t, nil)
	h.uninstall()
	compare(t, snapshot(t, h.path), map[string]string{".claude": "dir -rwxr-xr-x", ".codex": "dir -rwxr-xr-x"})
	h.install()
	check(t, os.Remove(filepath.Join(h.path, ".claude/CLAUDE.md")))
	h.uninstall()
	if exists(filepath.Join(h.path, ".claude/CLAUDE.md")) {
		t.Error("uninstall created the notes")
	}
	if got := h.read(".claude/settings.json"); got != "{}\n" {
		t.Errorf("the settings we created stay, with nothing of ours: %q", got)
	}
}

func TestFoldersThatCannotBeUsedAreRefused(t *testing.T) {
	t.Parallel()
	h := newHome(t, nil)
	before := snapshot(t, h.path)
	relative := "the home folder and the current folder must be absolute paths"
	for _, row := range []struct {
		home, dir, variable, want string
	}{
		{"", h.path, "", relative},
		{h.path, "here", "", relative},
		{h.path, h.path, "~no-such-account/x", "cannot find the home folder of ~no-such-account"},
	} {
		options := Options{Home: row.home, Dir: row.dir, Getenv: func(string) string { return row.variable }}
		if plan, err := Prepare(options); plan != nil || errorText(err) != row.want {
			t.Errorf("got %v, want %s", err, row.want)
		}
	}
	compare(t, snapshot(t, h.path), before)
}
