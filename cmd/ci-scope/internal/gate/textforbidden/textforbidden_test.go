// The rules by language, on the text of one file.
package textforbidden

import (
	"slices"
	"strings"
	"testing"
)

// scanned is a file with new lines and what is found in them, "<line>  <rule>".
type scanned struct {
	extension, text string
	lines           []int
	want            []string
}

func TestTypeScript(t *testing.T) {
	t.Parallel()
	scanAll(t, map[string]scanned{
		"only new lines": {".ts", "let a: any\nlet b: any\n", []int{1}, []string{"1  no-any"}},
		"a reason on the line before": {
			".ts", "// allow-no-any: boundary adapter\nconst item: any = value;\n", []int{2}, nil},
		"a reason on the same line": {".ts", "const item: any = 1 // allow-no-any: x\n", []int{1}, nil},
		"a reason two lines before": {".ts", "// allow-no-any: x\n\nconst item: any = 1\n", []int{3}, []string{"3  no-any"}},
		"a reason for another rule": {".ts", "// allow-no-ts-ignore: x\nconst item: any = 1\n", []int{2}, []string{"2  no-any"}},
		"no reason": {
			".ts", "// allow-no-any:\nconst item: any = value;\n", []int{2}, []string{"1  invalid-suppression", "2  no-any"}},
		"no reason and nothing to allow": {".ts", "// allow-no-any:\n", []int{1}, []string{"1  invalid-suppression"}},
		"no reason, both lines new": {
			".ts", "// allow-no-any: \u00a0\nconst item: any = value;\n", []int{1, 2}, []string{"1  invalid-suppression", "2  no-any"}},
		"casts to any":       {".tsx", "x as any\n<any>x\nx as anything\n", []int{1, 2, 3}, []string{"1  no-any", "2  no-any"}},
		"a marker in quotes": {".ts", "const hint = \"// allow-no-any: sample\";\nconst item: any = value;\n", []int{2}, []string{"2  no-any"}},
		"an empty marker in quotes": {
			".ts", "const hint = \"// allow-no-any:\";\n", []int{1}, nil},
		"escaped quotes": {
			".ts", "const hint = \"\\\" // allow-no-any: sample\";\nconst item: any = value;\n", []int{2}, []string{"2  no-any"}},
		"an escaped wide letter": {".ts", "const hint = '\\é' // allow-no-any: sample\nconst item: any = 1;\n", []int{2}, nil},
		"suppressions and an empty catch": {
			".ts", "// @ts-ignore\ntry { work(); } catch (error) { }\n// eslint-disable-next-line rule\n", []int{1, 2, 3},
			[]string{"1  no-ts-ignore", "2  no-empty-catch", "3  no-eslint-disable"}},
		"a brace after an empty catch": {".ts", "try {\n    work()\n} catch {\n}\n", []int{4}, []string{"4  no-empty-catch"}},
		"a comment in an empty catch":  {".ts", "try {\n    work()\n} catch {\n    // explanation\n}\n", []int{5}, []string{"5  no-empty-catch"}},
		"a block comment in it":        {".ts", "try { work(); } catch { /* explanation */\n}\n", []int{2}, []string{"2  no-empty-catch"}},
		"a line with a hash in it":     {".ts", "try {\n} catch {\n  #x\n}\n", []int{4}, []string{"4  no-empty-catch"}},
		"nocheck":                      {".ts", "// @ts-nocheck\n", []int{1}, []string{"1  no-ts-ignore"}},
		"a catch that does something":  {".ts", "try {\n} catch {\n  log()\n}\n", []int{2, 3, 4}, nil},
	})
}

