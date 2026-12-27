// The owner's patterns of ignored paths, which code-linter reads the same way.
package textduplicates

import (
	"slices"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// ignored says whether a pattern matches the path or one of its folders.
func ignored(name string, patterns []string) bool {
	for {
		if slices.ContainsFunc(patterns, func(pattern string) bool { return ignores(pattern, name) }) {
			return true
		}
		cut := strings.LastIndexByte(name, '/')
		if cut < 0 {
			return false
		}
		name = name[:cut]
	}
}

func ignores(pattern, name string) bool {
	pattern = strings.TrimPrefix(strings.ReplaceAll(result.Strip(pattern), `\`, "/"), "./")
	pattern = strings.TrimPrefix(pattern, "/")
	folder := strings.HasSuffix(pattern, "/")
	pattern = strings.TrimRight(pattern, "/")
	parts := strings.Split(name, "/")
	switch {
	case !strings.Contains(pattern, "/"):
		return slices.Contains(parts, pattern) || !folder && glob(pattern, parts[len(parts)-1])
	case folder:
		return strings.HasPrefix(name, pattern+"/") || glob("**/"+pattern+"/*", name)
	}
	return glob(pattern, name) || glob("**/"+pattern, name)
}

// glob is Python's fnmatch.fnmatchcase, where "*" matches a "/" too.
func glob(pattern, name string) bool {
	want, have := []rune(pattern), []rune(name)
	star, tried := -1, 0 // the last "*" and the place in the name it is tried up to
	at, seen := 0, 0
	for seen < len(have) {
		if at < len(want) && want[at] == '*' {
			star, tried = at, seen
			at++
			continue
		}
		if at < len(want) {
			if size, ok := one(want[at:], have[seen]); ok {
				at, seen = at+size, seen+1
				continue
			}
		}
		if star < 0 {
			return false
		}
		tried++
		at, seen = star+1, tried
	}
	return strings.Trim(string(want[at:]), "*") == ""
}

// one matches the first element of a pattern, which is size characters long, with a character.
func one(pattern []rune, char rune) (size int, ok bool) {
	switch pattern[0] {
	case '?':
		return 1, true
	case '[':
		if end := classEnd(pattern); end > 0 {
			return end + 1, inClass(pattern[1:end], char)
		}
	}
	return 1, pattern[0] == char
}

// classEnd is the place of the "]" that ends "[...]", or 0. One right after "[" or "[!" is a character of the class.
func classEnd(pattern []rune) int {
	from := 1
	if from < len(pattern) && pattern[from] == '!' {
		from++
	}
	if from < len(pattern) && pattern[from] == ']' {
		from++
	}
	for at := from; at < len(pattern); at++ {
		if pattern[at] == ']' {
			return at
		}
	}
	return 0
}

func inClass(class []rune, char rune) bool {
	not := class[0] == '!'
	if not {
		class = class[1:]
	}
	found := false
	for at := 0; at < len(class); at++ {
		if at+2 < len(class) && class[at+1] == '-' {
			found = found || class[at] <= char && char <= class[at+2]
			at += 2
		} else {
			found = found || class[at] == char
		}
	}
	return found != not
}
