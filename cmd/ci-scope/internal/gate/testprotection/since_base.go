// One list of what the comparisons of the working tree with HEAD and with the base show.
package testprotection

import "slices"

// testEdits are the rules of an edit to an existing test file.
var testEdits = []string{"test-deleted", "test-renamed", "test-modified"}

// committedBefore ends the message of an edit that is not in the last changes. With an old origin/main it can be an edit
// that main has already. The hook shows 90 characters of a message.
const committedBefore = "; already committed (not yours? git fetch)"

// sameEdit: git can pair a rename with the base in another way than with HEAD, and an edit of one test is told once.
func sameEdit(a, b Finding) bool {
	return a == b || a.Path == b.Path && slices.Contains(testEdits, a.Rule) && slices.Contains(testEdits, b.Rule)
}

// withBase adds to what the comparison with HEAD shows what only the one with the base does, each before the next that
// both show. What HEAD shows keeps git's order.
func withBase[T any](atHead, sinceBase []T, same func(a, b T) bool) []T {
	at := len(atHead)
	for _, one := range slices.Backward(sinceBase) {
		if known := slices.IndexFunc(atHead, func(other T) bool { return same(one, other) }); known >= 0 {
			at = known
		} else {
			atHead = slices.Insert(atHead, at, one)
		}
	}
	return atHead
}
