// The patterns that RE2 needs in other words. testdata/patterns.json has what Python's own say about the same texts.
package testprotection

import (
	"encoding/json"
	"reflect"
	"testing"
	"unicode"
)

var patterns = map[string]func(text string) any{
	"skip":     func(text string) any { return skipMarker.MatchString(text) },
	"exit":     func(text string) any { return earlyExit.MatchString(text) },
	"control":  func(text string) any { return control.MatchString(text) },
	"function": func(text string) any { return function.MatchString(text) },
	"allow":    func(text string) any { return allowSkip.MatchString(text) },
	"test":     func(text string) any { return Config{}.IsTest(text) },
	"runner":   func(text string) any { return matchesAny(runnerFiles, text) },
	"cargo":    cargoTestKeys,
	"rust":     func(text string) any { return rustTests(text) },
}

// stricter: Go's \b sees the end of a word beside a letter that is not ASCII, so these two match more than Python's.
func stricter(kind, text string, got any) bool {
	for _, char := range text {
		if char > unicode.MaxASCII && isWord(char) {
			return got == true && (kind == "skip" || kind == "function")
		}
	}
	return false
}

func TestThePatternsReadATextAsPythons(t *testing.T) {
	t.Parallel()
	var rows [][3]json.RawMessage
	readGolden(t, "patterns.json", &rows)
	if len(rows) < 1300 {
		t.Fatalf("%d rows", len(rows))
	}
	for _, row := range rows {
		var kind, text string
		if json.Unmarshal(row[0], &kind) != nil || json.Unmarshal(row[1], &text) != nil {
			t.Fatalf("%s", row)
		}
		got := patterns[kind](text)
		want := reflect.New(reflect.TypeOf(got))
		if err := json.Unmarshal(row[2], want.Interface()); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want.Elem().Interface()) && !stricter(kind, text, got) {
			t.Errorf("%s of %q: %v, want %s", kind, text, got, row[2])
		}
	}
}
