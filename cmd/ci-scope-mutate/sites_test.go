// Tests each kind of change on small sources, and the sample.
package main

import (
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// changes lists the sites of a source as "kind: before -> after".
func changes(t *testing.T, texts ...string) []string {
	t.Helper()
	files := make([]*source, 0, len(texts))
	for i, text := range texts {
		name := fmt.Sprintf("f%d.go", i)
		files = append(files, &source{name, name, text})
	}
	sites, err := findSites(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, site := range sites {
		found = append(found, site.kind+": "+site.before()+" -> "+site.after())
	}
	return found
}

func expect(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestEveryComparisonIsFlipped(t *testing.T) {
	for operator, opposite := range map[string]string{"==": "!=", "!=": "==", "<": ">=", ">=": "<", ">": "<=", "<=": ">"} {
		expect(t, changes(t, "package p\nvar x = a "+operator+" b\n"),
			"comparison flipped: var x = a "+operator+" b -> var x = a "+opposite+" b")
	}
	expect(t, changes(t, "package p\nvar x = a + b & c\n"))
}

func TestConditionsAreNegated(t *testing.T) {
	expect(t, changes(t, "package p\nfunc f() {\nif x := g(); x || y {\n}\n}\n"),
		"condition negated: if x := g(); x || y { -> if x := g(); !(x || y) {")
	expect(t, changes(t, "package p\nfunc f() {\nfor i := 0; ok(i); i++ {\n}\n}\n"),
		"condition negated: for i := 0; ok(i); i++ { -> for i := 0; !(ok(i)); i++ {")
	// No condition to negate.
	expect(t, changes(t, "package p\nfunc f() {\nfor {\n}\nfor range x {\n}\n}\n"))
}

func TestTrueAndFalseAreSwapped(t *testing.T) {
	expect(t, changes(t, "package p\nvar a = true\nvar b = false\n"),
		"True/False swapped: var a = true -> var a = false", "True/False swapped: var b = false -> var b = true")
	// Negating the condition too would be the same mutant twice.
	expect(t, changes(t, "package p\nfunc f() {\nfor true {\n}\n}\n"), "True/False swapped: for true { -> for false {")
}

func TestReturnedValueBecomesTheZeroOfItsType(t *testing.T) {
	declared := "package p\ntype S struct{}\ntype N int\ntype L []int\ntype A [2]int\ntype I interface{}\ntype O pkg.T\ntype G[T any] struct{}\n"
	for of, zero := range map[string]string{
		"bool": "false", "string": `""`, "int": "0", "byte": "0", "float64": "0", "error": "nil", "any": "nil",
		"*S": "nil", "[]int": "nil", "map[string]int": "nil", "chan int": "nil", "func()": "nil", "interface{}": "nil",
		"[2]int": "[2]int{}", "struct{}": "struct{}{}",
		"S": "S{}", "N": "0", "L": "nil", "A": "A{}", "I": "nil", "O": "*new(O)", "G[int]": "G[int]{}",
		"time.Duration": "*new(time.Duration)", "T": "*new(T)", "((int))": "0", "((S))": "(S){}",
	} {
		expect(t, changes(t, "package p\nfunc f() "+of+" { return x }\n", declared),
			"return value dropped: func f() "+of+" { return x } -> func f() "+of+" { return "+zero+" }")
	}
}

func TestEachReturnedValueIsItsOwnMutant(t *testing.T) {
	expect(t, changes(t, "package p\nfunc f() (a, b int, err error) {\nreturn x, y, z\n}\n"),
		"return value dropped: return x, y, z -> return 0, y, z",
		"return value dropped: return x, y, z -> return x, 0, z",
		"return value dropped: return x, y, z -> return x, y, nil")
	expect(t, changes(t, "package p\nfunc f() (int, error) { return g() }\n"),
		"return value dropped: func f() (int, error) { return g() } -> func f() (int, error) { return 0, nil }")
	// A function literal returns its own types, not those of the function around it.
	expect(t, changes(t, "package p\nfunc f() string {\ng := func() int {\nreturn x\n}\nreturn y\n}\n"),
		"return value dropped: return x -> return 0", `return value dropped: return y -> return ""`)
	expect(t, changes(t, "package p\nfunc f() (a int) { return }\nfunc g() { return }\n"))
}

func TestAReturnThatWouldNotChangeIsNoSite(t *testing.T) {
	for of, value := range map[string]string{"error": "nil", "ast.Expr": "nil", "int": "0", "time.Duration": "0",
		"string": `""`, "S": "S{}"} {
		expect(t, changes(t, "package p\nfunc f() "+of+" { return "+value+" }\n", "package p\ntype S struct{}\n"))
	}
	expect(t, changes(t, "package p\nfunc Zero[T any]() T { return *new(T) }\n"))
	expect(t, changes(t, "package p\nfunc f() bool { return true }\n"),
		"True/False swapped: func f() bool { return true } -> func f() bool { return false }")
	// These look empty but are not the zero value.
	expect(t, changes(t, "package p\nfunc f() any { return 0 }\n"),
		"return value dropped: func f() any { return 0 } -> func f() any { return nil }")
	expect(t, changes(t, "package p\nfunc f() []int { return []int{} }\n"),
		"return value dropped: func f() []int { return []int{} } -> func f() []int { return nil }")
}

func TestAPlaceOverSeveralLinesIsLeftOut(t *testing.T) {
	expect(t, changes(t, "package p\nfunc f() int {\nif a ||\nb {\n}\nreturn g(\n1)\n}\nvar x = a ==\nb\n"))
}

func TestALongLineIsCutAsMutatePyDoes(t *testing.T) {
	start := "var x = `" + strings.Repeat("é", 200) + "` "
	cut := string([]rune(start)[:160])
	expect(t, changes(t, "package p\n"+start+"== y\n"), "comparison flipped: "+cut+" -> "+cut)
}

func TestTheSampleDependsOnlyOnSeedAndCount(t *testing.T) {
	text := "package p\n" + strings.Repeat("var _ = a == b\n", 50)
	pick := func(count int, seed uint64) []int {
		sites, err := findSites([]*source{{"f.go", "f.go", text}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		var lines []int
		for _, site := range sample(sites, count, seed) {
			lines = append(lines, site.line)
		}
		return lines
	}
	first := pick(20, 7)
	if len(first) != 20 || !reflect.DeepEqual(first, pick(20, 7)) {
		t.Errorf("not the same 20 sites: %v, %v", first, pick(20, 7))
	}
	// Fixed: a change of the order would make shares measured before it impossible to repeat.
	if want := []int{33, 40, 23, 42, 36}; !reflect.DeepEqual(first[:5], want) {
		t.Errorf("first sites %v, want %v", first[:5], want)
	}
	if reflect.DeepEqual(first, pick(20, 8)) {
		t.Error("another seed gives the same sites")
	}
	if all := pick(500, 7); len(all) != 50 {
		t.Errorf("%d sites, want all 50", len(all))
	}
}

// siteTexts lists the sites of the package in dir as changes does.
func siteTexts(t *testing.T, dir string) []string {
	t.Helper()
	_, opened, unlock, err := open(t.Context(), dir, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	sites, err := findSites(opened.files, opened.packages)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, site := range sites {
		found = append(found, site.before()+" -> "+site.after())
	}
	return found
}

// An empty literal is the zero value of a struct, not of a map or an interface: the type decides, in any package.
func TestTypesOfOtherPackagesAreLookedUp(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.com/types\n\ngo 1.26\n")
	write(t, filepath.Join(dir, "sub", "sub.go"), "package other\n\nimport \"net/http\"\n\ntype Headers http.Header\n")
	write(t, filepath.Join(dir, "types.go"), `package types

import (
	"io"
	web "net/http"
	"time"

	"example.com/types/sub"
)

type empty struct{}

func (empty) Read([]byte) (int, error) { return 0, nil }

func Reader() io.Reader { return empty{} }
func Head() web.Header { return web.Header{} }
func Heads() other.Headers { return other.Headers{} }
func Same() time.Time { return time.Time{} }
func Now() time.Time { return time.Now() }
func Wait() time.Duration { return time.Second }
`)
	expect(t, siteTexts(t, dir),
		"func Reader() io.Reader { return empty{} } -> func Reader() io.Reader { return nil }",
		"func Head() web.Header { return web.Header{} } -> func Head() web.Header { return nil }",
		"func Heads() other.Headers { return other.Headers{} } -> func Heads() other.Headers { return nil }",
		"func Now() time.Time { return time.Now() } -> func Now() time.Time { return time.Time{} }",
		"func Wait() time.Duration { return time.Second } -> func Wait() time.Duration { return 0 }")
}

func TestAHiddenTypeNameStillGivesAMutantThatCompiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.com/hidden\n\ngo 1.26\n")
	text := `package hidden

import "time"

type S struct{ N int }

type G[S any] struct{ v S }

func (g G[S]) Method() S { return g.v }
func Shadow[S any](v S) S { return v }
func Param(S S) S { return S }
func Pair(S S) (S, error) { return pair(S) }
func pair(v S) (S, error) { return v, nil }
func Package(time time.Time) time.Time { return time.UTC() }
func New[T any](new T) T { return new }
func Local() any {
	type S struct{ M int }
	return func() S { return S{1} }
}
`
	write(t, filepath.Join(dir, "hidden.go"), text)
	write(t, filepath.Join(dir, "hidden_test.go"), "package hidden\n\nimport \"testing\"\n\nfunc TestNone(t *testing.T) {}\n")
	_, opened, unlock, err := open(t.Context(), dir, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	sites, err := findSites(opened.files, opened.packages)
	if err != nil {
		t.Fatal(err)
	}
	if len(sites) != 9 {
		t.Errorf("%d sites, want 9", len(sites))
	}
	for _, place := range sites {
		if strings.Contains(place.before(), "New[T any]") {
			continue // the type parameter and new are both hidden: nothing can name the zero value here
		}
		write(t, place.file.path, place.mutant())
		if found, err := goTest(t.Context(), dir, time.Minute); err != nil || found.notCompiled {
			t.Errorf("%s: %+v, %v", place.after(), found, err)
		}
	}
}

func TestAFileThatDoesNotParseIsAnError(t *testing.T) {
	if sites, err := findSites([]*source{{"f.go", "f.go", "package"}}, nil); err == nil || !strings.Contains(err.Error(), "f.go:1") {
		t.Errorf("%v, %v", sites, err)
	}
}

// A variable with the name of the type hides it, so the type cannot be written there.
func TestAVariableHidesTheTypeOfItsName(t *testing.T) {
	for _, body := range []string{"S := s[0]; return S", "for S := range s { return s[S] }", "for _, S := range s { return S }"} {
		found := changes(t, "package p\ntype S struct{ N int }\nfunc f(s []S) S { "+body+" }\n")
		if len(found) != 1 || !strings.Contains(found[0], "return ciScopeMutateZero0()") {
			t.Errorf("%s: %q", body, found)
		}
	}
}

func TestALineCommentDoesNotChangeTheLine(t *testing.T) {
	sites, err := findSites([]*source{{"f.go", "f.go", "package p\n\n//line other.go:100\nvar x = a == b\n"}}, nil)
	if err != nil || len(sites) != 1 || sites[0].line != 4 {
		t.Errorf("%+v, %v", sites, err)
	}
}
