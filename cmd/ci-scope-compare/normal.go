// The normal form of a text: placeholders for what differs between any two runs.
package main

import (
	"regexp"
	"slices"
	"strings"
)

// normal puts placeholders in the place of paths.
type normal struct {
	paths   *strings.Replacer
	folder  string      // of the slot
	inside  [][2]string // paths in it, the longer ones first, and their placeholders
	randoms []string    // the temporary folders that this side used, each with the name that followed it in a path
}

func (s *slot) normal(root, server string) normal {
	n := normal{folder: s.folder}
	var pairs []string
	for _, name := range [][2]string{{root, "<root>"}, {s.gates(), "<gates>"}, {s.home, "<home>"}, {s.tmp, "<tmp>"}} {
		pairs = append(pairs, name[0], name[1]) // the first that fits counts
		n.inside = append(n.inside, [2]string{strings.TrimPrefix(name[0], s.folder), name[1]})
	}
	if server != "" {
		pairs = append(pairs, server, "<server>")
	}
	n.paths = strings.NewReplacer(append(pairs, s.folder, "<work>")...)
	return n
}

// random is the part of a temporary name that no two runs share. Only names the two run paths make are listed, and those
// of mktemp on macOS, which ignores TMPDIR when a project's script gives it no folder: anything else that differs is a difference.
var (
	random     = regexp.MustCompile(`(<tmp>/ci-scope-(?:config|list|tree|output|cli)-)[A-Za-z0-9_]+`)
	mktemp     = regexp.MustCompile(`(/var/folders/[a-z0-9_]+/[a-z0-9_]+/T/tmp\.)[A-Za-z0-9]{10}\b`)
	randomName = regexp.MustCompile(`(?:ci-scope-(?:config|list|tree|output|cli)-[A-Za-z0-9_]+|\btmp\.[A-Za-z0-9]{10})/[A-Za-z0-9_.-]+`)
)

// learn collects the temporary names of a side: of a name that was cut only the end is left, which no pattern would know.
// That end may be one letter, as of any other folder, so the name after it must be the one that was seen there.
func (n normal) learn(texts ...string) normal {
	n.randoms = nil
	for _, text := range texts {
		n.randoms = append(n.randoms, randomName.FindAllString(text, -1)...)
	}
	slices.Sort(n.randoms)
	n.randoms = slices.Compact(n.randoms)
	return n
}

const cutMark = "…"

func (n normal) text(text string) string {
	parts := strings.Split(n.paths.Replace(text), cutMark)
	for at := range parts {
		if at > 0 {
			parts[at] = n.ending(parts[at])
		}
		if at < len(parts)-1 {
			parts[at] = n.beginning(parts[at])
		}
	}
	return mktemp.ReplaceAllString(random.ReplaceAllString(strings.Join(parts, cutMark), "$1<random>"), "$1<random>")
}

// ending is a text whose beginning was cut off: it may start in the middle of this side's own folder or of a temporary name.
func (n normal) ending(text string) string {
	for at := range len(n.folder) + 1 {
		rest, own := strings.CutPrefix(text, n.folder[at:])
		if !own {
			continue
		}
		for _, name := range n.inside {
			if after, is := strings.CutPrefix(rest, name[0]); is && (after == "" || strings.ContainsAny(after[:1], "/'\" :,;)")) {
				return name[1] + after
			}
		}
	}
	for _, path := range n.randoms {
		name, next, _ := strings.Cut(path, "/")
		word := strings.LastIndexAny(name, "-.") + 1
		for at := range len(name) {
			after, own := strings.CutPrefix(text, name[at:]+"/"+next)
			if own && (after == "" || strings.ContainsAny(after[:1], "/'\" :,;)")) {
				return name[min(at, word):word] + "<random>/" + next + after
			}
		}
	}
	return text
}

// beginning is a text whose end was cut off, maybe inside the random name of this tool's folder.
func (n normal) beginning(text string) string {
	for end := len(n.folder); end > strings.LastIndex(n.folder, "-")+1; end-- {
		if before, own := strings.CutSuffix(text, n.folder[:end]); own {
			return before + "<work>"
		}
	}
	return text
}

func (n normal) texts(texts []string) []string {
	found := make([]string, 0, len(texts))
	for _, text := range texts {
		found = append(found, n.text(text))
	}
	return found
}
