// Package textduplicates finds added blocks that are a copy of other lines of the project, line by line, until task 291
// compares tokens. It is a port of scripts/duplicate_blocks.py (task 270).
package textduplicates

import (
	"context"
	"encoding/binary"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

var (
	extensions     = []string{".py", ".go", ".swift", ".ts", ".tsx", ".js", ".mjs", ".cs"}
	skippedFolders = []string{"tests", "test", "fixtures", "node_modules", "vendor", "Pods", ".build"}
)

// Gate is the check duplicate-blocks.
type Gate struct{}

// ID is the check's id.
func (Gate) ID() string { return "duplicate-blocks" }

// Run compares the added lines with every file: any of them can hold the other copy.
func (g Gate) Run(_ context.Context, in gate.Input) result.Result {
	findings, err := check(in)
	return gate.Found(g.ID(), findings, err)
}

func check(in gate.Input) ([]string, error) {
	if in.MinLines < 2 { // one line is no block, and a run that forgot the number must not pass
		return nil, fmt.Errorf("the shortest copy to report cannot be %d lines", in.MinLines)
	}
	listed, err := in.Project.Files()
	if err != nil {
		return nil, err
	}
	var sources []gitfiles.File
	for _, file := range listed {
		name := path.Base(file.Disk)
		if slices.Contains(extensions, file.Ext()) && !file.Below(skippedFolders) &&
			!strings.Contains(name, ".compiled.") && !strings.Contains(name, ".generated.") && !ignored(file.Disk, in.Ignore) {
			sources = append(sources, file)
		}
	}
	if sources, err = in.Project.Regular(sources); err != nil {
		return nil, err
	}
	texts := make([]string, 0, len(sources))
	for file := range in.Each("read", sources) {
		text, err := in.Project.Read(file)
		if err != nil {
			return nil, err
		}
		texts = append(texts, text)
	}
	added, err := in.Project.Added()
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(sources, func(file gitfiles.File) bool { return !added[file.Name].Empty() }) {
		return nil, nil
	}
	return duplicates(sources, texts, added, in.MinLines), nil
}

// lines are the significant lines of a file: their numbers, and for each text a number of its own.
type lines struct {
	path            string
	numbers, values []int
}

// duplicates gives "<path>:<start>-<end>  duplicates  <path>:<start>-<end>" for the blocks of min lines that are all new.
// The other place is the first one in the order of the files.
func duplicates(sources []gitfiles.File, texts []string, added map[string]gitfiles.LineSet, minimum int) []string {
	known := map[string]int{}
	files := make([]lines, 0, len(sources))
	for at, file := range sources {
		files = append(files, significant(file.Name, texts[at], known))
	}
	places := map[string][]block{} // of the new blocks
	for _, file := range files {
		file.windows(minimum, func(key string, at int, _ block) {
			if file.allNew(at, minimum, added[file.path]) {
				places[key] = nil
			}
		})
	}
	for _, file := range files {
		file.windows(minimum, func(key string, _ int, found block) {
			if before, wanted := places[key]; wanted {
				places[key] = append(before, found)
			}
		})
	}
	var matches []match
	for _, file := range files {
		file.windows(minimum, func(key string, at int, found block) {
			if !file.allNew(at, minimum, added[file.path]) {
				return
			}
			other := slices.IndexFunc(places[key], func(place block) bool {
				return place.path != found.path || place.end < found.start || place.start > found.end
			})
			if other >= 0 {
				matches = append(matches, match{found, places[key][other]})
			}
		})
	}
	return merged(matches)
}

func significant(name, text string, known map[string]int) lines {
	file := lines{path: name}
	for at, line := range result.SplitLines(text) {
		words := strings.FieldsFunc(line, result.IsSpace)
		if !isSignificant(words) {
			continue
		}
		value := strings.Join(words, " ")
		if _, seen := known[value]; !seen {
			known[value] = len(known)
		}
		file.numbers, file.values = append(file.numbers, at+1), append(file.values, known[value])
	}
	return file
}

// isSignificant leaves out blank lines, comments, imports and lines of brackets only.
func isSignificant(words []string) bool {
	if len(words) == 0 {
		return false
	}
	first := words[0]
	for _, comment := range []string{"#", "//", "/*", "*/"} {
		if strings.HasPrefix(first, comment) {
			return false
		}
	}
	switch {
	case first == "*" && len(words) > 1, first == "import" && len(words) > 1:
		return false
	case first == "from" && len(words) > 3 && words[2] == "import":
		return false
	}
	return strings.Trim(strings.Join(words, ""), "][{}(),;") != ""
}

// windows gives every window of the file with its key, which is the same for the same texts.
func (l lines) windows(width int, found func(key string, at int, window block)) {
	var packed []byte
	for _, value := range l.values {
		packed = binary.LittleEndian.AppendUint32(packed, uint32(value))
	}
	for at := 0; at+width <= len(l.values); at++ {
		found(string(packed[4*at:4*(at+width)]), at, block{l.path, l.numbers[at], l.numbers[at+width-1]})
	}
}

func (l lines) allNew(at, width int, added gitfiles.LineSet) bool {
	return !slices.ContainsFunc(l.numbers[at:at+width], func(number int) bool { return !added.Has(number) })
}
