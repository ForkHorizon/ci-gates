// Package weak is a tiny package with one good test and one that checks nothing, for the tests of ci-scope-mutate.
package weak

// Larger is tested well: every change here is caught.
func Larger(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// Valid is called by a test that ignores the answer: every change here survives.
func Valid(n int) bool { return n >= 0 }

// Count does not compile once its returned value is replaced: total is then never used.
func Count(names []string) int {
	total := len(names)
	return total
}
