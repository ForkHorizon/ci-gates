// The four files CI Scope keeps in the hooks folder, read and written as one set.
package upgrade

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const marker = "ci-scope-managed-hook"

var (
	hookNames = []string{"pre-commit", "pre-push"}
	fileNames = append([]string{"ci-scope", "ci-scope-check"}, hookNames...)
)

// entry is one file exactly as it is: a link by its target, else its bytes and permissions.
type entry struct {
	link string
	data []byte
	mode fs.FileMode
}

// hookSet has an entry for each of fileNames that exists.
type hookSet map[string]entry

func (e entry) equal(other entry) bool {
	return e.link == other.link && e.mode == other.mode && bytes.Equal(e.data, other.data)
}

// readSet reads the files in folder; a folder that does not exist holds none.
func readSet(folder string) (hookSet, error) {
	set := hookSet{}
	for _, name := range fileNames {
		path := filepath.Join(folder, name)
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var read entry
		switch {
		case err != nil:
		case info.Mode()&fs.ModeSymlink != 0:
			read.link, err = os.Readlink(path)
		case info.Mode().IsRegular():
			read.mode = info.Mode().Perm()
			read.data, err = os.ReadFile(path)
		default:
			err = fmt.Errorf("%s is not a file", path)
		}
		if err != nil {
			return nil, err
		}
		set[name] = read
	}
	return set, nil
}

// put makes folder/name this entry in one step, or removes it when the set has none.
func (s hookSet) put(folder, name string) error {
	path := filepath.Join(folder, name)
	wanted, exists := s[name]
	if !exists {
		return removed(path)
	}
	// One fixed name, as only the holder of the lock writes: what a killed run left is replaced, not collected.
	partial := filepath.Join(folder, "."+name+".upgrade")
	if err := removed(partial); err != nil {
		return err
	}
	var err error
	if wanted.link != "" {
		err = os.Symlink(wanted.link, partial)
	} else {
		err = writeFile(partial, wanted.data, wanted.mode)
	}
	if err == nil {
		err = os.Rename(partial, path)
	}
	if err != nil {
		return errors.Join(err, removed(partial))
	}
	return nil
}

func writeFile(path string, data []byte, mode fs.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Chmod(mode), file.Sync(), file.Close())
}

func removed(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s hookSet) equal(other hookSet) bool { return len(s) == len(other) && s.mixOf(other, other) }

// mixOf says whether every file is the one of a or the one of b, as a switch between them leaves it when it is killed.
func (s hookSet) mixOf(a, b hookSet) bool {
	same := func(name string, other hookSet) bool {
		mine, here := s[name]
		theirs, there := other[name]
		return here == there && mine.equal(theirs)
	}
	for _, name := range fileNames {
		if !same(name, a) && !same(name, b) {
			return false
		}
	}
	return true
}

// programs are the files the hook scripts of this set need. Until task 266 a hook started ci-scope-check, which was
// Python and needed no ci-scope.
func (s hookSet) programs() []string {
	var names []string
	for _, hook := range hookNames {
		if !bytes.Contains(s[hook].data, []byte("$here/ci-scope-check")) {
			names = append(names, "ci-scope")
			continue
		}
		names = append(names, "ci-scope-check")
		if bytes.Contains(s["ci-scope-check"].data, []byte(goWrapperCall)) {
			names = append(names, "ci-scope")
		}
	}
	return names
}

// checks says whether hooks of this set in folder run a check: a hook whose program is missing runs none, silently.
func (s hookSet) checks(folder string) bool {
	for _, name := range append(s.programs(), hookNames...) {
		file, exists := s[name]
		mode := file.mode
		if file.link != "" {
			if info, err := os.Stat(absolute(folder, file.link)); err == nil && info.Mode().IsRegular() {
				mode = info.Mode()
			}
		}
		if !exists || mode&0o100 == 0 {
			return false
		}
	}
	return true
}

// order puts a program before the hooks that need it, and a ci-scope that they do not need last: it may be one without
// `check`, which the hooks that are there until then do need. So a check runs after every single step.
func (s hookSet) order() []string {
	for _, name := range s.programs() {
		if name == "ci-scope" {
			return fileNames
		}
	}
	return append(append([]string{}, fileNames[1:]...), "ci-scope")
}

// refuseForeign is the rule of install_hooks.py: only a file that CI Scope wrote is replaced. A link into bin is ours
// even when the binary there is broken or gone.
func refuseForeign(folder, bin string) error {
	for _, name := range fileNames {
		path := filepath.Join(folder, name)
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if link, err := os.Readlink(path); err == nil && strings.HasPrefix(absolute(folder, link), bin+"/") {
			continue
		}
		text, err := os.ReadFile(path)
		ours := false
		for _, phrase := range []string{marker, "install_hooks.py", "ci_scope_cli.py"} {
			ours = ours || bytes.Contains(text, []byte(phrase))
		}
		if err != nil || !ours {
			return fmt.Errorf("%s already exists and was not written by CI Scope; not overwriting it", path)
		}
	}
	return nil
}

func absolute(folder, link string) string {
	if filepath.IsAbs(link) {
		return filepath.Clean(link)
	}
	return filepath.Join(folder, link)
}
