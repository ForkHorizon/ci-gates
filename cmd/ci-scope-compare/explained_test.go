// The explained differences.
package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestExplainedDifferences(t *testing.T) {
	t.Parallel()
	date := "2026-12-28"
	made := func(id string, approved *string, what matcher) entry {
		one := entry{ID: id, What: what, Reason: "r", Task: "1", Approved: approved}
		if err := one.check(); err != nil {
			t.Fatal(err)
		}
		return one
	}
	d := difference{"a", fieldDetail, []string{"error 5: x"}, []string{"failure 5: x"}}
	what := matcher{Fields: []string{fieldDetail}, Pattern: `^(?:error|failure) (\d+)`, With: "E $1"}
	with := func(change func(m *matcher)) matcher {
		m := what
		change(&m)
		return m
	}
	for name, one := range map[string]struct {
		d         difference
		entries   []entry
		explained bool
		by        []string
	}{
		"approved":        {d, []entry{made("e", &date, what)}, true, []string{"e"}},
		"not approved":    {d, []entry{made("e", nil, what)}, false, []string{"e"}},
		"no entry":        {d, nil, false, nil},
		"another number":  {difference{"a", fieldDetail, []string{"error 5: x"}, []string{"failure 6: x"}}, []entry{made("e", &date, what)}, false, nil},
		"another ending":  {difference{"a", fieldDetail, []string{"error 5: x"}, []string{"failure 5: y"}}, []entry{made("e", &date, what)}, false, nil},
		"another field":   {d, []entry{made("e", &date, with(func(m *matcher) { m.Fields = []string{fieldExcerpt} }))}, false, nil},
		"another check":   {d, []entry{made("e", &date, with(func(m *matcher) { m.Check = "b" }))}, false, nil},
		"another mode":    {d, []entry{made("e", &date, with(func(m *matcher) { m.Modes = []string{"hook-push"} }))}, false, nil},
		"this mode":       {d, []entry{made("e", &date, with(func(m *matcher) { m.Modes, m.Check = []string{"pull_request"}, "a" }))}, true, []string{"e"}},
		"only one side":   {difference{"a", fieldDetail, []string{"error 5"}, []string{}}, []entry{made("e", &date, what)}, false, nil},
		"a line too much": {difference{"a", fieldCalls, []string{}, []string{"extra"}}, []entry{made("e", &date, matcher{Fields: []string{fieldCalls}, Pattern: "^extra$"})}, true, []string{"e"}},
		"two needed, one approved": {
			difference{"a", fieldDetail, []string{"error 5: x"}, []string{"failure 5: y"}},
			[]entry{made("e", &date, what), made("f", nil, matcher{Fields: []string{fieldDetail}, Pattern: "[xy]$", With: "z"})}, false, []string{"e", "f"},
		},
		"never compared": {d, []entry{made("e", &date, matcher{})}, false, nil},
	} {
		if got := judge(one.d, "pull_request", one.entries); got.explained != one.explained || !slices.Equal(got.by, one.by) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if d.Old[0] != "error 5: x" {
		t.Error("the report would show the rewritten text")
	}
}

func TestBadExplainedListsAreRefused(t *testing.T) {
	t.Parallel()
	good := `{"id": "a", "what": {"fields": ["detail"], "pattern": "x"}, "reason": "r", "task": "1", "approvedByOwner": null}`
	path := filepath.Join(t.TempDir(), "explained.json")
	load := func(text string) error {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := loadExplained(path)
		return err
	}
	if err := load("[" + good + "]"); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{`"reason": "r"`, `"reason": ""`},
		{`"task": "1"`, `"task": ""`},
		{`null`, `"yes"`},
		{`"detail"`, `"details"`},
		{`"pattern": "x"`, `"pattern": ""`},
		{`"pattern": "x"`, `"pattern": "("`},
		{`"pattern": "x"`, `"pattern": "x", "modes": ["push"]`},
		{`["detail"]`, `[]`},
		{`"pattern": "x"`, `"rewrite": "anything"`},
		{`"pattern": "x"`, `"pattern": "x", "rewrite": "python-timeout"`},
		{`"id": "a"`, `"id": "a", "owner": "me"`},
		{`"pattern": "x"`, `"pattern": "x", "side": "left"`},
	} {
		if text := strings.Replace(good, change[0], change[1], 1); load("["+text+"]") == nil {
			t.Errorf("accepted %s", text)
		}
	}
	if load("["+good+","+good+"]") == nil {
		t.Error("accepted the same id twice")
	}
}

