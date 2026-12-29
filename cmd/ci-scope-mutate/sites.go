// The places of a package that can be changed, and the random sample of them.
package main

import (
	"cmp"
	"go/ast"
	"go/parser"
	"go/token"
	"math/rand/v2"
	"slices"
	"strings"
)

// The kinds of change, named as mutate.py names them, so both outputs can be read together.
const (
	comparison = "comparison flipped"
	condition  = "condition negated"
	boolean    = "True/False swapped"
	returned   = "return value dropped"
)

// source is one file of the package.
type source struct {
	path, name string // on disk; relative to the module, with slashes
	text       string
}

// site is one place to change: the bytes start to end of its file become text. tail goes to the end of the file.
type site struct {
	file       *source
	line       int
	kind       string
	start, end int
	text, tail string
}

func (s site) mutant() string { return s.file.text[:s.start] + s.text + s.file.text[s.end:] + s.tail }

// before and after are the changed line in the file and in the mutant. A site never spans lines.
func (s site) before() string { return s.lineOf(s.file.text) }

func (s site) after() string { return s.lineOf(s.mutant()) }

func (s site) lineOf(text string) string {
	from := strings.LastIndexByte(text[:s.start], '\n') + 1
	line, _, _ := strings.Cut(text[from:], "\n")
	line = strings.TrimSpace(line)
	if runes := []rune(line); len(runes) > 160 {
		return string(runes[:160])
	}
	return line
}

// findSites lists every place to change in the files of one package, by file and position. packages are those it
// imports.
func findSites(files []*source, packages map[string]listed) ([]site, error) {
	fset := token.NewFileSet()
	library := &library{packages, map[string]map[string]declared{}}
	own := map[string]declared{}
	parsed := make([]*ast.File, 0, len(files))
	scopes := make([]*typeScope, 0, len(files))
	for _, file := range files {
		tree, err := parser.ParseFile(fset, file.path, file.text, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		scopes = append(scopes, library.scope(tree, own))
		parsed = append(parsed, tree)
	}
	var sites []site
	for i, tree := range parsed {
		finder := &finder{fset: fset, file: files[i], types: scopes[i]}
		finder.walk(tree, nil, nil)
		finder.sites = slices.DeleteFunc(finder.sites, func(one site) bool { // return *new(T) already is the zero value
			return one.mutant() == one.file.text
		})
		slices.SortStableFunc(finder.sites, func(a, b site) int {
			return cmp.Or(a.start-b.start, a.end-b.end, strings.Compare(a.kind, b.kind))
		})
		sites = append(sites, finder.sites...)
	}
	return sites, nil
}

// sample picks count sites. The same sites, count and seed always give the same ones in the same order.
func sample(sites []site, count int, seed uint64) []site {
	picked := slices.Clone(sites)
	rand.New(rand.NewPCG(seed, 0)).Shuffle(len(picked), func(i, j int) { picked[i], picked[j] = picked[j], picked[i] })
	return picked[:min(count, len(picked))]
}