func TestWorkflowsAndPython(t *testing.T) {
	t.Parallel()
	scanAll(t, map[string]scanned{
		"hosted runners": {
			".yml", "jobs:\n  a:\n    runs-on: ubuntu-24.04\n  b:\n    runs-on: [macos-15]\n  c:\n    runs-on: ubuntu-24.04-arm\n",
			[]int{3, 5, 7}, []string{"3  no-hosted-runner", "5  no-hosted-runner", "7  no-hosted-runner"}},
		"self-hosted runner":      {".yml", "jobs:\n  a:\n    runs-on: [self-hosted, macOS, ARM64, ci-scope]\n", []int{3}, nil},
		"a runner in a comment":   {".yml", "# runs-on: ubuntu-latest was the old runner\n", []int{1}, nil},
		"a runner with a reason":  {".yml", "# allow-no-hosted-runner: needs a sandbox test\nruns-on: ubuntu-24.04\n", []int{2}, nil},
		"a runner without reason": {".yml", "# allow-no-hosted-runner:\nruns-on: ubuntu-24.04\n", []int{2}, []string{"1  invalid-suppression", "2  no-hosted-runner"}},
		"pull_request_target":     {".yaml", "on:\n  pull_request_target:\n", []int{2}, []string{"2  no-pull-request-target"}},

		"bare except and noqa":        {".py", "except:\n    pass  # noqa\n", []int{1, 2}, []string{"1  bare-except", "2  no-noqa"}},
		"type: ignore and pass":       {".py", "value = call()  # type: ignore\nexcept Exception:\n    pass\n", []int{1, 2, 3}, []string{"1  no-type-ignore", "2  no-broad-except-pass", "3  no-broad-except-pass"}},
		"pass after an except":        {".py", "except Exception:\n    pass\n", []int{2}, []string{"2  no-broad-except-pass"}},
		"pass after a comment":        {".py", "except Exception:\n    # explanation\n    pass\n", []int{3}, []string{"3  no-broad-except-pass"}},
		"pass after a bare except":    {".py", "except:\n    pass\n", []int{2}, []string{"2  no-broad-except-pass"}},
		"pass that is not in it":      {".py", "except A:\npass\n", []int{2}, nil},
		"pass in one line":            {".py", "except A: pass # why\n", []int{1}, []string{"1  no-broad-except-pass"}},
		"a string of three quotes":    {".py", "a = '''it's\n# allow-no-noqa: x'''\nb = 1  # noqa\n", []int{3}, []string{"3  no-noqa"}},
		"a regex marker in a comment": {".py", "x = 1  # allow-no-noqa: a # noqa\n", []int{1}, nil},
	})
}

func TestSwiftAndGo(t *testing.T) {
	t.Parallel()
	scanAll(t, map[string]scanned{
		"swift": {
			".swift", "let item = try! load()\nlet value = item as! String\n// swiftlint:disable force_cast\ncatch {\n}\n", []int{1, 2, 3, 4},
			[]string{"1  no-try-bang", "2  no-force-cast", "3  no-swiftlint-disable", "4  no-empty-catch"}},
		"swift raw string": {
			".swift", "let marker = #\"text \" // allow-no-force-cast: example\"#\nlet value = source as! String\n", []int{2}, []string{"2  no-force-cast"}},
		"swift raw string with an escape": {
			".swift", "let marker = #\"escaped \\\"# // allow-no-force-cast: example\"#\nlet value = source as! String\n", []int{2}, []string{"2  no-force-cast"}},
		"swift raw string with two backslashes": {
			".swift", "let m = #\"a\\\\\"# // allow-no-force-cast: x\"#\nlet value = source as! String\n", []int{2}, []string{"2  no-force-cast"}},
		"swift raw regex": {
			".swift", "let marker = #/x// allow-no-force-cast: example/#\nlet value = source as! String\n", []int{2}, []string{"2  no-force-cast"}},
		"swift nested comments":    {".swift", "do { try work() } catch { /* outer /* nested */ */\n}\n", []int{2}, []string{"2  no-empty-catch"}},
		"comments do not nest":     {".ts", "do() } catch { /* outer /* nested */ */\n}\n", []int{2}, nil},
		"go":                       {".go", "_ =" + " os.Remove(path)\n//" + "nolint:errcheck\n_ =" + " err\n_ = errs\n", []int{1, 2, 3, 4}, []string{"1  no-ignored-error", "2  no-nolint", "3  no-ignored-error"}},
		"go with a reason":         {".go", "_ =" + " os.Remove(path) // allow-no-ignored-error: may be gone\n", []int{1}, nil},
		"another call in go":       {".go", "_ = client.Close()\n", []int{1}, nil},
		"a language without rules": {".md", "let a: any\n", []int{1}, nil},
	})
}

