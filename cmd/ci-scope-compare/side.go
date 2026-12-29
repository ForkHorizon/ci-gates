// One side of a comparison: a fresh checkout, home and temporary folder, always at the same paths, and one run in them.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
)

// machine is what every comparison uses.
type machine struct {
	o     options
	work  string // the temporary folder of the whole tool, without links
	self  string // this program, which the stand-ins call
	stubs stubRules
	real  map[string]string
}

func newMachine(o options, stubs stubRules) (*machine, error) {
	m := &machine{o: o, stubs: stubs, real: map[string]string{}}
	var err error
	if m.self, err = os.Executable(); err != nil {
		return nil, err
	}
	for _, name := range []string{"git", "gofmt", "go", "lsof"} {
		path, err := exec.LookPath(name)
		if err != nil {
			return nil, err
		}
		if m.real[name], err = filepath.Abs(path); err != nil {
			return nil, err
		}
	}
	m.real["python3"] = o.python
	for _, needed := range []string{o.newBin, filepath.Join(o.oldGates, oldProgram)} {
		if info, err := os.Stat(needed); err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a file", needed)
		}
	}
	// A result cuts long texts, so the path has the same length in every run; that of os.MkdirTemp has not.
	folder := filepath.Join(os.TempDir(), fmt.Sprintf("ci-scope-compare-%016x", rand.Uint64()))
	if err := os.Mkdir(folder, 0o700); err != nil {
		return nil, err
	}
	m.work, err = filepath.EvalSymlinks(folder)
	return m, err
}

const oldProgram = "scripts/ci_scope_cli.py"

// slot is where the comparisons of one worker run, one after another, until one leaves something behind. Its name always
// has the same length: a result cuts long texts, so a longer path would show other ones.
type slot struct {
	*machine
	folder, bin, home, tmp, log string
	current                     string // the file with the number of the side that runs; none runs without it
	sides                       int
	copied                      string // the contents of the gates
}

func (m *machine) slot(number int) (*slot, error) {
	s := &slot{machine: m, folder: filepath.Join(m.work, fmt.Sprintf("%06d", number))}
	s.bin, s.home, s.tmp = filepath.Join(s.folder, "bin"), filepath.Join(s.folder, "home"), filepath.Join(s.folder, "tmp")
	s.log, s.current = filepath.Join(s.folder, "calls.jsonl"), filepath.Join(s.folder, "side")
	if err := os.Mkdir(s.folder, 0o700); err != nil { // nobody else's
		return nil, err
	}
	return s, s.clear()
}

func (s *slot) gates() string { return filepath.Join(s.home, ".ci-scope", "gates") }

// tools fills the folder that is first on PATH. A side may change what it finds there, so each gets a new one.
func (s *slot) tools() error {
	for _, name := range []string{"git", "gofmt"} {
		if err := os.Symlink(s.real[name], filepath.Join(s.bin, name)); err != nil {
			return err
		}
	}
	injected := slices.Clone(s.stubs.Injections[s.o.inject])
	for at := range injected {
		injected[at].Injected = true
	}
	given := orders{
		Rules: slices.Concat(s.stubs.Real, injected, s.stubs.Rules),
		Real:  s.real, Gates: s.gates(), Log: s.log, Side: s.current, Within: s.folder,
	}
	raw, err := json.Marshal(given)
	if err != nil {
		return err
	}
	path := filepath.Join(s.folder, "orders.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return err
	}
	for _, tool := range s.stubs.Tools {
		text := "#!/bin/sh\nexec " + quote(s.self) + " stub " + quote(path) + " " + tool + ` "$@"` + "\n"
		if err := os.WriteFile(filepath.Join(s.bin, tool), []byte(text), 0o700); err != nil {
			return err
		}
	}
	return nil
}

