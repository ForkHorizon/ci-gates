// What a run asks git about its changes, with the commands of the Python gates.
package gitfiles

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// gitLimit is how long one check could run as a command.
const gitLimit = 30 * time.Minute

// question is what a run asks git about its changes.
type question struct {
	ctx            context.Context
	root, revision string
	limit          time.Duration // of one command
	wrong          error         // why there is no revision
	untracked      func() ([]string, error)
}

// Python read git's output as text: every "\r" and "\r\n" was a "\n".
var newlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// git runs exactly the command the Python gates ran: paths are patterns, and what is not UTF-8 is an error.
func (q question) git(args ...string) (string, error) {
	if q.wrong != nil {
		return "", q.wrong
	}
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return FromHook(name)
	})
	ctx, cancel := context.WithTimeout(q.ctx, q.limit)
	defer cancel()
	output, err := plain(ctx, q.root, env, "", args...)
	if ctx.Err() != nil && q.ctx.Err() == nil {
		return "", fmt.Errorf("git %s did not end in %s", args[0], q.limit)
	}
	if err != nil {
		return "", err
	}
	if !utf8.ValidString(output) {
		return "", fmt.Errorf("git %s %s printed text that is not UTF-8", args[0], args[len(args)-1])
	}
	return newlines.Replace(output), nil
}

func (q question) names(args ...string) ([]string, error) {
	output, err := q.git(args...)
	return splitNames(output), err
}

func (q question) newFiles() (map[string]struct{}, error) {
	names, err := q.names("diff", "--name-only", "-z", "--diff-filter=A", q.revision, "--")
	if err != nil {
		return nil, err
	}
	untracked, err := q.untracked()
	found := map[string]struct{}{}
	for _, name := range slices.Concat(names, untracked) {
		found[name] = struct{}{}
	}
	return found, err
}

func (q question) addedLines() (map[string]LineSet, error) {
	changed, err := q.changedFiles()
	if err != nil {
		return nil, err
	}
	found := map[string]LineSet{}
	for _, paths := range changed {
		name := paths[len(paths)-1]
		if regular, err := isRegular(filepath.Join(q.root, name)); err != nil {
			return nil, err
		} else if !regular {
			continue
		}
		// A renamed file is diffed with its old path too, so only lines that really changed are new.
		diff, err := q.git(append([]string{"diff", "--no-ext-diff", "-M", "--unified=0", q.revision, "--"}, paths...)...)
		if err != nil {
			return nil, err
		}
		lines, err := addedIn(diff)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		found[name] = LineSet{some: lines}
	}
	untracked, err := q.wholeFiles()
	maps.Copy(found, untracked)
	return found, err
}

// changedFiles has, for every added, changed or renamed file, its path, and before it the old one if it was renamed.
func (q question) changedFiles() ([][]string, error) {
	listed, err := q.git("diff", "--name-status", "-z", "-M", "--diff-filter=ACMRT", q.revision, "--")
	if err != nil {
		return nil, err
	}
	var files [][]string
	for tokens := strings.Split(listed, "\x00"); tokens[0] != ""; {
		count := 1
		if strings.ContainsAny(tokens[0][:1], "RC") {
			count = 2
		}
		if len(tokens) <= count+1 { // after the last path there is an empty token
			return nil, errors.New("the list of the changed files is cut short")
		}
		files, tokens = append(files, tokens[1:count+1]), tokens[count+1:]
	}
	return files, nil
}

// wholeFiles is every line of the untracked files.
func (q question) wholeFiles() (map[string]LineSet, error) {
	untracked, err := q.untracked()
	if err != nil {
		return nil, err
	}
	found := map[string]LineSet{}
	for _, name := range untracked {
		regular, err := isRegular(filepath.Join(q.root, name))
		if err != nil {
			return nil, err
		}
		if !regular {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(q.root, name))
		if err != nil {
			return nil, err
		}
		found[name] = FirstLines(len(result.SplitLines(result.Decode(raw))))
	}
	return found, nil
}