func TestRust(t *testing.T) {
	t.Parallel()
	scanAll(t, map[string]scanned{
		"rust": {
			".rs", "#![allow(clippy::collapsible_if)]\n#[allow(dead_code)]\n#[cfg_attr(test, allow(unused_variables))]\n" +
				"#[expect(unused)]\n#[rustfmt::skip]\nfn ok() {}\n", []int{1, 2, 3, 4, 5, 6},
			[]string{"1  no-lint-suppression", "2  no-lint-suppression", "3  no-lint-suppression", "4  no-lint-suppression", "5  no-rustfmt-skip"}},
		"rust with a reason":           {".rs", "// allow-no-lint-suppression: generated binding\n#[allow(non_snake_case)]\n", []int{2}, nil},
		"rust ordinary attributes":     {".rs", "#[derive(Debug)]\n#[cfg(test)]\nlet allowed = true;\n", []int{1, 2, 3}, nil},
		"rust attribute of more lines": {".rs", "#[\n    allow(dead_code)\n]\nfn f() {}\n", []int{2}, []string{"1  no-lint-suppression"}},
		"rust attribute with spaces":   {".rs", "#[ allow ( dead_code ) ]\nfn f() {}\n", []int{1}, []string{"1  no-lint-suppression"}},
		"rust cfg_attr of more lines":  {".rs", "#[cfg_attr(\n    test,\n    allow(unused)\n)]\nfn f() {}\n", []int{3}, []string{"1  no-lint-suppression"}},
		"rust reason for more lines":   {".rs", "// allow-no-lint-suppression: generated code\n#[\n    allow(dead_code)\n]\nfn f() {}\n", []int{3}, nil},
		"rust reason inside of it":     {".rs", "#[\n    allow(dead_code) // allow-no-lint-suppression: x\n]\n", []int{2}, nil},
		"rust attribute of the file":   {".rs", "#![\n    allow(dead_code)\n]\n", []int{2}, []string{"1  no-lint-suppression"}},
		"rust derive of more lines":    {".rs", "#[derive(\n    Debug,\n    Clone\n)]\nstruct A;\n", []int{2}, nil},
		"rust line after an attribute": {".rs", "#[\n    allow(dead_code)\n]\nfn f() {}\n", []int{4}, nil},
	})
}

func TestCharactersOutsideOfASCII(t *testing.T) {
	t.Parallel()
	scanAll(t, map[string]scanned{
		// Python's \s, \d, \w, \b and splitlines know all of Unicode.
		"a wide space":              {".ts", "let a:\u00a0any\nlet b:\x1fany\n", []int{1, 2}, []string{"1  no-any", "2  no-any"}},
		"a letter after any":        {".ts", "let a: anyé\n", []int{1}, nil},
		"digits of another script":  {".yml", "runs-on: ubuntu-٢٤\n", []int{1}, []string{"1  no-hosted-runner"}},
		"a letter before a runner":  {".yml", "x: éubuntu-latest\n", []int{1}, nil},
		"every end of line is one":  {".ts", "a\u2028b\u0085c\x1cd\fe\rlet a: any\n", []int{6}, []string{"6  no-any"}},
		"a wide space as an indent": {".py", "except A:\n\u3000pass\n", []int{2}, []string{"2  no-broad-except-pass"}},
	})
}

func scanAll(t *testing.T, tests map[string]scanned) {
	t.Helper()
	for name, test := range tests {
		var got []string
		for _, found := range scan(test.text, test.extension, func(line int) bool { return slices.Contains(test.lines, line) }) {
			got = append(got, strings.Join(strings.SplitN(found, "  ", 3)[:2], "  "))
		}
		if !slices.Equal(got, test.want) {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}

func TestMessages(t *testing.T) {
	t.Parallel()
	got := scan("# allow-no-hosted-runner:\nruns-on: ubuntu-24.04\n", ".yml", func(int) bool { return true })
	want := []string{
		"1  invalid-suppression  allow-no-hosted-runner needs a reason",
		"2  no-hosted-runner  GitHub Actions is not used: CI Scope is the only check; remove this workflow",
	}
	if !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestAnAttributeIsJoinedForTwentyLinesAtMost(t *testing.T) {
	t.Parallel()
	for lines, want := range map[int]int{maxAttributeLines - 1: 1, maxAttributeLines: 0} {
		text := "#[a(\n" + strings.Repeat("x,\n", lines) + "allow(b))]\n"
		if got := scan(text, ".rs", func(int) bool { return true }); len(got) != want {
			t.Errorf("%d lines between: %q", lines, got)
		}
	}
}
