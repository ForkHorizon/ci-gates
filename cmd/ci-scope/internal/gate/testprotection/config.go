// The input files: a project's patterns and the owner's approvals.
package testprotection

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// Config is a project's own patterns of test files, beside the built-in ones.
type Config struct{ patterns, exclude []*regexp.Regexp }

// IsTest tells whether the path is a test file; an excluded one never is.
func (c Config) IsTest(path string) bool {
	return !matchesAny(c.exclude, path) && (matchesAny(testFiles, path) || matchesAny(c.patterns, path))
}

// loadConfig reads the file; one that is not there is an empty config.
func loadConfig(path string) (Config, error) {
	var config Config
	raw, err := readIfFile(path)
	if err != nil || raw == nil {
		return config, err
	}
	var document any
	if err := json.Unmarshal(raw, &document); err != nil {
		return config, err
	}
	fields, isObject := document.(map[string]any)
	targets := map[string]*[]*regexp.Regexp{"patterns": &config.patterns, "exclude": &config.exclude}
	for key := range fields {
		isObject = isObject && targets[key] != nil
	}
	if !isObject {
		return config, errors.New("config accepts only patterns and exclude")
	}
	for key, value := range fields {
		items, isArray := value.([]any)
		if !isArray {
			return config, fmt.Errorf("%s must be an array of regular expressions", key)
		}
		for _, item := range items {
			text, isText := item.(string)
			if !isText {
				return config, fmt.Errorf("%s must be an array of regular expressions", key)
			}
			pattern, err := compilePython(text)
			if err != nil {
				return config, err
			}
			*targets[key] = append(*targets[key], pattern)
		}
	}
	return config, nil
}

// anyScript is what Python's classes match; RE2's know ASCII only.
var anyScript = map[string]string{`\w`: result.Word, `\d`: `\p{Nd}`, `\s`: result.Spaces}

var classStart = regexp.MustCompile(`^\[\^?\]?`)

// compilePython compiles a pattern written for Python's re, where RE2 reads the same text differently: {,3} is {0,3},
// a "]" that opens a class is a character of it, $ also matches before a last line break, and \w is a letter or a digit
// of any script. What cannot be said in RE2, such as a look-ahead, is an error.
// ponytail: \b still knows ASCII letters only; a project that needs more writes the characters out.
func compilePython(pattern string) (*regexp.Regexp, error) {
	var out strings.Builder
	inClass := false
	for rest := pattern; rest != ""; {
		pair := rest[:min(2, len(rest))]
		taken, written := pair[:1], pair[:1]
		switch set, negated := anyScript[pair], anyScript[strings.ToLower(pair)]; {
		case set != "" && inClass:
			taken, written = pair, set
		case set != "":
			taken, written = pair, "["+set+"]"
		case negated != "" && inClass:
			return nil, fmt.Errorf("%s inside [...] is not supported in %q: list the characters", pair, pattern)
		case negated != "":
			taken, written = pair, "[^"+negated+"]"
		case pair[0] == '\\':
			taken, written = pair, pair
		case pair[0] == '$' && !inClass:
			written = end
		case pair == "{," && !inClass:
			taken, written = pair, "{0,"
		case pair[0] == '[' && inClass:
			written = `\[`
		case pair[0] == '[':
			taken, inClass = classStart.FindString(rest), true
			written = strings.Replace(taken, "]", `\]`, 1)
		case pair[0] == ']':
			inClass = false
		}
		out.WriteString(written)
		rest = rest[len(taken):]
	}
	return regexp.Compile(out.String())
}

// loadApprovals reads what the owner approved, as a run wrote it: [{"path", "fingerprint"}], a null fingerprint for a
// deletion. A file that is not there approves nothing.
func loadApprovals(path string) ([]gate.File, error) {
	raw, err := readIfFile(path)
	if err != nil || raw == nil {
		return nil, err
	}
	var entries []struct {
		Path        *string
		Fingerprint json.RawMessage
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	approved := make([]gate.File, len(entries))
	for index, entry := range entries {
		if entry.Path == nil {
			return nil, errors.New("an approval needs a path")
		}
		approved[index].Path = *entry.Path
		// A missing fingerprint is an error here: it must not read as the null of an approved deletion.
		if err := json.Unmarshal(entry.Fingerprint, &approved[index].Fingerprint); err != nil {
			return nil, err
		}
	}
	return approved, nil
}

// readIfFile gives nil for no path and for a path without a regular file.
func readIfFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if path == "" || errors.Is(err, fs.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return nil, nil
	}
	return os.ReadFile(path)
}
