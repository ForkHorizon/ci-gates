// What a run writes: a line for each mutant and the summary, and which files it may write to.
package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// row is one mutant in the output, in the shape of mutate.py.
type row struct {
	File     string   `json:"file"`
	Line     int      `json:"line"`
	Kind     string   `json:"kind"`
	Before   string   `json:"before"`
	After    string   `json:"after"`
	KilledBy int      `json:"killed_by"`
	Tests    []string `json:"tests"`
	Seconds  float64  `json:"seconds"`
}

type totals struct{ killed, valid, notCompiled int }

func (t totals) summary(pkg string) string {
	share := "no share"
	if t.valid > 0 {
		share = fmt.Sprintf("%.1f%%", 100*float64(t.killed)/float64(t.valid))
	}
	return fmt.Sprintf("%s: %d/%d caught (%s), %d not compiled", pkg, t.killed, t.valid, share, t.notCompiled)
}

// checkOut refuses an output file inside the package, and one that exists: it may hold measurements nobody can repeat.
// An empty one is taken; it is returned.
func checkOut(out, dir string) (fs.FileInfo, error) {
	parent, err := filepath.EvalSymlinks(filepath.Dir(out))
	if err != nil {
		return nil, err
	}
	if parent, err = filepath.Abs(parent); err != nil {
		return nil, err
	}
	if within(parent, dir) {
		return nil, fmt.Errorf("--out %s is inside the package to change", out)
	}
	found, err := os.Lstat(out)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !found.Mode().IsRegular() || found.Size() > 0 {
		return nil, fmt.Errorf("--out %s exists: move or delete it first", out)
	}
	return found, nil
}

func within(folder, dir string) bool {
	for ; !sameFile(folder, dir); folder = filepath.Dir(folder) {
		if folder == filepath.Dir(folder) {
			return false
		}
	}
	return true
}

// createOut makes the output file. Whatever came there since checkOut saw empty, or nothing, is not touched.
func createOut(out string, empty fs.FileInfo) (*os.File, error) {
	if empty != nil {
		if found, err := os.Lstat(out); err == nil && os.SameFile(found, empty) && found.Size() == 0 {
			if err := os.Remove(out); err != nil {
				return nil, err
			}
		}
	}
	return os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o644)
}
