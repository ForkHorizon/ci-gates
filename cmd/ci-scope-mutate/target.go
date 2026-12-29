// The package to measure: its files as the build sees them, and the lock on its checkout.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// listed is what go list says about a package.
type listed struct {
	Dir, ImportPath, Name string
	GoFiles, CgoFiles     []string
	Module                struct{ Dir string }
	DepOnly               bool
}

func (l listed) files() []string { return slices.Concat(l.GoFiles, l.CgoFiles) }

// target is an opened package.
type target struct {
	files    []*source
	packages map[string]listed // it and all it imports, by import path
	kept     vault
}

// open finds the files the build uses and locks the module: a second run in the same checkout would test the
// mutants of the first. The lock ends with the process. The folder is what the tests run in. What a killed run left
// is looked for before go reads the package: a half-written mutant may not even parse. notes gets what a person should
// know about it.
func open(ctx context.Context, pkg string, notes io.Writer) (string, target, func(), error) {
	root, err := moduleRoot(pkg)
	if err != nil {
		return "", target{}, nil, fmt.Errorf("no Go package in %s: %w", pkg, err)
	}
	module, err := os.Open(root)
	if err != nil {
		return "", target{}, nil, err
	}
	unlock := func() { // closing is not enough: a process just being started elsewhere shares the open folder
		_ = syscall.Flock(int(module.Fd()), syscall.LOCK_UN)
		_ = module.Close()
	}
	if err := syscall.Flock(int(module.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = module.Close()
		return "", target{}, nil, fmt.Errorf("another run is changing files in %s: %w", root, err)
	}
	var found listed
	var opened target
	if opened.kept, err = newVault(root); err == nil {
		err = opened.kept.check(notes)
	}
	if err == nil {
		err = useSavedWorkFolder(ctx, root)
	}
	if err == nil {
		if found, opened.packages, err = list(ctx, pkg); err != nil {
			err = fmt.Errorf("no Go package in %s: %w", pkg, err)
		}
	}
	if err == nil && !sameFile(root, found.Module.Dir) {
		err = fmt.Errorf("go takes %s to be in the module %q, not in %s", pkg, found.Module.Dir, root)
	}
	if err == nil {
		opened.files, err = read(found)
	}
	if err != nil {
		unlock()
		return "", target{}, nil, err
	}
	return found.Dir, opened, unlock, nil
}

// moduleRoot is the nearest folder with a go.mod.
func moduleRoot(pkg string) (string, error) {
	dir, err := filepath.Abs(pkg)
	if err != nil {
		return "", err
	}
	for {
		if found, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil && found.Mode().IsRegular() {
			return dir, nil
		}
		if dir == filepath.Dir(dir) {
			return "", errors.New("no go.mod in it or above it")
		}
		dir = filepath.Dir(dir)
	}
}

// sameFile compares files, not names: the disk may not tell upper from lower case.
func sameFile(one, other string) bool {
	first, err := os.Stat(one)
	if err != nil {
		return false
	}
	second, err := os.Stat(other)
	return err == nil && os.SameFile(first, second)
}

// list asks go for the package in the folder pkg and for the packages it imports.
func list(ctx context.Context, pkg string) (listed, map[string]listed, error) {
	work, removeWork, err := workFolder()
	if err != nil {
		return listed{}, nil, err
	}
	defer removeWork()
	command := goCommand(ctx, pkg, "list", "-deps", "-json=Dir,ImportPath,Name,GoFiles,CgoFiles,Module,DepOnly", ".")
	command.Env = append(command.Environ(), "GOTMPDIR="+work)
	output, err := command.Output()
	if err != nil {
		return listed{}, nil, reason(err)
	}
	var found listed
	packages := map[string]listed{}
	for lines := json.NewDecoder(bytes.NewReader(output)); lines.More(); {
		var one listed
		if err := lines.Decode(&one); err != nil {
			return listed{}, nil, err
		}
		packages[one.ImportPath] = one
		if !one.DepOnly {
			found = one
		}
	}
	return found, packages, nil
}

// reason is what a go command that failed wrote about it, if anything.
func reason(err error) error {
	var failure *exec.ExitError
	if errors.As(err, &failure) && len(failure.Stderr) > 0 {
		return errors.New(strings.TrimSpace(string(failure.Stderr)))
	}
	return err
}

func read(found listed) ([]*source, error) {
	var files []*source
	for _, name := range found.files() {
		path := filepath.Join(found.Dir, name)
		text, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		relative, err := filepath.Rel(found.Module.Dir, path)
		if err != nil {
			return nil, err
		}
		files = append(files, &source{path, filepath.ToSlash(relative), string(text)})
	}
	return files, nil
}
