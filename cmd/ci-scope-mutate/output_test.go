// Tests which files --out may name.
package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestTheOutputNeverReplacesAnything(t *testing.T) {
	dir, elsewhere := weak(t), t.TempDir()
	at := func(name string) string { return filepath.Join(elsewhere, name) }
	link := func(to, name string) string {
		if err := os.Symlink(to, at(name)); err != nil {
			t.Fatal(err)
		}
		return at(name)
	}
	write(t, at("earlier"), `{"file":"a.go","line":1,"kind":"k","before":"","after":"","killed_by":0,"tests":[]}`+"\n")
	write(t, at("empty"), "")
	write(t, filepath.Join(dir, "a", "b", "notes.txt"), "")
	for out, refusal := range map[string]string{
		filepath.Join(dir, "a", "b", "new.jsonl"):       "inside the package",
		filepath.Join(dir, "new.jsonl"):                 "inside the package",
		filepath.Join(dir, "go.mod"):                    "inside the package",
		filepath.Join(link(dir, "folder"), "new.jsonl"): "inside the package",
		link(filepath.Join(dir, "weak.go"), "source"):   "move or delete it first",
		link(at("none"), "nothing"):                     "move or delete it first",
		link(at("empty"), "to-empty"):                   "move or delete it first",
		at("earlier"):                                   "move or delete it first",
		elsewhere:                                       "move or delete it first",
		filepath.Join(elsewhere, "missing", "o"):        "no such file",
		at("new"):                                       "",
		at("empty"):                                     "",
	} {
		_, err := checkOut(out, dir)
		if refusal == "" && err != nil || refusal != "" && (err == nil || !strings.Contains(err.Error(), refusal)) {
			t.Errorf("%s: %v, want %q", out, err, refusal)
		}
	}
}

// The unmutated run lies between the check and the making of the file.
func TestAnOutputThatAppearedMeanwhileIsNotTouched(t *testing.T) {
	dir, elsewhere := weak(t), t.TempDir()
	out, other := filepath.Join(elsewhere, "out"), filepath.Join(elsewhere, "other")
	write(t, other, "")
	for _, first := range []bool{false, true} { // whether there was an empty file at the check
		for name, appear := range map[string]func() error{
			"a file":           func() error { return os.WriteFile(out, []byte("mine"), 0o600) },
			"a link":           func() error { return os.Symlink(other, out) },
			"a new empty file": func() error { return os.WriteFile(out, nil, 0o600) },
		} {
			remove(t, out)
			if first {
				write(t, out, "")
			}
			empty, err := checkOut(out, dir)
			if err != nil {
				t.Fatal(err)
			}
			if first { // kept under another name, so that the new file cannot be the same one
				if err := os.Rename(out, out+name); err != nil {
					t.Fatal(err)
				}
			}
			if err := appear(); err != nil {
				t.Fatal(err)
			}
			before := contents(t, elsewhere)
			if file, err := createOut(out, empty); err == nil {
				_ = file.Close()
				t.Errorf("%s, empty before %v: taken", name, first)
			}
			if after := contents(t, elsewhere); !reflect.DeepEqual(before, after) {
				t.Errorf("%s, empty before %v: files changed: %v", name, first, after)
			}
		}
	}
	remove(t, out)
	write(t, out, "")
	empty, err := checkOut(out, dir)
	if err != nil {
		t.Fatal(err)
	}
	file, err := createOut(out, empty)
	if err != nil {
		t.Fatalf("an empty file is not taken: %v", err)
	}
	_ = file.Close()
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}
