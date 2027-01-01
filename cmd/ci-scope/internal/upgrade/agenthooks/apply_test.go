// Writing the plan: backups first, files that changed under the installer, and failures halfway.
package agenthooks

import (
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

var errDisk = errors.New("disk full")

func TestABackupIsNamedByTheClock(t *testing.T) {
	t.Parallel()
	h := newHome(t, map[string]string{".claude/settings.json": "{}"})
	start := time.Now().Truncate(time.Second)
	h.install()
	names, err := filepath.Glob(filepath.Join(h.path, ".claude/*backup*"))
	check(t, err)
	match := regexp.MustCompile(`/settings\.json\.ci-scope-backup-(\d{8}-\d{6})$`).FindStringSubmatch(strings.Join(names, "|"))
	if match == nil {
		t.Fatalf("the backups are %q", names)
	}
	if stamp, err := time.ParseInLocation("20060102-150405", match[1], time.Local); err != nil || stamp.Before(start) || stamp.After(time.Now()) {
		t.Errorf("the backup is from %v, %v", stamp, err)
	}
}

func TestEveryBackupExistsBeforeTheFirstWriteAndARerunRecovers(t *testing.T) {
	t.Parallel()
	h := newHome(t, map[string]string{".claude/settings.json": `{"theme": "dark"}`, ".claude/CLAUDE.md": "mine\n", ".codex/AGENTS.md": ""})
	before := snapshot(t, h.path)
	plan := h.prepare(h.options())
	plan.disk.write = func(string, string) error { return errDisk }
	if err := plan.Apply(); !errors.Is(err, errDisk) {
		t.Fatalf("the failed write gave %v", err)
	}
	equalLists(t, h.backups(), ".claude/CLAUDE.md", ".claude/settings.json", ".codex/AGENTS.md")
	after := snapshot(t, h.path)
	for path, text := range after {
		if name, _, backup := strings.Cut(path, ".ci-scope-backup-"); backup && text != before[name] {
			t.Errorf("the backup of %s holds %q", name, text)
		}
	}
	maps.DeleteFunc(after, func(path, _ string) bool { return strings.Contains(path, "backup") })
	compare(t, after, before)
	h.install()
	if got := h.commands(".claude/settings.json", "Stop"); len(got) != 1 {
		t.Errorf("after the rerun Stop has %q", got)
	}
	if got := h.backups(); len(got) != 6 {
		t.Errorf("the second run backs up again under a new name: %q", got)
	}
}

func TestAFailedSecondWriteLeavesTheRestAndARerunConverges(t *testing.T) {
	t.Parallel()
	h := newHome(t, map[string]string{".claude/settings.json": "{}", ".claude/CLAUDE.md": "mine\n"})
	plan, calls := h.prepare(h.options()), 0
	plan.disk.write = func(path, text string) error {
		if calls++; calls == 2 {
			return errDisk
		}
		return writeAtomic(path, text)
	}
	if err := plan.Apply(); !errors.Is(err, errDisk) || calls != 2 {
		t.Fatalf("%d writes, then %v", calls, err)
	}
	if got := h.read(".claude/CLAUDE.md"); got != "mine\n" {
		t.Errorf("CLAUDE.md is %q", got)
	}
	h.install()
	first := snapshot(t, h.path)
	h.install()
	compare(t, snapshot(t, h.path), first)
	if got := h.commands(".claude/settings.json", "Stop"); len(got) != 1 {
		t.Errorf("Stop has %q", got)
	}
}

func TestABackupThatFailsIsRemovedAndNothingIsWritten(t *testing.T) {
	t.Parallel()
	h := newHome(t, map[string]string{".claude/settings.json": `{"env": {"X": "y"}}`})
	check(t, os.Chmod(filepath.Join(h.path, ".claude/settings.json"), 0o600))
	before := snapshot(t, h.path)
	plan := h.prepare(h.options())
	plan.disk.sync = func(file *os.File) error {
		info, err := file.Stat()
		check(t, err)
		if info.Mode().Perm() != 0o600 {
			t.Errorf("the copy of a private file has mode %v while it is written", info.Mode())
		}
		return syscall.EIO
	}
	if err := plan.Apply(); errorText(err) != "[Errno 5] Input/output error" {
		t.Errorf("the failed backup gave %v", err)
	}
	compare(t, snapshot(t, h.path), before)
}

func TestTooManyBackupsInOneSecondChangeNothing(t *testing.T) {
	t.Parallel()
	h := newHome(t, map[string]string{".claude/settings.json": "{}"})
	path := filepath.Join(h.path, ".claude/settings.json")
	for range 100 {
		check(t, realDisk.backup(path, "x"))
	}
	before := snapshot(t, h.path)
	if _, last := before[".claude/settings.json.ci-scope-backup-x-99"]; !last || len(before) != 103 {
		t.Errorf("%d files and folders after 100 backups", len(before))
	}
	if err := realDisk.backup(path, "x"); errorText(err) != "too many backups of "+path+" in one second" {
		t.Errorf("the next backup gave %v", err)
	}
	compare(t, snapshot(t, h.path), before)
}

func TestAFileThatChangedAfterTheCheckIsNotOverwritten(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(h home) error{
		"changed": func(h home) error {
			return os.WriteFile(filepath.Join(h.path, ".codex/hooks.json"), []byte(`{"mine": 1}`), 0o644)
		},
		"created": func(h home) error {
			return os.WriteFile(filepath.Join(h.path, ".codex/AGENTS.md"), nil, 0o644)
		},
		"removed": func(h home) error { return os.Remove(filepath.Join(h.path, ".codex/hooks.json")) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHome(t, map[string]string{".claude/settings.json": "{}", ".codex/hooks.json": "{}"})
			plan := h.prepare(h.options())
			check(t, change(h))
			before := snapshot(t, h.path)
			err := plan.Apply()
			if !strings.HasSuffix(errorText(err), " changed after it was checked; it was left as it is, run the installer again") {
				t.Errorf("the changed file gave %v", err)
			}
			compare(t, snapshot(t, h.path), before)
		})
	}
}

