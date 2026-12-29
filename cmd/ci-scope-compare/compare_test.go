// The comparison, the normal form of what a side did, and the explained differences.
package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func made(id, status, detail string) item {
	return item{id: id, whole: id + status + detail, fields: map[string]string{
		fieldStatus: status, fieldDetail: detail, fieldDeferred: absent, fieldUnstructured: absent, fieldExcerpt: absent,
	}}
}

func seen() observation {
	return observation{
		verdict: "CI Scope: PASSED", line: "after 1", version: "3",
		results: []item{made("a", "passed", "x"), made("b", "failed", "y")},
		calls:   []string{"one", "two", "two"},
		posts:   []string{"p"},
		events:  map[string][]string{"": {"plan"}, "a": {"start", "end"}},
	}
}

func TestEveryFieldIsCompared(t *testing.T) {
	t.Parallel()
	if got := compare(seen(), seen()); len(got.found) != 0 || !slices.Equal(got.checks, []string{wholeRun, "a", "b"}) {
		t.Errorf("%+v", got)
	}
	tried := map[string]bool{}
	for _, one := range []struct {
		field, check string
		change       func(o *observation)
		old, new     []string
	}{
		{fieldExit, wholeRun, func(o *observation) { o.exit = 1 }, []string{"0"}, []string{"1"}},
		{fieldVerdict, wholeRun, func(o *observation) { o.verdict = "" }, []string{"CI Scope: PASSED"}, []string{""}},
		{fieldLine, wholeRun, func(o *observation) { o.line = "after 0" }, []string{"after 1"}, []string{"after 0"}},
		{fieldLine, wholeRun, func(o *observation) { o.line = "" }, []string{"after 1"}, []string{""}},
		{fieldVersion, wholeRun, func(o *observation) { o.version = "4" }, []string{"3"}, []string{"4"}},
		{fieldOrder, wholeRun, func(o *observation) { slices.Reverse(o.results) }, []string{"a", "b"}, []string{"b", "a"}},
		{fieldResult, "b", func(o *observation) { o.results = o.results[:1] }, []string{"bfailedy"}, []string{}},
		{fieldResult, "c", func(o *observation) { o.results = append(o.results, made("c", "", "")) }, []string{}, []string{"c"}},
		{fieldResult, "a", func(o *observation) { o.results = append(o.results, o.results[0]) }, []string{}, []string{"apassedx"}},
		{fieldStatus, "a", func(o *observation) { o.results[0].fields[fieldStatus] = "skipped" }, []string{"passed"}, []string{"skipped"}},
		{fieldDetail, "a", func(o *observation) { o.results[0].fields[fieldDetail] = "x " }, []string{"x"}, []string{"x "}},
		{fieldDeferred, "b", func(o *observation) { o.results[1].fields[fieldDeferred] = "true" }, []string{absent}, []string{"true"}},
		{fieldUnstructured, "b", func(o *observation) { o.results[1].fields[fieldUnstructured] = "true" }, []string{absent}, []string{"true"}},
		{fieldExcerpt, "b", func(o *observation) { o.results[1].fields[fieldExcerpt] = "e" }, []string{absent}, []string{"e"}},
		{fieldCalls, wholeRun, func(o *observation) { o.calls = []string{"two", "one", "three"} }, []string{"two"}, []string{"three"}},
		{fieldPosts, wholeRun, func(o *observation) { o.posts = nil }, []string{"p"}, []string{}},
		{fieldActivity, "a", func(o *observation) { o.events["a"] = []string{"end"} }, []string{"start"}, []string{}},
		{fieldActivity, wholeRun, func(o *observation) { o.events[""] = []string{"other"} }, []string{"plan"}, []string{"other"}},
		{fieldActivity, "z", func(o *observation) { o.events["z"] = []string{"end"} }, []string{}, []string{"end"}},
	} {
		tried[one.field] = true
		after := seen()
		one.change(&after)
		got := compare(seen(), after)
		if len(got.found) != 1 || compact(got.found[0]) != compact(difference{one.check, one.field, one.old, one.new}) {
			t.Errorf("%s of %s: %s", one.field, one.check, compact(got.found))
		}
		if !slices.Contains(got.checks, one.check) {
			t.Errorf("%s is not among %v", one.check, got.checks)
		}
	}
	for _, name := range fields {
		if !tried[name] {
			t.Errorf("no test of %s", name)
		}
	}
}

func TestTheOrderOfCallsPostsAndEventsDoesNotCount(t *testing.T) {
	t.Parallel()
	after := seen()
	slices.Reverse(after.calls)
	slices.Reverse(after.events["a"])
	if got := compare(seen(), after); len(got.found) != 0 {
		t.Errorf("%+v", got.found)
	}
	after.calls = []string{"one", "two"} // but how often does
	if got := compare(seen(), after); len(got.found) != 1 {
		t.Errorf("%+v", got.found)
	}
}

func testSlot() *slot {
	return &slot{folder: "/w/00", home: "/w/00/home", tmp: "/w/00/tmp"}
}

