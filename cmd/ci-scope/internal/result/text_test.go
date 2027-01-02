// The text rules that other packages use: what each gives is what Python 3 gives for the same input.
package result

import "testing"

func TestDecodeGivesOneMarkForEachBrokenCharacter(t *testing.T) {
	for _, row := range []struct{ name, bytes, want string }{
		{"valid", "h\u00e9", "h\u00e9"},
		{"a wrong byte between letters", "a\xffb", "a\ufffdb"},
		{"two wrong bytes", "\xff\xff", "\ufffd\ufffd"},
		{"cut at the end", "a\xe2\x82", "a\ufffd"},
		{"cut before a letter", "\xf0\x9f\x98A", "\ufffdA"},
		{"a wrong second byte", "\xe2(\xa1", "\ufffd(\ufffd"},
		{"half a surrogate pair", "\xed\xa0\x80", "\ufffd\ufffd\ufffd"},
	} {
		t.Run(row.name, func(t *testing.T) {
			if got := Decode([]byte(row.bytes)); got != row.want {
				t.Errorf("Decode(%q) = %q, want %q", row.bytes, got, row.want)
			}
		})
	}
}

func TestExportedTextRules(t *testing.T) {
	for _, row := range []struct{ name, got, want string }{
		{"Head", Head("h\u00e9llo", 2), "h\u00e9"},
		{"Head of a short text", Head("h\u00e9", 5), "h\u00e9"},
		{"Tail", Tail("hell\u00f6", 2), "l\u00f6"},
		{"Tail of a short text", Tail("\u00f6", 5), "\u00f6"},
		{"Strip", Strip("\x1c a b\u2003"), "a b"},
		{"ASCIIDigits", ASCIIDigits("x\u0664\u0662-\U0001d7d7"), "x42-9"},
	} {
		if row.got != row.want {
			t.Errorf("%s: %q, want %q", row.name, row.got, row.want)
		}
	}
}

func TestPatternKnowsPythonsClasses(t *testing.T) {
	word := Pattern(`{<}id{s}{d}{>}`)
	for text, want := range map[string]bool{"id 4": true, "id\u2003\u0664": true, "\u00e9id 4": false, "id 4x": false, "ID 4": false} {
		if got := word.MatchString(text); got != want {
			t.Errorf("Pattern on %q: %v, want %v", text, got, want)
		}
	}
	folded := PatternIgnoringCase(`{<}id{>}`)
	for text, want := range map[string]bool{"ID": true, "\u0130d": true, "\u0131D": true, "xid": false} {
		if got := folded.MatchString(text); got != want {
			t.Errorf("PatternIgnoringCase on %q: %v, want %v", text, got, want)
		}
	}
}

func TestFitCountsBytesAndCutsBetweenLetters(t *testing.T) {
	for _, row := range []struct {
		text  string
		limit int
		want  string
	}{
		{"a  b\nc", 5, "a b c"},
		{"abcdef", 6, "abcdef"},
		{"abcdefg", 6, "abc\u2026"},
		{"\u00e9\u00e9\u00e9\u00e9", 7, "\u00e9\u00e9\u2026"},
		{"\u00e9\u00e9\u00e9\u00e9", 6, "\u00e9\u2026"},
		{"abcdef", 3, "\u2026"},
	} {
		if got := Fit(row.text, row.limit); got != row.want {
			t.Errorf("Fit(%q, %d) = %q, want %q", row.text, row.limit, got, row.want)
		}
	}
}

func TestOnlyRunnerConfigNeedsEveryFindingToBeOne(t *testing.T) {
	owner, other := Finding{File: "Makefile", Rule: ownerRules[0]}, Finding{File: "a_test.go", Rule: "test-deleted"}
	for _, row := range []struct {
		name        string
		digest      Digest
		only, other bool
	}{
		{"nothing read", Digest{}, false, false},
		{"only the owner's", Digest{Findings: []Finding{owner, owner}}, true, false},
		{"one counted only", Digest{Findings: []Finding{owner}, Unread: 1}, false, false},
		{"a test among them", Digest{Findings: []Finding{owner, other}}, false, true},
	} {
		if got := row.digest.OnlyRunnerConfig(); got != row.only {
			t.Errorf("%s: OnlyRunnerConfig %v, want %v", row.name, got, row.only)
		}
		if got := row.digest.HasOther(); got != row.other {
			t.Errorf("%s: HasOther %v, want %v", row.name, got, row.other)
		}
	}
}