func TestAWriteReplacesTheFileInOneStep(t *testing.T) {
	t.Parallel()
	h := newHome(t, map[string]string{".claude/settings.json": "old"})
	path := filepath.Join(h.path, ".claude/settings.json")
	reader, err := os.Open(path)
	check(t, err)
	defer func() { check(t, reader.Close()) }()
	check(t, writeAtomic(path, "new"))
	if data, err := io.ReadAll(reader); err != nil || string(data) != "old" {
		t.Errorf("a program that reads the file meanwhile gets %q, %v", data, err)
	}
	check(t, writeAtomic(filepath.Join(h.path, ".claude/sub/new.json"), "x"))
	compare(t, snapshot(t, h.path), map[string]string{".claude": "dir -rwxr-xr-x", ".codex": "dir -rwxr-xr-x", ".claude/sub": "dir -rwxr-xr-x",
		".claude/settings.json": "-rw-r--r--\nnew", ".claude/sub/new.json": "-rw-r--r--\nx"})
}

func TestAWriteThatFailsLeavesNoTemporaryFile(t *testing.T) {
	t.Parallel()
	h := newHome(t, nil)
	check(t, os.MkdirAll(filepath.Join(h.path, ".claude/settings.json/full"), 0o755))
	before := snapshot(t, h.path)
	path := filepath.Join(h.path, ".claude/settings.json")
	err := writeAtomic(path, "{}") // a file cannot take the place of a folder
	if got := errorText(err); !strings.HasPrefix(got, "[Errno 17] File exists: '"+h.path+"/.claude/.settings.json.") || !strings.HasSuffix(got, ".tmp' -> '"+path+"'") {
		t.Errorf("the failed rename gave %q", got)
	}
	compare(t, snapshot(t, h.path), before)
}
