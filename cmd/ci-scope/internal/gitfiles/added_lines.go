// The line numbers a change adds to each file.
package gitfiles

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Added is a file with the numbers of its new lines, counted from 1 as git counts them: only "\n" ends a line.
type Added struct {
	Path  string
	Lines []int
	Text  string // of a file that is only on disk; git has the others
}

// AddedLines lists the changed files that are wanted, and in the working tree the untracked ones.
func AddedLines(ctx context.Context, root string, changes Changes, wanted func(path string) bool) ([]Added, error) {
	listed, err := Git(ctx, root, "diff", "--name-status", "-z", "-M", "--diff-filter=ACMRT", "--ignore-submodules=none", changes.Revision(), "--")
	if err != nil {
		return nil, err
	}
	var found []Added
	for tokens := strings.Split(listed, "\x00"); len(tokens) > 1 && tokens[0] != ""; {
		count := 1
		if strings.ContainsAny(tokens[0][:1], "RC") {
			count = 2 // a renamed file is diffed with its old path too, so only lines that really changed are new
		}
		if len(tokens) <= count {
			break
		}
		paths := tokens[1 : count+1]
		tokens = tokens[count+1:]
		path := paths[count-1]
		if !wanted(path) {
			continue
		}
		// Every option here is one a project's git config or .gitattributes could set to hide lines.
		args := append([]string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "--text", "-M", "--unified=0",
			"--inter-hunk-context=0", "--ignore-submodules=none", changes.Revision(), "--"}, paths...)
		diff, err := Git(ctx, root, args...)
		if err != nil {
			return nil, err
		}
		found = append(found, Added{Path: path, Lines: hunkLines(diff)})
	}
	if changes.Committed {
		return found, nil
	}
	untracked, err := Untracked(ctx, root, wanted)
	for _, path := range slices.Sorted(maps.Keys(untracked)) {
		added := Added{Path: path, Text: untracked[path]}
		for number := range Lines(added.Text) {
			added.Lines = append(added.Lines, number+1)
		}
		found = append(found, added)
	}
	return found, err
}

var hunk = regexp.MustCompile(`(?m)^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// hunkLines are the new lines of a diff without context: exactly the new side of each hunk. A line of the file itself
// never starts with "@@" in a diff.
func hunkLines(diff string) []int {
	var lines []int
	for _, match := range hunk.FindAllStringSubmatch(diff, -1) {
		first, _ := strconv.Atoi(match[1])
		count := 1
		if match[2] != "" {
			count, _ = strconv.Atoi(match[2])
		}
		for line := first; line < first+count; line++ {
			lines = append(lines, line)
		}
	}
	return lines
}

// Untracked are the regular files on disk that git neither has nor ignores, by path.
func Untracked(ctx context.Context, root string, wanted func(path string) bool) (map[string]string, error) {
	listed, err := Git(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for path := range strings.SplitSeq(listed, "\x00") {
		if path == "" || !wanted(path) || !isFile(root, path) {
			continue
		}
		content, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			return nil, err
		}
		files[path] = string(content)
	}
	return files, nil
}

// Lines splits a file as git numbers its lines, without the "\r" of a CRLF ending.
func Lines(content string) []string {
	if content == "" {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	for index, line := range lines {
		lines[index] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

// isFile tells whether the path is a regular file on disk, not a link to one.
func isFile(root, path string) bool {
	info, err := os.Lstat(filepath.Join(root, path))
	return err == nil && info.Mode().IsRegular()
}
