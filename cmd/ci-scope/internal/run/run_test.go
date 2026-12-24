// Tests the command line of `ci-scope check`: the same flags, errors and exit codes as the Python run path.
package run

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// check runs the command and gives its exit code, stdout and stderr.
func check(args ...string) (int, string, string) {
	var stdout, stderr strings.Builder
	return Main(args, strings.NewReader(""), &stdout, &stderr), stdout.String(), stderr.String()
}

func TestBadFlagsAreArgparseErrors(t *testing.T) {
	t.Parallel()
	for _, row := range []struct{ args, message string }{
		{"--nope", "unrecognized arguments: --nope"},
		{"a --json -- --hook", "unrecognized arguments: a -- --hook"},
		{"-tier commit", "unrecognized arguments: -tier commit"},
		{"--re x", "ambiguous option: --re could match --repository, --requests"},
		{"--he=x", "ambiguous option: --he=x could match --help, --head"},
		{"--tier nope", "argument --tier: invalid choice: 'nope' (choose from 'commit', 'push')"},
		{"--tier edit", "argument --tier: invalid choice: 'edit' (choose from 'commit', 'push')"},
		{"--ti=it's", `argument --tier: invalid choice: "it's" (choose from 'commit', 'push')`},
		{"--event push", "argument --event: invalid choice: 'push' (choose from 'local', 'pull_request')"},
		{"--config-version x", "argument --config-version: invalid int value: 'x'"},
		{"--config-version=1__0", "argument --config-version: invalid int value: '1__0'"},
		{"--root", "argument --root: expected one argument"},
		{"--root --json", "argument --root: expected one argument"},
		{"--root -- x", "argument --root: expected one argument"},
		{"--hook=1", "argument --hook: ignored explicit argument '1'"},
		{"--help=1", "argument -h/--help: ignored explicit argument '1'"},
	} {
		code, stdout, stderr := check(strings.Fields(row.args)...)
		if want := usage + "ci-scope check: error: " + row.message + "\n"; code != 2 || stdout != "" || stderr != want {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", row.args, code, stdout, stderr)
		}
	}
}

func TestFlagsAreReadAsArgparseReadsThem(t *testing.T) {
	t.Parallel()
	defaults := Options{Tier: "push", Root: ".", Event: "local"}
	for _, row := range []struct {
		args []string
		want func(*Options)
	}{
		{nil, func(*Options) {}},
		{[]string{"--tier", "commit", "--hook", "--requests", "--json"}, func(o *Options) { o.Tier, o.Hook, o.Requests, o.JSON = "commit", true, true, true }},
		{[]string{"--ti=commit", "--ro", "a b", "--j"}, func(o *Options) { o.Tier, o.Root, o.JSON = "commit", "a b", true }},
		{[]string{"--event", "pull_request", "--base", "b", "--head=h=1"}, func(o *Options) { o.Event, o.Base, o.Head = "pull_request", "b", "h=1" }},
		{[]string{"--repository", "o/r", "--config-version", " 1_0 "}, func(o *Options) { o.Repository, o.ConfigVersion = "o/r", 10 }},
		{[]string{"--config-version", "\u2028+٣𝟗\u00a0", "--root", "-.5"}, func(o *Options) { o.ConfigVersion, o.Root = 39, "-.5" }},
		{[]string{"--root", "-٣"}, func(o *Options) { o.Root = "-٣" }},
		{[]string{"--config-version", "-5", "--root", "-a b"}, func(o *Options) { o.ConfigVersion, o.Root = -5, "-a b" }},
		{[]string{"--root", "x", "--root="}, func(o *Options) { o.Root = "" }},
	} {
		want := defaults
		row.want(&want)
		if got, err := parse(row.args); err != nil || got != want {
			t.Errorf("%q: %+v, error %v", row.args, got, err)
		}
	}
}

// TestCommandLinesEqualPython has chosen and random command lines, answered by argparse with the flags of the Python CLI.
func TestCommandLinesEqualPython(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("testdata/flags.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Args    []string
		Help    bool
		Error   string
		Options struct {
			Tier, Root, Event, Base, Head, Repository string
			ConfigVersion                             int `json:"config_version"`
			Hook, Requests, JSON                      bool
		}
	}
	if err := json.Unmarshal(data, &rows); err != nil || len(rows) < 270 {
		t.Fatalf("%d rows, error %v", len(rows), err)
	}
	for _, row := range rows {
		got, err := parse(row.Args)
		if err != nil {
			if err.Error() != row.Error {
				t.Errorf("%q: error %q, want %q", row.Args, err, row.Error)
			}
			continue
		}
		want := row.Options
		if row.Error != "" || got.Help != row.Help || !row.Help && got != (Options{want.Tier, want.Root, want.Event, want.Base, want.Head,
			want.Repository, want.ConfigVersion, want.Hook, want.Requests, want.JSON, false}) {
			t.Errorf("%q: %+v, want %+v", row.Args, got, row)
		}
	}
}

func TestPythonRepr(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"é 😀":                    `'é 😀'`,
		"it's":                   `"it's"`,
		`'"`:                     `'\'"'`,
		"a\\b\n\r\t\x07\x7f":     `'a\\b\n\r\t\x07\x7f'`,
		"\u00a0\u200b\U000e0001": `'\xa0\u200b\U000e0001'`,
	} {
		if got := pythonRepr(text); got != want {
			t.Errorf("%q: %s, want %s", text, got, want)
		}
	}
}

func TestHelpIsPythons(t *testing.T) {
	t.Parallel()
	want, err := os.ReadFile("testdata/help.txt") // printed by the Python CLI, less the tier edit
	if err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"-h", "--help", "--hel", "-hx"} {
		code, stdout, stderr := check(arg, "--nope")
		if code != 0 || stderr != "" || stdout != string(want) {
			t.Errorf("%s: exit %d, stderr %q, stdout\n%s", arg, code, stderr, stdout)
		}
	}
}

func TestAValidCommandLineIsNotRunYet(t *testing.T) {
	t.Parallel()
	const incomplete = "the Go run path is not complete yet"
	const revisions = "--event pull_request needs --base and --head"
	for args, want := range map[string]string{
		"":                                         incomplete,
		"--hook --tier commit":                     incomplete,
		"--event pull_request":                     revisions,
		"--event pull_request --base a --hook":     revisions,
		"--event pull_request --head a --base=":    revisions,
		"--event pull_request --base a --head b":   incomplete,
		"--event pull_request --base a --requests": incomplete,
	} {
		if code, stdout, stderr := check(strings.Fields(args)...); code != 2 || stdout != "CI Scope: FAILED — "+want+"\n" || stderr != "" {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, stdout, stderr)
		}
	}
}
