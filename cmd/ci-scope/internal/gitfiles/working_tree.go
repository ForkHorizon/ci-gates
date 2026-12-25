// The working tree as a commit of it would be.
package gitfiles

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// WorkingTree is what `git commit -a` would commit now, so a file has the content it will have in the commit: after
// Git LFS and line endings. Git writes it to a temporary folder; the project's index and objects stay as they are.
// The caller calls remove when done with the tree.
func WorkingTree(ctx context.Context, root string) (tree Tree, remove func(), err error) {
	folder, err := os.MkdirTemp("", "ci-scope-tree-")
	if err != nil {
		return Tree{}, func() {}, err
	}
	remove = func() { _ = os.RemoveAll(folder) } // allow-no-ignored-error: a leftover in the temporary folder harms nothing
	paths, err := Git(ctx, root, "rev-parse", "--path-format=absolute", "--git-path", "index", "--git-path", "objects")
	if err != nil {
		return Tree{}, remove, err
	}
	index, objects, _ := strings.Cut(strings.TrimSuffix(paths, "\n"), "\n")
	tree.env = []string{
		"GIT_INDEX_FILE=" + filepath.Join(folder, "index"),
		"GIT_OBJECT_DIRECTORY=" + folder,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + `"` + escape.Replace(objects) + `"`, // quoted, a ":" does not end the path
	}
	if err = copyIndex(index, filepath.Join(folder, "index")); err != nil {
		return Tree{}, remove, err
	}
	add := []string{"-c", "core.safecrlf=false", "add", "--sparse"}
	if _, err = run(ctx, root, tree.env, "", append(add, "--update")...); err != nil {
		return Tree{}, remove, err
	}
	moved, err := movedSubmodules(ctx, root)
	if err == nil && len(moved) > 0 {
		_, err = run(ctx, root, tree.env, "", append(append(add, "--force", "--"), moved...)...)
	}
	if err != nil {
		return Tree{}, remove, err
	}
	id, err := run(ctx, root, tree.env, "", "write-tree")
	tree.id = strings.TrimSpace(id)
	return tree, remove, err
}

// movedSubmodules are the checked out submodules on another commit. `git add --update` leaves out those that the
// project's .gitmodules tells git to ignore.
func movedSubmodules(ctx context.Context, root string) ([]string, error) {
	listed, err := Git(ctx, root, "diff", "--raw", "--no-renames", "-z", "--ignore-submodules=none", "HEAD", "--")
	if err != nil {
		return nil, err
	}
	var moved []string
	for tokens := strings.Split(listed, "\x00"); len(tokens) > 1; tokens = tokens[2:] { // ":160000 160000 <id> <id> M"
		if !strings.Contains(tokens[0], " 160000 ") {
			continue
		}
		if info, err := os.Lstat(filepath.Join(root, tokens[1])); err == nil && info.IsDir() {
			moved = append(moved, tokens[1])
		}
	}
	return moved, nil
}

var escape = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// copyIndex keeps the time of the index: git looks again at every file changed at that time or later, and would take
// an edit made right after the last `git add` for an unchanged file. A project without an index has none to copy.
func copyIndex(from, to string) error {
	info, err := os.Stat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err = os.WriteFile(to, raw, 0o600); err != nil {
		return err
	}
	return os.Chtimes(to, info.ModTime(), info.ModTime())
}