func TestAnEntryThatExplainsEverythingIsRefused(t *testing.T) {
	t.Parallel()
	good := `{"id": "a", "what": {"fields": ["detail"], "pattern": "x"}, "reason": "r", "task": "1", "approvedByOwner": null}`
	path := filepath.Join(t.TempDir(), "explained.json")
	for _, change := range [][2]string{
		{`"pattern": "x"`, `"pattern": ".*"`},
		{`"pattern": "x"`, `"pattern": "(?s).+"`},
		{`"pattern": "x"`, `"pattern": "."`},
		{`"pattern": "x"`, `"pattern": "[^\\n]"`},
		{`"pattern": "x"`, `"pattern": ".{30,}|.{1,5}"`},
		{`"pattern": "x"`, `"pattern": ".{30,}"`},
		{`"pattern": "x"`, `"pattern": "^.+$", "with": "same"`},
		{`"pattern": "x"`, `"pattern": "^(.+)$", "with": "$$1 $2"`},
		{`"pattern": "x"`, `"pattern": "^(.+)$", "with": "$1é"`}, // the name of the group is 1é
		{`"pattern": "x"`, `"pattern": "^(.+)$", "with": "$1с"`},
		{`"pattern": "x"`, `"pattern": "^(.+)$", "with": "${1$$}"`},
		{`"pattern": "x"`, `"pattern": "x(y)", "with": "$2$1"`},
		{`["detail"], "pattern": "x"`, `["detail", "calls"], "pattern": "^\\{.*$"`},
		{`["detail"], "pattern": "x"`, `["activity"], "pattern": "^\\{.*$"`},
		{`["detail"], "pattern": "x"`, `["result"], "pattern": "^\\{.*$"`},
		{`["detail"], "pattern": "x"`, `["posts"], "pattern": "^/api/.*$"`},
		{`["detail"], "pattern": "x"`, `["excerpt"], "pattern": "(?s)^.*\\n.*$"`},
	} {
		text := strings.Replace(good, change[0], change[1], 1)
		if err := os.WriteFile(path, []byte("["+text+"]"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadExplained(path); err == nil || !strings.Contains(err.Error(), "matches everything") && !strings.Contains(err.Error(), "names no group") {
			t.Errorf("%s: %v", text, err)
		}
	}
}

func TestAnEntryMayReformatWholeTexts(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "explained.json")
	for _, reformat := range []string{
		`"pattern": "^(\\S+):(\\d+): (.*)$", "with": "$1 line $2: $3"`,
		`"pattern": "^(?P<some>\\d+) of (\\d+) (.*)$", "with": "${3} (${some}/$2)"`,
		`"pattern": "^(.+)$", "with": "$1$$x"`,
		`"pattern": "x(y)?", "with": "$$$1 $0"`,
	} {
		text := `[{"id": "a", "what": {"fields": ["detail"], ` + reformat + `}, "reason": "r", "task": "1", "approvedByOwner": null}]`
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadExplained(path); err != nil {
			t.Errorf("%s: %v", reformat, err)
		}
	}
}

func TestTheBuiltInListIsNarrow(t *testing.T) {
	t.Parallel()
	entries, err := loadExplained("")
	if err != nil || len(entries) < 16 {
		t.Fatalf("%v, %d entries", err, len(entries))
	}
	date := "2026-12-28"
	for at := range entries {
		entries[at].Approved = &date
	}
	gofmt := func(label string) string {
		return `{"check":"go-quality","state":"running","step":"` + label + ` 3/4"}`
	}
	py := func(list string) string { return "Command '[" + list + "]' timed out after 1800 seconds" }
	goes := func(label string) string { return "command timed out after 1800 seconds: " + label }
	for _, one := range []struct {
		field, check, old, new string
		explained              bool
	}{
		{fieldActivity, "go-quality", gofmt("python (agent)"), gofmt("gofmt (agent)"), true},
		{fieldActivity, "go-quality", gofmt("python (agent)"), gofmt("gofmt (other)"), false},
		{fieldActivity, "go-quality", gofmt("python"), gofmt("go vet"), false},
		{fieldActivity, "web-quality", gofmt("python"), gofmt("gofmt"), false},
		{fieldDetail, "a", "[Errno 2] No such file or directory: 'node'", `cannot start "node": executable file not found in $PATH`, true},
		{fieldExcerpt, "a", "[Errno 2] No such file or directory: '/x/tsc'", `cannot start "/x/tsc": no such file or directory`, true},
		{fieldDetail, "a", "[Errno 2] No such file or directory: 'node'", `cannot start "npm": executable file not found in $PATH`, false},
		{fieldDetail, "a", "[Errno 13] Permission denied: 'node'", `cannot start "node": executable file not found in $PATH`, false},
		{fieldDetail, "a", "Command '['/bin/sh', '-c', 'cargo test']' timed out after 1800 seconds", "command timed out after 1800 seconds: cargo test", true},
		{fieldDetail, "a", "Command '['/bin/sh', '-c', 'cargo test']' timed out after 1800 seconds", "command timed out after 600 seconds: cargo test", false},
		{fieldDetail, "a", py("'/bin/sh', '-c', 'cargo test'"), goes("npm install"), false}, // another command
		{fieldVerdict, wholeRun, py("'npm', 'install'"), goes("npm install") + " (+2 more)", false},
		{fieldVerdict, wholeRun, py("'npm', 'install'") + " (+2 more)", goes("npm install") + " (+2 more)", true},
		{fieldVerdict, wholeRun, "x: " + py("'npm', 'install'") + "; y: " + py("'go', 'vet', '[]'"), "x: " + goes("npm install") + "; y: " + goes("go vet"), true},
		{fieldVerdict, wholeRun, "x: " + py("'npm', 'install'") + "; y: " + py("'go', 'vet'"), "x: " + goes("npm install") + "; y: " + goes("go test"), false},
		{fieldDetail, "a", py(`"it's", 'x'`), goes("it's x"), true},
		{fieldDetail, "a", py(`'/bin/sh', '-c', 'cd a && cargo\ttest \'x\''`), goes("cargo test"), true},
		{fieldVerdict, wholeRun, py("'env', 'A=1', '…json'"), goes("env"), false}, // cut: nobody knows the command
		{fieldStatus, "a", "passed", "failed", false},
		// The texts of the two sides, the wrong way round.
		{fieldActivity, "go-quality", gofmt("gofmt"), gofmt("python"), false},
		{fieldDetail, "a", `cannot start "node": executable file not found in $PATH`, "[Errno 2] No such file or directory: 'node'", false},
		{fieldDetail, "a", goes("npm install"), py("'npm', 'install'"), false},
	} {
		d := difference{one.check, one.field, []string{one.old}, []string{one.new}}
		if got := judge(d, "pull_request", entries); got.explained != one.explained {
			t.Errorf("%s and %s: %+v", one.old, one.new, got)
		}
	}
}

func TestTheGatesInTheRunItselfAreExplained(t *testing.T) {
	t.Parallel()
	entries, err := loadExplained("")
	if err != nil {
		t.Fatal(err)
	}
	date := "2026-12-28"
	for at := range entries {
		entries[at].Approved = &date
	}
	gofmt := "import subprocess,sys; files=subprocess.check_output(['gofmt','-l','.'], text=True); print(files, end=''); sys.exit(bool(files))"
	started := func(tool string, args ...string) string { return compact(call{Tool: tool, Args: args, Dir: "<root>"}) }
	protection := slices.Clip([]string{"-C", "<gates>", "tool", "ci-scope", "gate", "test-protection", "--root", "<root>"})
	approvals := []string{"--approved", "<tmp>/a.json", "--request-out", "<tmp>/r.json", "--config-approved", "<tmp>/c.json"}
	for _, one := range []struct {
		old, new  string
		explained bool
	}{
		{started("python3", "<gates>/scripts/file_roles.py", "--root", "<root>"), "", true},
		{started("python3", "<gates>/scripts/code-linter.py", "--root", "<root>"), "", false}, // Go starts this one too
		{started("python3", "-c", gofmt), "", true},
		{started("python3", "-c", "import subprocess,sys; files=subprocess.check_output(['gofmt','-w','.'])"), "", false},
		{started("go", append(protection, approvals...)...), "", true},
		{started("go", append(protection, approvals...)...), started("go", protection...), false}, // ci-gates #183
		// No reason covers a start by the new side.
		{started("python3", "<gates>/scripts/duplicate_blocks.py", "--min-lines", "10"), started("python3", "<gates>/scripts/duplicate_blocks.py", "--min-lines", "3"), false},
		{"", started("python3", "<gates>/scripts/file_roles.py", "--root", "<root>"), false},
		{"", started("python3", "-c", gofmt), false},
		{started("go", append(append(protection, "--base", "aaa"), approvals...)...), started("go", append(append(protection, "--base", "HEAD"), approvals...)...), false},
	} {
		d := difference{wholeRun, fieldCalls, []string{one.old}, []string{one.new}}
		if got := judge(d, "pull_request", entries); got.explained != one.explained {
			t.Errorf("%s and %s: %+v", one.old, one.new, got)
		}
	}
}

// A gate that the new side starts twice and the old one once is not what the entry is about.
func TestASecondStartByTheNewSideIsNotExplained(t *testing.T) {
	t.Parallel()
	entries, err := loadExplained("")
	if err != nil {
		t.Fatal(err)
	}
	date := "2026-12-28"
	for at := range entries {
		entries[at].Approved = &date
	}
	start := compact(call{Tool: "python3", Args: []string{"<gates>/scripts/file_roles.py", "--root", "<root>"}, Dir: "<root>"})
	for calls, explained := range map[[2]int]bool{{1, 2}: false, {0, 1}: false, {1, 0}: true, {2, 0}: true} {
		found := compare(observation{calls: slices.Repeat([]string{start}, calls[0])}, observation{calls: slices.Repeat([]string{start}, calls[1])}).found
		if len(found) != 1 || judge(found[0], "hook-push", entries).explained != explained {
			t.Errorf("%v: %+v", calls, found)
		}
	}
}
