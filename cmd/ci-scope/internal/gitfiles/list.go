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
	"sync"
)

// List is every file git tracks or would add, NUL-separated. A failure is an error, never an empty list: with an empty
// list every gate would pass.
func List(ctx context.Context, root string) (string, error) {
	listed, err := inherited(ctx, root, "ls-files", "-co", "--exclude-standard", "-z")
	var silent silentError
	if errors.As(err, &silent) {
		err = fmt.Errorf("git ls-files exited with %d", silent.code())
	}
	if err != nil {
		return "", fmt.Errorf("cannot list the files of the repository: %w", err)
	}
	if listed != "" && !strings.HasSuffix(listed, "\x00") {
		return "", errors.New("the file list of git is cut short")
	}
	return listed, nil
}

// Listed is the run's file list, or git's own when there is none.
func Listed(ctx context.Context, root string, files []string) ([]string, error) {
	if len(files) > 0 {
		return files, nil
	}
	listed, err := List(ctx, root)
	return splitNames(listed), err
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
	folders, known := map[string]folder{}, map[string]string{}
	var spelled func(string) string
	spelled = func(name string) string {
		if found, ok := known[name]; ok {
			return found
		}
		parent, base := "", name
		if cut := strings.LastIndexByte(name, '/'); cut >= 0 {
			parent, base = spelled(name[:cut]), name[cut+1:]
		}
		entries, read := folders[parent]
		if !read {
			entries = entriesOf(filepath.Join(root, parent))
			folders[parent] = entries
		}
		known[name] = path.Join(parent, entries.spelling(filepath.Join(root, parent), base))
		return known[name]
	}
	return spelled
}

// folder is the entries of a folder: their names, and what the disk says about each.
type folder struct {
	names map[string]struct{}
	infos func() []fs.FileInfo
}

// entriesOf asks the disk about every entry once at most, however many names of the folder are looked up.
func entriesOf(name string) folder {
	entries, _ := os.ReadDir(name) // allow-no-ignored-error: deleted, or not a folder any more
	names := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		names[entry.Name()] = struct{}{}
	}
	return folder{names, sync.OnceValue(func() []fs.FileInfo {
		found := make([]fs.FileInfo, 0, len(entries))
		for _, entry := range entries {
			if info, err := entry.Info(); err == nil {
				found = append(found, info)
			}
		}
		return found
	})}
}

// spelling is the folder's entry that the disk opens for a name. The standard library cannot compare Unicode forms, so
// the disk is asked which entry it is.
func (f folder) spelling(place, name string) string {
	if _, listed := f.names[name]; listed {
		return name
	}
	file, err := os.Lstat(filepath.Join(place, name))
	if err != nil {
		return name
	}
	var found []string
	for _, entry := range f.infos() {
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
