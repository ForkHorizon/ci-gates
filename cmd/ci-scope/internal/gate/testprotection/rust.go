// Rust: tests moved to other files, and Cargo.toml keys that turn tests off.
package testprotection

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

const (
	space   = `[` + result.Spaces + `]`
	letter  = `[` + result.Word + `]`
	wordEnd = `(?:[^` + result.Word + `]|$)` // \b after a word: Go's own \b knows ASCII only
)

var (
	rustTest = regexp.MustCompile(`#\[(?:` + letter + `+::)*test(?:[^` + result.Word + `\]][^\]]*)?\](?:` + space + `*#\[[^\]]*\])*` +
		space + `*(?:pub(?:\([^)]*\))?` + space + `+)?(?:async` + space + `+)?fn` + space + `+(` + letter + `+)` + space + `*\(`)
	rustAssert = regexp.MustCompile(`assert` + letter + `*!`)
	cargoKey   = regexp.MustCompile(`^(?:(?:autotests|autobenches|harness)` + space + `*=|test` + space + `*=` + space + `*(?:true|false)` + wordEnd + `)`)
)

// rustTests maps each test function of a file to the number of assert macros in its body, the larger one for a name
// that is there twice.
func rustTests(text string) map[string]int {
	found := map[string]int{}
	for _, match := range rustTest.FindAllStringSubmatchIndex(text, -1) {
		name, body := text[match[2]:match[3]], braces(text[match[1]:])
		asserts := 0
		for _, at := range rustAssert.FindAllStringIndex(body, -1) {
			if before, _ := utf8.DecodeLastRuneInString(body[:at[0]]); at[0] == 0 || !isWord(before) {
				asserts++
			}
		}
		found[name] = max(found[name], asserts)
	}
	return found
}

func isWord(char rune) bool { return char == '_' || unicode.IsLetter(char) || unicode.IsNumber(char) }

// braces is the text up to the end of its first {...}, or all of it when they never balance.
func braces(text string) string {
	depth := 0
	for index := range len(text) {
		switch text[index] {
		case '{':
			depth++
		case '}':
			if depth == 1 {
				return text[:index+1]
			}
			depth = max(depth-1, 0)
		}
	}
	return text
}

// movedIntact: a deleted Rust test file is a move when every test in it, with at least its assertions, lives on.
func (s Scan) movedIntact(ctx context.Context, path string) (bool, error) {
	if !strings.HasSuffix(path, ".rs") {
		return false, nil
	}
	content, _, err := gitfiles.At(s.Changes.Old()).File(ctx, s.Root, path)
	old := rustTests(content)
	if err != nil || len(old) == 0 {
		return false, err
	}
	now, err := s.rustTestsNow(ctx, path)
	if err != nil {
		return false, err
	}
	for name, asserts := range old {
		if left, found := now[name]; !found || left < asserts {
			return false, nil
		}
	}
	return true, nil
}

// rustTestsNow are the tests of every Rust file after the change but the one that is removed.
func (s Scan) rustTestsNow(ctx context.Context, removed string) (map[string]int, error) {
	isOther := func(path string) bool { return strings.HasSuffix(path, ".rs") && path != removed }
	tree, err := s.after()
	if err != nil {
		return nil, err
	}
	files, err := tree.Files(ctx, s.Root, isOther)
	if err != nil {
		return nil, err
	}
	if !s.Changes.Committed { // a test can have moved to a file that is not added yet
		untracked, err := gitfiles.Untracked(ctx, s.Root, isOther)
		if err != nil {
			return nil, err
		}
		maps.Copy(files, untracked)
	}
	found := map[string]int{}
	for _, content := range files {
		for name, asserts := range rustTests(content) {
			found[name] = max(found[name], asserts)
		}
	}
	return found, nil
}

// cargoTestKeys are the lines of a Cargo.toml that change which tests are built or run: [[test]] tables, autotests,
// harness, test = ...
func cargoTestKeys(content string) any {
	section, keys := "", []string{}
	for _, raw := range result.SplitLines(content) {
		line, _, _ := strings.Cut(raw, "#")
		line = result.Strip(line)
		switch {
		case line == "":
		case line[0] == '[':
			section = line
			if section == "[[test]]" {
				keys = append(keys, section)
			}
		case section == "[[test]]" || cargoKey.MatchString(line):
			keys = append(keys, section+" "+line)
		}
	}
	slices.Sort(keys)
	return keys
}
