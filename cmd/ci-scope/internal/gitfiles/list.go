// The files of a project as git lists them, and how the disk spells their names.
package gitfiles

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// List is every file git tracks or would add, NUL-separated. A failure is an error, never an empty list: with an empty
// list every gate would pass.
func List(ctx context.Context, root string) (string, error) {
	listed, err := Git(ctx, root, "ls-files", "-co", "--exclude-standard", "-z")
	var silent silentError
	if errors.As(err, &silent) {
		err = fmt.Errorf("git ls-files exited with %d", silent.code())
	}
	if err != nil {
		return "", fmt.Errorf("cannot list the files of the repository: %w", err)
	}
	return listed, nil
}

// Listed is the paths in the run's listing file, or in git's own list when there is none.
func Listed(ctx context.Context, root, listing string) ([]string, error) {
	if listing == "" {
		listed, err := List(ctx, root)
		return splitNames(listed), err
	}
	raw, err := os.ReadFile(listing)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(string(raw), "\x00") {
		return nil, fmt.Errorf("the file list %s is empty or cut short", listing)
	}
	return splitNames(string(raw)), nil
}

func splitNames(listed string) []string {
	return strings.FieldsFunc(listed, func(r rune) bool { return r == 0 })
}

// OnePerFile is the names, sorted, with one for each file: the Mac's disk ignores letter case and Unicode form, so git
// can list one file twice. The name on the disk wins, else the last one: git writes files in list order, so the text on
// the disk is that one's.
func OnePerFile(names []string, spelled func(string) string) []string {
	kept := map[string]string{}
	for _, name := range slices.Sorted(slices.Values(names)) {
		if key := spelled(name); kept[key] != key {
			kept[key] = name
		}
	}
	return slices.Sorted(maps.Values(kept))
}

// DiskSpelling gives how the disk spells a listed path, folders included; a path that is not on the disk stays as it
// is. Rules about folder and file names go by this spelling: git may say build/ for the folder Build/.
func DiskSpelling(root string) func(string) string {
	folders, known := map[string][]fs.FileInfo{}, map[string]string{}
	var spelled func(string) string
	spelled = func(name string) string {
		if found, ok := known[name]; ok {
			return found
		}
		folder, base := "", name
		if cut := strings.LastIndexByte(name, '/'); cut >= 0 {
			folder, base = spelled(name[:cut]), name[cut+1:]
		}
		entries, read := folders[folder]
		if !read {
			entries = entriesOf(filepath.Join(root, folder))
			folders[folder] = entries
		}
		known[name] = path.Join(folder, entryName(filepath.Join(root, folder), base, entries))
		return known[name]
	}
	return spelled
}

// entriesOf asks the disk about every entry once, however many names of the folder are looked up.
func entriesOf(folder string) []fs.FileInfo {
	entries, _ := os.ReadDir(folder) // allow-no-ignored-error: deleted, or not a folder any more
	found := make([]fs.FileInfo, 0, len(entries))
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil {
			found = append(found, info)
		}
	}
	return found
}

// entryName is the folder's entry that the disk opens for a name. The standard library cannot compare Unicode forms, so
// the disk is asked which entry it is.
func entryName(folder, name string, entries []fs.FileInfo) string {
	if slices.ContainsFunc(entries, func(entry fs.FileInfo) bool { return entry.Name() == name }) {
		return name
	}
	file, err := os.Lstat(filepath.Join(folder, name))
	if err != nil {
		return name
	}
	var found []string
	for _, entry := range entries {
		if !os.SameFile(entry, file) {
			continue
		}
		if strings.EqualFold(entry.Name(), name) {
			return entry.Name()
		}
		found = append(found, entry.Name())
	}
	if len(found) != 1 { // hard links: a wrong guess would drop one of them from the list, so it stays a name of its own
		return name
	}
	return found[0]
}

// silentError is a git command that failed and did not say why.
type silentError struct{ *exec.ExitError }

func (silentError) Error() string { return "git command failed" }

// code is the exit code as Python has it: -9 when a SIGKILL ended git.
func (e silentError) code() int {
	if signal := signalOf(e.ExitError); signal != 0 {
		return -int(signal)
	}
	return e.ExitCode()
}
