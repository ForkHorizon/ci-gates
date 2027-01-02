// What the normal form of a cut text must leave alone.
package main

import "testing"

// Seen on NexusUnity #174: the random name of Python's temporary folder ended with the letter that was left of "workflows".
func TestTheEndOfAnotherFolderIsNoTemporaryName(t *testing.T) {
	t.Parallel()
	folder := "/t/ci-scope-compare-0123456789abcdef/000000"
	side := &slot{folder: folder, home: folder + "/home", tmp: folder + "/tmp"}
	n := side.normal(folder+"/tree/demo", "").learn(
		"--config /t/ci-scope-config-k3x9_7ws/rules.json",
		"/t/ci-scope-tree-k3x9_7wq",
	)
	for cut, want := range map[string]string{
		"remove .github/…s/linter.yml":     "remove .github/…s/linter.yml",
		"in …s/rules.json.old":             "in …s/rules.json.old",
		"in …s/rules.json":                 "in …<random>/rules.json",
		"in …s/rules.json', 'b'":           "in …<random>/rules.json', 'b'",
		"in …config-k3x9_7ws/rules.json":   "in …config-<random>/rules.json",
		"in …q/rules.json":                 "in …q/rules.json",
		"in …s/rules.json and …s/other.js": "in …<random>/rules.json and …s/other.js",
	} {
		if got := n.text(cut); got != want {
			t.Errorf("%q becomes %q, want %q", cut, got, want)
		}
	}
}

// Seen on Shardrail_Web #68: its installer test prints the folder that mktemp gave it.
func TestAFolderOfMktempIsTheSameInEveryRun(t *testing.T) {
	t.Parallel()
	const folder = "/var/folders/zs/0wxb_9/T/tmp."
	side := &slot{folder: "/t/w/000000", home: "/t/w/000000/home", tmp: "/t/w/000000/tmp"}
	n := side.normal("/t/w/000000/tree/demo", "").learn(folder + "RqpmObnr0D/output/a: OK")
	for text, want := range map[string]string{
		folder + "RqpmObnr0D/output/a: OK":   folder + "<random>/output/a: OK",
		folder + "RqpmObnr0D: no space":      folder + "<random>: no space",
		"…mObnr0D/output/a: OK":              "…<random>/output/a: OK",
		"…mp.RqpmObnr0D/output/a: OK":        "…mp.<random>/output/a: OK",
		"…D/other/a: OK":                     "…D/other/a: OK",
		folder + "short/output/a":            folder + "short/output/a",
		"/var/tmp/tmp.RqpmObnr0D/output/a":   "/var/tmp/tmp.RqpmObnr0D/output/a",
		folder + "RqpmObnr0Dmore/output/log": folder + "RqpmObnr0Dmore/output/log",
	} {
		if got := n.text(text); got != want {
			t.Errorf("%q becomes %q, want %q", text, got, want)
		}
	}
}
