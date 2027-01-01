// The gate against testdata/golden.json: what swift-quality-gate.py of commit 2234245 did in the same folders with the
// same stand-ins for swift, xcodebuild and xcode-select. {T} is the temporary folder. Every string holds bytes, one per
// character.
package swiftquality

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

type golden struct {
	Runs                    []run
	Ignore, Display, Escape [][]any
	Commands                [][]json.RawMessage
}

func readGolden(t *testing.T) golden {
	t.Helper()
	var table golden
	raw, err := os.ReadFile("testdata/golden.json")
	if err == nil {
		err = json.Unmarshal(raw, &table)
	}
	if err != nil {
		t.Fatal(err)
	}
	return table
}

func TestRunsEqualPython(t *testing.T) {
	t.Parallel()
	rows := readGolden(t).Runs
	if len(rows) < 150 {
		t.Fatalf("%d rows", len(rows))
	}
	for _, row := range rows {
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()
			b := set(t, row)
			args := make([]string, len(row.Args))
			for index, word := range row.Args {
				args[index] = strings.ReplaceAll(word, "{T}", b.top)
			}
			code := b.call(row.Op, args)
			if code != row.Want.Code {
				t.Errorf("exit %d, not %d", code, row.Want.Code)
			}
			if got := b.read(t, "stdout"); got != row.Want.Stdout {
				t.Errorf("stdout\n%s\nnot\n%s", got, row.Want.Stdout)
			}
			if got := b.read(t, "fake/log"); got != row.Want.Log {
				t.Errorf("started\n%s\nnot\n%s", got, row.Want.Log)
			}
			checkErrors(t, row, b.read(t, "stderr"))
		})
	}
}

// checkErrors compares stderr. Where Python ended with a traceback the port has one line; the usage text of argparse
// names another program.
func checkErrors(t *testing.T, row run, got string) {
	t.Helper()
	want := row.Want.Stderr
	if row.Want.Crash != "" {
		if lines := strings.Split(strings.TrimSpace(got), "\n"); !strings.HasPrefix(lines[len(lines)-1], "swift-quality: ") {
			t.Errorf("stderr %q after %s", got, row.Want.Crash)
		}
		return
	}
	if row.Says != "" {
		if !strings.HasPrefix(got, want) || strings.Count(got, "\n") != 1 || !strings.Contains(strings.ToLower(got), row.Says) {
			t.Errorf("stderr %q is not one line that starts with %q and says %q", got, want, row.Says)
		}
		return
	}
	if strings.HasPrefix(want, "usage: ") {
		_, got, _ = strings.Cut(got, "error: ")
		_, want, _ = strings.Cut(want, "error: ")
	}
	if got != want {
		t.Errorf("stderr\n%s\nnot\n%s", got, want)
	}
}

func TestTextsEqualPython(t *testing.T) {
	t.Parallel()
	table := readGolden(t)
	if len(table.Ignore) < 40 || len(table.Display) < 15 || len(table.Escape) < 9 {
		t.Fatalf("%d, %d and %d rows", len(table.Ignore), len(table.Display), len(table.Escape))
	}
	for _, row := range table.Ignore {
		if got := shouldIgnore(row[0].(string), []any{row[1]}); got != row[2] {
			t.Errorf("shouldIgnore(%q, %q) is %v", row[0], row[1], got)
		}
	}
	for _, row := range table.Display {
		if got := shellDisplay(row[0].(string)); got != row[1] {
			t.Errorf("shellDisplay(%q) is %q, not %q", row[0], got, row[1])
		}
	}
	for _, row := range table.Escape {
		if got := escapeMessage(row[0].(string)); got != row[1] {
			t.Errorf("escapeMessage(%q) is %q, not %q", row[0], got, row[1])
		}
	}
}

func TestXcodebuildCommandEqualsPython(t *testing.T) {
	t.Parallel()
	rows := readGolden(t).Commands
	if len(rows) < 4 {
		t.Fatalf("%d rows", len(rows))
	}
	for _, row := range rows {
		var in struct {
			Kind, Scheme, Destination, Configuration string
			Path                                     string `json:"project_path"`
		}
		var root string
		var want []string
		must(t, json.Unmarshal(row[0], &in))
		must(t, json.Unmarshal(row[1], &root))
		must(t, json.Unmarshal(row[2], &want))
		got := xcodebuildCommand(project{in.Kind, in.Path, in.Scheme, in.Destination, in.Configuration}, root)
		if !slices.Equal(got, want) {
			t.Errorf("%+v in %s\n%q\nnot\n%q", in, root, got, want)
		}
	}
}
