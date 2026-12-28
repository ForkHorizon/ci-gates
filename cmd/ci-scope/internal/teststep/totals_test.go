// Tests the file of remembered totals, which the Python run path reads and writes too.
package teststep

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const writer = "CI_SCOPE_TOTALS_WRITER"

func TestMain(m *testing.M) {
	if name := os.Getenv(writer); name != "" { // one of two processes that write at once
		totals := &Totals{}
		for at := range 25 {
			totals.Remember(fmt.Sprint(name, at), at)
			time.Sleep(20 * time.Millisecond) // the other one waits only 2 s for the lock, however slow the disk is
		}
		if err := totals.Err(); err != nil {
			_, _ = os.Stderr.WriteString(err.Error())
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// cached makes a new cache folder with this totals file, none for "".
func cached(t *testing.T, text string) (file string) {
	t.Helper()
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	file = filepath.Join(cache, "ci-scope", "test-totals.json")
	if text != "" {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return file
}

func TestKeysEqualPython(t *testing.T) {
	t.Parallel()
	rows := readGolden(t)
	for _, row := range rows.StepKeys {
		if got := StepKey(row[0], row[1], row[2]); got != row[3] {
			t.Errorf("%q, want %q", got, row[3])
		}
	}
	for _, row := range rows.CommandKeys {
		var argv []string
		for _, word := range row[0].([]any) {
			argv = append(argv, word.(string))
		}
		if got, err := CommandKey(argv, row[1].(string)); err != nil || got != row[2] {
			t.Errorf("%q, want %q, error %v", got, row[2], err)
		}
	}
	folder := t.TempDir()
	if err := os.Symlink(folder, folder+"/link"); err != nil {
		t.Fatal(err)
	}
	direct, _ := CommandKey([]string{"x"}, folder)
	if linked, err := CommandKey([]string{"x"}, folder+"/link"); err != nil || linked != direct {
		t.Errorf("through a link %q, want %q, error %v", linked, direct, err)
	}
}

// TestTotalsWrittenByPython: testdata/test-totals.json is a file that Python wrote.
func TestTotalsWrittenByPython(t *testing.T) {
	text, err := os.ReadFile("testdata/test-totals.json")
	if err != nil {
		t.Fatal(err)
	}
	file, totals := cached(t, string(text)), &Totals{}
	rows := readGolden(t)
	bare, err := CommandKey([]string{"/bin/sh", "-c", `go test ./... && echo "é"`}, "/")
	if err != nil {
		t.Fatal(err)
	}
	totals.Remember("new", 5)
	for name, want := range map[string]int{bare: 77, "new": 5} {
		if got := totals.Count(name); got == nil || *got != want {
			t.Errorf("%q: %v, want %d", name, got, want)
		}
	}
	for want, row := range rows.StepKeys {
		if got := totals.Count(StepKey(row[0], row[1], row[2])); got == nil || *got != want {
			t.Errorf("%q: %v, want %d", row[2], got, want)
		}
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o600 || totals.Err() != nil {
		t.Errorf("mode %v, errors %v, %v", info, err, totals.Err())
	}
}

func TestOnlyACountIsRemembered(t *testing.T) {
	cached(t, `{"a":0,"b":7,"c":-1,"d":true,"e":1.0,"f":"5","g":null,"h":[1],"i":1e3}`)
	totals := &Totals{}
	for key, want := range map[string]string{"a": "0", "b": "7", "c": "", "d": "", "e": "", "f": "", "g": "", "h": "", "i": "", "z": ""} {
		got := ""
		if count := totals.Count(key); count != nil {
			got = fmt.Sprint(*count)
		}
		if got != want {
			t.Errorf("%s: %q, want %q", key, got, want)
		}
	}
	var nobody *Totals
	nobody.Remember("a", 9)
	if nobody.Count("b") != nil || nobody.Err() != nil || *totals.Count("a") != 0 {
		t.Error("nil totals read or wrote the file")
	}
}

func TestABrokenFileStartsAnew(t *testing.T) {
	for _, broken := range []string{"[", "[1]", "null", `{"a":1} x`} {
		cached(t, broken)
		totals := &Totals{}
		totals.Remember("k", 3)
		if got := totals.Count("k"); got == nil || *got != 3 || totals.Err() != nil {
			t.Errorf("%q: %v, error %v", broken, got, totals.Err())
		}
	}
}

func TestAFileThatCannotBeReadIsKeptAndTheErrorTold(t *testing.T) {
	file := cached(t, `{"a":1}`)
	if err := os.Chmod(file, 0o200); err != nil {
		t.Fatal(err)
	}
	totals := &Totals{}
	totals.Remember("k", 3)
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	if text, err := os.ReadFile(file); totals.Err() == nil || err != nil || string(text) != `{"a":1}` {
		t.Errorf("error %v, file %s, %v", totals.Err(), text, err)
	}
}

func TestAnUnchangedCountWritesNothing(t *testing.T) {
	file := cached(t, `{"k":3}`)
	totals := &Totals{}
	totals.Remember("k", 3)
	if _, err := os.Stat(file + ".lock"); err == nil || totals.Err() != nil {
		t.Errorf("a lock was made, error %v", totals.Err())
	}
}

func TestTwoProcessesKeepTheTotalsOfBoth(t *testing.T) {
	file := cached(t, "")
	var writers sync.WaitGroup
	for _, name := range []string{"one", "two"} {
		writers.Go(func() {
			process := exec.Command(os.Args[0])
			process.Env = append(os.Environ(), writer+"="+name)
			if output, err := process.CombinedOutput(); err != nil {
				t.Errorf("%s: %v %s", name, err, output)
			}
		})
	}
	writers.Wait()
	var saved map[string]int
	text, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(text, &saved)
	}
	if err != nil || len(saved) != 50 {
		t.Errorf("%d of 50 totals, error %v", len(saved), err)
	}
}
