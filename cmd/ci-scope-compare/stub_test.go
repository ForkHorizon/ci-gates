// What the stand-ins answer, and for how long.
package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// ask starts a tool as a run does.
func ask(t *testing.T, given orders, tool string, args ...string) (int, string) {
	t.Helper()
	raw, err := json.Marshal(given)
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/orders.json"
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := stub(append([]string{path, tool}, args...), &stdout, &stderr)
	return code, stdout.String() + stderr.String()
}

func TestTheBuiltInStubsAnswer(t *testing.T) {
	t.Parallel()
	stubs, err := loadStubs("")
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	side := folder + "/side"
	if err := os.WriteFile(side, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	given := orders{Rules: slices.Concat(stubs.Real, stubs.Rules), Gates: "/g+", Log: folder + "/log", Side: side, Within: folder}
	for _, one := range []struct{ command, want string }{
		{"cargo test --workspace", "3 passed"},
		{"cargo test -- --list", "3 tests, 0 benchmarks"},
		{"cargo clippy", ""},
		{"python3 -m unittest -q", "Ran 3 tests"},
		{"python3 -m ci_scope_unittest_list -q", "3 tests listed"},
		{"uvx pytest -q", "3 passed"},
		{"uv run pytest --collect-only", "3 tests collected"},
		{"npx vitest run", "Tests  3 passed (3)"},
		{"npm test", "Tests  3 passed (3)"},
		{"node --test", "ok 3 - c"},
		{"go test ./...", "--- PASS: TestC"},
		{"go test ./... -list .", "TestC\nok"},
		{"swift test", "testC]' passed"},
		{"swift test --list-tests", "Demo.DemoTests/testC"},
		{"xcodebuild -scheme Demo test", "testC]' passed"},
		{"python3 scripts/own.py", ""},
	} {
		words := strings.Fields(one.command)
		if code, said := ask(t, given, words[0], words[1:]...); code != 0 || !strings.Contains(said, one.want) || one.want == "" && said != "" {
			t.Errorf("%s: exit %d, %s", one.command, code, said)
		}
	}
	raw, err := os.ReadFile(folder + "/log")
	if err != nil || strings.Count(string(raw), "\n") != 16 {
		t.Errorf("%v: %s", err, raw)
	}
	if code, said := ask(t, given, "npx", "vitest", "list", "--json="+folder+"/tests.json"); code != 0 {
		t.Errorf("exit %d, %s", code, said)
	}
	if raw, err := os.ReadFile(folder + "/tests.json"); err != nil || !json.Valid(raw) {
		t.Errorf("%v: %s", err, raw)
	}
	if code, said := ask(t, given, "npx", "vitest", "list", "--json="+folder+"/../x.json"); code != 125 || !strings.Contains(said, "outside") {
		t.Errorf("exit %d, %s", code, said)
	}
}

func TestAGateIsNoStubAndAnInjectionIsNoListing(t *testing.T) {
	t.Parallel()
	stubs, err := loadStubs("")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range slices.Sorted(maps.Keys(stubs.Injections)) {
		given := orders{Rules: slices.Concat(stubs.Real, stubs.Injections[name], stubs.Rules), Gates: "/g+"}
		for _, gate := range [][2]string{
			{"python3", "/g+/scripts/code-linter.py --root /x/test --mode all"},
			{"go", "-C /g+ tool ci-scope gate test-protection --root /x"},
		} {
			if !given.rule(gate[0], gate[1]).Real || given.rule(gate[0], strings.Replace(gate[1], "/g+", "/ggg", 1)).Real {
				t.Errorf("%s: %v", name, gate)
			}
		}
		if !strings.HasPrefix(name, "tests-") {
			continue
		}
		for tool, args := range map[string][2]string{
			"cargo": {"test --all", "test --all -- --list"}, "go": {"test ./...", "test ./... -list ."}, "swift": {"test", "test --list-tests"},
			"python3": {"-m pytest -q", "-m pytest -q --collect-only"}, "npx": {"vitest run", "vitest list --json=x"},
			"pytest": {"-q", "-q --collect-only"}, "xcodebuild": {"-scheme A test", "-scheme A test -enumerate-tests"},
		} {
			run, listing := given.rule(tool, args[0]), given.rule(tool, args[1])
			if run.Exit == 0 && run.Hang == 0 || listing.Exit != 0 || listing.Hang != 0 {
				t.Errorf("%s: %s %+v, listing %+v", name, tool, run, listing)
			}
		}
	}
}

// Every fault of the tests answers the same calls, and all of those the normal rules know as a test run.
func TestEveryTestFaultReachesTheSameCalls(t *testing.T) {
	t.Parallel()
	stubs, err := loadStubs("")
	if err != nil {
		t.Fatal(err)
	}
	for command, hits := range map[string]bool{
		"npm run test:unit": true, "node scripts/test.mjs": true, "java -cp x org.gradle.Main testDebugUnitTest": true, "npx vitest run": true,
		"xcodebuild -scheme A test-without-building": true, "swift test --filter A": true, "cargo test": true, "go test ./...": true,
		"uvx --from pytest pytest -q": true, "python3 -m unittest": true, "pytest": true, "npm run build": false, "go vet ./test": false,
		"xcodebuild -scheme my-test build": false, "npx vitest list --json=x": false, "go test -list .": false, "swift test --list-tests": false,
	} {
		tool, args, _ := strings.Cut(command, " ")
		for _, name := range []string{"tests-fail", "tests-hang", "tests-flood"} {
			got := orders{Rules: stubs.Injections[name]}.rule(tool, args)
			if (got.Exit != 0 || got.Hang != 0) != hits {
				t.Errorf("%s: %s: %+v", name, command, got)
			}
		}
	}
}

func TestAStandInEndsWithItsSide(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	given := orders{Rules: []rule{{Tool: "x", MiB: 2, Exit: 3}, {Tool: "y", Hang: 90}}, Log: folder + "/log", Side: folder + "/side"}
	number := func(text string) {
		if err := os.WriteFile(given.Side, []byte(text), 0o600); err != nil {
			t.Error(err)
		}
	}
	number("1")
	if code, flood := ask(t, given, "x"); code != 3 || len(flood) != 2<<20 {
		t.Errorf("exit %d, %d bytes", code, len(flood))
	}
	time.AfterFunc(300*time.Millisecond, func() { number("2") })
	started := time.Now()
	if code, said := ask(t, given, "y"); code != 125 || !strings.Contains(said, "is over") || time.Since(started) > time.Minute {
		t.Errorf("another side: exit %d, %s", code, said)
	}
	before, err := os.ReadFile(given.Log)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(given.Side); err != nil {
		t.Fatal(err)
	}
	if code, said := ask(t, given, "x"); code != 125 || !strings.Contains(said, "is over") {
		t.Errorf("no side: exit %d, %s", code, said)
	}
	if after, err := os.ReadFile(given.Log); err != nil || !bytes.Equal(before, after) {
		t.Errorf("%v: logged %s", err, after)
	}
}
