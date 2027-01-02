// The entries about a command's error that the one-line verdict cuts. The texts are those of WebSite #29, Soma #35 and Shardrail_Core #95 and ci-gates #228.
package main

import "testing"

func TestACutErrorInTheVerdictIsExplainedOnlyForTheSameCommand(t *testing.T) {
	entries, err := loadExplained("")
	if err != nil {
		t.Fatal(err)
	}
	const (
		noKnip   = "CI Scope: FAILED — web-quality: [Errno 2] No such file or directory: '/p…<root>/node_modules/.bin/knip'"
		goNoKnip = `CI Scope: FAILED — web-quality: cannot start "/private/tmp/…<root>/node_modules/.bin/knip": no such file or directory`
		slow     = "CI Scope: FAILED — code-linter: Command '['/private/…<random>/code-linter.json', '--trusted-config']' timed out after 1800 seconds"
		goSlow   = "CI Scope: FAILED — code-linter: command timed out after 1800 seconds: code-linter"
		chain    = "CI Scope: FAILED — project-tests: Command '['/bin/sh', '-c', './scripts/ch…ges/client && npm test --prefix packages/client && ./scripts/check-schema-drift.sh']' timed out after 60 seconds"
		goChain  = "CI Scope: FAILED — project-tests: command timed out after 60 seconds: check-version.sh bump"
		gates    = `CI Scope: FAILED — project-tests: Command '['/bin/sh', '-c', "python3 -m c…ython3 scripts/run-parser-mutations.py && go build ./... && go vet ./... && go test ./..."]' timed out after 60 seconds`
		goGates  = "CI Scope: FAILED — project-tests: command timed out after 60 seconds: compileall"
	)
	for _, row := range []struct {
		name, field, old, now string
		waiting               int
	}{
		{"not started", fieldVerdict, noKnip, goNoKnip, 2},
		{"too slow", fieldVerdict, slow, goSlow, 1},
		{"a chain too slow", fieldVerdict, chain, goChain, 1},
		{"the chain of ci-gates too slow", fieldVerdict, gates, goGates, 1},
		{"the chains of two projects", fieldVerdict, gates, goChain, 0},
		{"another step of the chain", fieldVerdict, chain, "CI Scope: FAILED — project-tests: command timed out after 60 seconds: cargo test", 0},
		{"another limit of the chain", fieldVerdict, chain, "CI Scope: FAILED — project-tests: command timed out after 1800 seconds: check-version.sh bump", 0},
		{"another program", fieldVerdict, noKnip, `CI Scope: FAILED — web-quality: cannot start "/private/tmp/…/.bin/tsc": no such file or directory`, 0},
		{"another check", fieldVerdict, noKnip, `CI Scope: FAILED — go-quality: cannot start "/private/tmp/…/.bin/knip": no such file or directory`, 0},
		{"another error", fieldVerdict, noKnip, `CI Scope: FAILED — web-quality: cannot start "/private/tmp/…/.bin/knip": permission denied`, 0},
		{"another limit", fieldVerdict, slow, "CI Scope: FAILED — code-linter: command timed out after 60 seconds: code-linter", 0},
		{"another finding beside it", fieldVerdict, slow + "; file-roles: a", goSlow + "; file-roles: b", 0},
		{"in the detail", fieldDetail, slow, goSlow, 0},
		{"a pass", fieldVerdict, slow, "CI Scope: PASSED", 0},
	} {
		got := judge(difference{Check: wholeRun, Field: row.field, Old: []string{row.old}, New: []string{row.now}}, "manual-push", entries)
		if len(got.by) != row.waiting || got.explained != (row.waiting > 0) {
			t.Errorf("%s: explained by %v (approved: %v), want %d entries", row.name, got.by, got.explained, row.waiting)
		}
	}
}
