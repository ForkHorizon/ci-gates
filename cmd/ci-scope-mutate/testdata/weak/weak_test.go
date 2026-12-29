// One test that checks its answers and one that does not, for the tests of ci-scope-mutate.
package weak

import "testing"

func TestLarger(t *testing.T) {
	t.Run("first", func(t *testing.T) {
		if got := Larger(2, 1); got != 2 {
			t.Fatal(got)
		}
	})
	t.Run("second", func(t *testing.T) {
		if got := Larger(1, 2); got != 2 {
			t.Fatal(got)
		}
	})
}

// TestValid is weak on purpose: it never looks at the answers.
func TestValid(t *testing.T) {
	Valid(1)
	Count(nil)
}