func TestPathsAndTimingsAreTakenOut(t *testing.T) {
	t.Parallel()
	n := testSlot().normal("/w/00/tree/demo", "")
	for from, to := range map[string]string{
		"/w/00/tree/demo/a.go":                          "<root>/a.go",
		"/w/00/home/.ci-scope/gates/scripts/x.py":       "<gates>/scripts/x.py",
		"/w/00/home/.cache/x":                           "<home>/.cache/x",
		"/w/00/tmp/ci-scope-config-k3_x9/rules.json":    "<tmp>/ci-scope-config-<random>/rules.json",
		"/w/00/tmp/ci-scope-config-123/other.json":      "<tmp>/ci-scope-config-<random>/other.json",
		"env …w/00/tmp/ci-scope-config-a1/x.json']":     "env …<tmp>/ci-scope-config-<random>/x.json']",
		"…0/tree/demo/a and …/src/07/a.go":              "…<root>/a and …/src/07/a.go",
		"…lib/00/tmp/a, …src/34/tmp/a, …r/07/tree/demo": "…lib/00/tmp/a, …src/34/tmp/a, …r/07/tree/demo", // not ours
		"/w/00/tmp/other-123":                           "<tmp>/other-123",                               // not a name of ours: a difference
		"/w/01/tree/demo ci-scope-config-1 took 3s":     "/w/01/tree/demo ci-scope-config-1 took 3s",
	} {
		if got := n.text(from); got != to {
			t.Errorf("%s is %s, not %s", from, got, to)
		}
	}
	got, err := observe(ended{
		stdout: []byte(`CI Scope: FAILED — /w/00/tree/demo/a.go` + "\n" + `{"results": [{"id": "a", "status": "failed", "detail": "/w/00/tmp/ci-scope-list-9", ` +
			`"unstructured": true, "excerpt": "in /w/00/home"}], "configVersion": 2, "timings": {"v": 1, "entries": [5]}}` + "\n"),
		calls:  []byte(`{"tool": "go", "args": ["/w/00/tree/demo"], "dir": "/w/00/tree/demo/sub", "env": {"PYTHONPATH": "/w/00/home/.ci-scope/gates/scripts"}}` + "\n"),
		posts:  []string{`/x {"path":"/w/00/tree/demo/b"}`},
		stderr: []byte("note\n" + `@@activity {"state": "passed", "check": "a", "detail": "/w/00/tmp/x"}` + "\n"),
	}, n)
	want := observation{
		verdict: "CI Scope: FAILED — <root>/a.go", line: "after 1 other lines", version: "(JSON) 2", stderr: "note",
		results: []item{{id: "a", fields: map[string]string{
			fieldStatus: "failed", fieldDetail: "<tmp>/ci-scope-list-<random>", fieldUnstructured: "(JSON) true", fieldExcerpt: "in <home>", fieldDeferred: absent,
		}}},
		calls:  []string{`{"tool":"go","args":["<root>"],"dir":"<root>/sub","env":{"PYTHONPATH":"<gates>/scripts"}}`},
		posts:  []string{`/x {"path":"<root>/b"}`},
		events: map[string][]string{"a": {`{"check":"a","detail":"<tmp>/x","state":"passed"}`}},
	}
	if err != nil || len(compare(want, got).found) != 0 || got.stderr != want.stderr {
		t.Errorf("%v: %+v", err, got)
	}
}

func TestWhatIsNotComparedIsAnError(t *testing.T) {
	t.Parallel()
	for _, one := range []ended{
		{stdout: []byte(`{"results": [{"id": "a", "status": "passed", "detail": "", "blocking": true}], "configVersion": 1}`)},
		{stdout: []byte(`{"results": [], "configVersion": 1, "more": 1}`)},
		{stdout: []byte("{\"results\": [], \"configVersion\": 1}\n{\"results\": [], \"configVersion\": 1}")},
		{stdout: []byte(`{"results": [{"ID": "a", "status": "passed", "detail": ""}], "configVersion": 1}`)},
		{stdout: []byte(`{"results": [{"id": "a", "Status": "passed", "detail": ""}], "configVersion": 1}`)},
		{stdout: []byte(`{"results": null, "configVersion": 1}`)},
		{stderr: []byte("@@activity {broken")},
		{calls: []byte("{broken")},
	} {
		if got, err := observe(one, testSlot().normal("/r", "")); err == nil {
			t.Errorf("%s%s%s: %+v", one.stdout, one.stderr, one.calls, got)
		}
	}
}