// clear makes the slot as it was before the first side: nothing in it is kept but the gates, and those only unchanged.
func (s *slot) clear() error {
	aside := s.folder + ".gates"
	if err := removeAll(aside); err != nil {
		return err
	}
	if same, err := contents(s.gates()); err == nil && same == s.copied {
		if err := os.Rename(s.gates(), aside); err != nil {
			return err
		}
	}
	if err := removeAll(s.folder); err != nil {
		return err
	}
	for _, folder := range []string{s.bin, s.tmp, filepath.Dir(s.gates())} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			return err
		}
	}
	if err := os.Rename(aside, s.gates()); errors.Is(err, fs.ErrNotExist) {
		// The Go run path takes its gates from here. The Python one gets the same copy, so both print the same paths.
		if err := copyFolder(s.gates(), s.o.oldGates); err != nil {
			return fmt.Errorf("cannot copy the old gates: %w", err)
		}
		if s.copied, err = contents(s.gates()); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	s.sides++
	return errors.Join(s.tools(), os.WriteFile(s.current, []byte(strconv.Itoa(s.sides)), 0o600))
}

// environment has nothing of the caller's: whatever differs on this machine would differ in the results.
func (s *slot) environment(m mode, server string) []string {
	env := []string{
		"PATH=" + s.bin + ":/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + s.home, "XDG_CACHE_HOME=" + filepath.Join(s.home, ".cache"),
		"TMPDIR=" + s.tmp, "LANG=en_US.UTF-8", "LC_ALL=en_US.UTF-8", "TZ=UTC", "USER=compare", "LOGNAME=compare", "SHELL=/bin/sh",
		"CI_SCOPE_URL=" + server, "CI_SCOPE_CONFIG_TOKEN=" + fakeToken,
		markName + "=" + s.folder,
		// The Python run path starts its gates with sys.executable; this makes that the stand-in, which logs the call.
		"PYTHONEXECUTABLE=" + filepath.Join(s.bin, "python3"),
		"PYTHONDONTWRITEBYTECODE=1", "GOTOOLCHAIN=local", "GOPROXY=off",
		"GOCACHE=" + filepath.Join(s.work, "go-cache"), // of all slots: the old side builds one of its gates
	}
	if m.reason {
		env = append(env, "CI_SCOPE_TEST_EDIT_REASON=ci-scope-compare")
	}
	if m.agent {
		env = append(env, "CI_SCOPE_ACTIVITY=1")
	}
	return append(env, neutral...)
}

// side runs one run path on the unit and says what it did.
func (s *slot) side(ctx context.Context, u unit, program []string, server *fakeServer) (seen observation, err error) {
	if err := s.clear(); err != nil {
		return seen, err
	}
	server.take()
	folder := filepath.Join(s.folder, "tree", u.repo.name)
	defer func() {
		calls, _ := os.ReadFile(s.log) // also of a side that ran too long
		seen.hit = bytes.Contains(calls, []byte(injectedCall))
		err = errors.Join(err, removeAll(filepath.Dir(folder)))
	}()
	if err := u.repo.clone.checkout(ctx, folder, u); err != nil {
		return seen, err
	}
	args := slices.Concat(program[1:], u.mode.args, []string{"--json"})
	if u.mode.agent {
		args = append(args, "--base", u.base, "--head", u.head, "--repository", u.repo.slug)
	}
	if !slices.Contains(args, "--hook") { // git starts a hook in the project and names no folder
		args = append(args, "--root", folder)
	}
	command := append([]string{program[0]}, args...)
	if u.mode.hook != "" {
		if command, err = s.hook(ctx, folder, u.mode, command); err != nil {
			return seen, err
		}
	}
	left, err := s.start(ctx, folder, command, s.environment(u.mode, server.address))
	if err != nil {
		err = fmt.Errorf("%s %w", filepath.Base(program[0]), err)
	} else if u.mode.hook != "" {
		err = s.ofHook(&left)
	}
	if err := left.with(filepath.Base(program[0]), err); err != nil {
		return seen, err
	}
	if same, err := contents(s.gates()); err != nil || same != s.copied { // it could have changed what the gates say
		return seen, errors.Join(fmt.Errorf("%s changed the gates copy", filepath.Base(program[0])), err)
	}
	left.calls, err = os.ReadFile(s.log)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return seen, err
	}
	left.posts = server.take()
	return observe(left, s.normal(folder, server.address))
}
