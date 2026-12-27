// The files of one run and what it adds to them, for the gates ported from Python: their git commands and the way they
// read the answers are kept as they were (task 270), so AddedLines, which sees more, is not used here.
package gitfiles

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// Project is shared by gates that run at the same time: each question is asked once, and nobody may change an answer.
type Project struct {
	Files func() ([]File, error)              // one name for each listed file, sorted
	Added func() (map[string]LineSet, error)  // the new lines of every changed file, by git's name
	New   func() (map[string]struct{}, error) // git's names of the added files

	root string
}

// File is a listed file: rules about folder and file names go by the name on the disk, findings and added lines by git's.
type File struct{ Name, Disk string }

// NewProject is for a run with this list of files; without one git is asked. In the working tree the changes are those since
// HEAD, whatever the base is.
func NewProject(ctx context.Context, root string, listed []string, changes Changes) *Project {
	asked := question{ctx: ctx, root: root, revision: "HEAD", limit: gitLimit}
	if changes.Committed {
		asked.revision = changes.Revision()
		if changes.Base == "" || changes.Head == "" || strings.HasPrefix(changes.Base, "-") {
			// git takes "" for HEAD and "-..." for an option: nothing would be new
			asked.wrong = errors.New("the commits to compare are not known")
		}
	}
	asked.untracked = sync.OnceValues(func() ([]string, error) {
		if changes.Committed {
			return nil, nil
		}
		return asked.names("ls-files", "--others", "--exclude-standard", "-z")
	})
	return &Project{
		root: root,
		Files: sync.OnceValues(func() ([]File, error) {
			names, err := Listed(ctx, root, listed)
			if err != nil {
				return nil, err
			}
			spelled := DiskSpelling(root)
			var files []File
			for _, name := range OnePerFile(names, spelled) {
				files = append(files, File{Name: name, Disk: spelled(name)})
			}
			return files, nil
		}),
		Added: sync.OnceValues(asked.addedLines),
		New:   sync.OnceValues(asked.newFiles),
	}
}

// Ext is the ending of the name on the disk, in lower case: "" for a name such as .ts.
func (f File) Ext() string { return Ext(f.Disk) }

// Ext is the ending of a file name in lower case.
func Ext(name string) string {
	return strings.ToLower(path.Ext(strings.TrimLeft(path.Base(name), ".")))
}

// Below says whether the file is in a folder with one of these names, at any depth.
func (f File) Below(folders []string) bool {
	parts := strings.Split(f.Disk, "/")
	return slices.ContainsFunc(parts[:len(parts)-1], func(part string) bool { return slices.Contains(folders, part) })
}

// Regular is those of the files that are on the disk, are no links and are not behind a linked folder.
func (p *Project) Regular(files []File) ([]File, error) {
	links := map[string]bool{".": false}
	var linked func(folder string) (bool, error)
	linked = func(folder string) (bool, error) {
		if found, known := links[folder]; known {
			return found, nil
		}
		found, err := linked(path.Dir(folder))
		if err == nil && !found {
			var info fs.FileInfo
			if info, err = os.Lstat(filepath.Join(p.root, folder)); err == nil {
				found = info.Mode()&fs.ModeSymlink != 0
			}
		}
		links[folder] = found
		return found, err
	}
	var regular []File
	for _, file := range files {
		is, err := isRegular(filepath.Join(p.root, file.Name))
		if err == nil && is {
			var behind bool
			behind, err = linked(path.Dir(file.Name))
			is = !behind
		}
		if err != nil {
			return nil, err
		}
		if is {
			regular = append(regular, file)
		}
	}
	return regular, nil
}

// Changed is the wanted files that Regular leaves and that have new lines, and the new lines of every file.
func (p *Project) Changed(wanted func(File) bool) ([]File, map[string]LineSet, error) {
	added, err := p.Added()
	if err != nil {
		return nil, nil, err
	}
	listed, err := p.Files()
	if err != nil {
		return nil, nil, err
	}
	var changed []File
	for _, file := range listed {
		if !added[file.Name].Empty() && wanted(file) {
			changed = append(changed, file)
		}
	}
	changed, err = p.Regular(changed)
	return changed, added, err
}

// Read is the text of a file; broken characters are U+FFFD.
func (p *Project) Read(file File) (string, error) {
	raw, err := os.ReadFile(filepath.Join(p.root, file.Name))
	return result.Decode(raw), err
}

// Size is the bytes of a file.
func (p *Project) Size(file File) (int64, error) {
	info, err := os.Stat(filepath.Join(p.root, file.Name))
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// isRegular is false for a link and for a path that is not there; any other trouble is an error, or a file nobody could
// look at would pass.
func isRegular(name string) (bool, error) {
	info, err := os.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ELOOP) {
		return false, nil
	}
	return err == nil && info.Mode().IsRegular(), err
}