func TestNothingNullAndEmptyAreThreeThings(t *testing.T) {
	t.Parallel()
	read := func(rest string) observation {
		got, err := observe(ended{stdout: []byte("CI Scope: PASSED\n" + `{"results": [{"id": "a", "status": "passed"` + rest)}, testSlot().normal("/r", ""))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	texts := []string{
		`, "detail": ""}], "configVersion": 1}`, `, "detail": null}], "configVersion": 1}`, `, "detail": "null"}], "configVersion": 1}`, `}], "configVersion": 1}`,
		`, "detail": "", "deferred": false}], "configVersion": 1}`, `, "detail": "", "deferred": null}], "configVersion": 1}`,
		`, "detail": "", "deferred": "false"}], "configVersion": 1}`, `, "detail": ""}], "configVersion": null}`, `, "detail": ""}]}`,
	}
	for at, one := range texts {
		for to, other := range texts {
			if got := compare(read(one), read(other)); (len(got.found) == 0) != (at == to) {
				t.Errorf("%s and %s: %+v", one, other, got.found)
			}
		}
	}
}

// Which counts a run sees on the way is chance; that it started, the last count and everything else is not.
func TestOnlyTheLastCountOfACommandIsKept(t *testing.T) {
	t.Parallel()
	events := func(texts ...string) []string {
		got, err := observe(ended{stderr: []byte("@@activity " + strings.Join(texts, "\n@@activity "))}, testSlot().normal("/r", ""))
		if err != nil {
			t.Fatal(err)
		}
		return got.events["a"]
	}
	start, one, two, last := `{"check":"a","current":0,"state":"running","total":3}`, `{"check":"a","current":1,"state":"running","total":3}`,
		`{"check":"a","current":2,"state":"running","total":3}`, `{"check":"a","current":3,"state":"running","total":3}`
	other, step := `{"check":"b","current":1,"state":"running"}`, `{"check":"a","state":"running","step":"next"}`
	if got, want := events(start, one, other, two, last, step, one, two), events(start, last, step, two); !slices.Equal(got, want) || len(got) != 4 {
		t.Errorf("%v, not %v", got, want)
	}
	if slices.Equal(events(start, two), events(start, last)) {
		t.Error("another last count is no difference")
	}
}

func TestACountStaysWhenAnotherStepCounts(t *testing.T) {
	t.Parallel()
	last := func(texts ...string) string {
		got, err := observe(ended{stderr: []byte("@@activity " + strings.Join(texts, "\n@@activity "))}, testSlot().normal("/r", ""))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(got.events["a"], "\n")
	}
	tests, lint := `{"check":"a","current":3,"state":"running","step":"tests","total":9}`, `{"check":"a","current":400,"state":"running","step":"lint","total":2}`
	build, early := `{"check":"a","current":5,"state":"running","step":"build","total":5}`, `{"check":"a","current":1,"state":"running","step":"tests","total":9}`
	if got := last(early, tests, build); got != tests+"\n"+build {
		t.Errorf("%s", got)
	}
	if last(tests, build) == last(lint, build) {
		t.Error("another count of an earlier step is no difference")
	}
}

// Each run has other temporary names, and a result cuts a long text anywhere in one.
func TestACutTemporaryNameIsTheSameInEveryRun(t *testing.T) {
	t.Parallel()
	seen := func(random, cut string) string {
		slot := &slot{folder: "/t/ci-scope-compare-" + random + "/00", home: "/t/ci-scope-compare-" + random + "/00/home", tmp: "/t/ci-scope-compare-" + random + "/00/tmp"}
		got, err := observe(ended{
			stdout: []byte("in …" + cut),
			calls:  []byte(`{"tool": "x", "args": ["` + slot.tmp + `/ci-scope-config-` + random[:8] + `/rules.json"], "dir": "/"}`),
		}, slot.normal(slot.folder+"/tree/demo", ""))
		if err != nil {
			t.Fatal(err)
		}
		return got.verdict
	}
	for _, one := range []struct{ first, again, want string }{
		{"abcd/rules.json", "9777/rules.json", "in …<random>/rules.json"},
		{"onfig-0123abcd/rules.json", "onfig-k3_x9777/rules.json", "in …onfig-<random>/rules.json"},
		{"/00/tmp/a", "/00/tmp/a", "in …<tmp>/a"},
		{"other/rules.json", "other/rules.json", "in …other/rules.json"},
	} {
		first, again := seen("0123abcdffffffff", one.first), seen("k3_x9777eeeeeeee", one.again)
		if first != one.want || again != one.want {
			t.Errorf("%q and %q, not %q", first, again, one.want)
		}
	}
}

// The clones are prepared by hand: this tool asks neither GitHub nor a remote.
func TestNothingHereCallsGitHub(t *testing.T) {
	t.Parallel()
	sources, err := filepath.Glob("*.go")
	if err != nil || len(sources) == 0 {
		t.Fatal(err)
	}
	module := regexp.MustCompile(`"github\.com/ForkHorizon/ci-gates/[^"]*"`)
	call := regexp.MustCompile(`github\.com|"gh"|"(?:clone|fetch|ls-remote)"`)
	for _, source := range sources {
		raw, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		if found := call.FindString(module.ReplaceAllString(string(raw), "")); found != "" && !strings.HasSuffix(source, "_test.go") {
			t.Errorf("%s has %s", source, found)
		}
	}
}
