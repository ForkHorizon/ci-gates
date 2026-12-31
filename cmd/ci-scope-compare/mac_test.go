// Tests that what a run says of the Mac is no difference, and that the rest of the same line still is one.
package main

import (
	"slices"
	"strings"
	"testing"
)

func TestTheReadingsOfTheMacAreNotCompared(t *testing.T) {
	n := normal{paths: strings.NewReplacer(), folder: "/nowhere"}
	seen := func(note, detail, more string) observation {
		found, err := observe(ended{stdout: []byte("CI Scope: FAILED" + note + " — tests: " + detail + "\n" +
			`{"results": [{"id": "tests", "status": "failed", "detail": "x"}], "configVersion": 1` + more + "}\n")}, n)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	const mac = " (Mac when tests failed: load 5.0/9.0/8.0 on 10 cores, display on)"
	old := seen("", "broken (Mac or not) — x", "")
	if same := seen(mac, "broken (Mac or not) — x", `, "machine": {"start": {}}`); same.verdict != old.verdict {
		t.Errorf("%q and %q", old.verdict, same.verdict)
	}
	if other := seen(mac, "broken", ""); other.verdict == old.verdict {
		t.Error("another detail is no difference")
	}
	if other := seen(" (something else)", "broken (Mac or not) — x", ""); other.verdict == old.verdict {
		t.Error("another note is no difference")
	}
	t.Setenv("CI_SCOPE_DISPOSABLE_CHECKOUT", "1")
	environment := (&slot{machine: &machine{work: "/nowhere"}}).environment(mode{}, "")
	if slices.ContainsFunc(environment, func(entry string) bool { return strings.HasPrefix(entry, "CI_SCOPE_DISPOSABLE_CHECKOUT=") }) {
		t.Errorf("a test step may run twice: %q", environment)
	}
}
