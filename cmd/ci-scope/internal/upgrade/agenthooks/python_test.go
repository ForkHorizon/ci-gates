// Single functions against what Python gives for the same text (testdata/python.json, written once by its code).
package agenthooks

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

type pythonRow struct {
	Text, Want, Error, Body string
	Words                   []string
	Malformed, Ours         bool
	Raw                     []byte
}

func pythonRows(t *testing.T, kind string, count int) []pythonRow {
	t.Helper()
	data, err := os.ReadFile("testdata/python.json")
	check(t, err)
	var rows map[string][]pythonRow
	check(t, json.Unmarshal(data, &rows))
	if len(rows[kind]) != count {
		t.Fatalf("%d rows of %s, want %d", len(rows[kind]), kind, count)
	}
	return rows[kind]
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestJSONIsReadAndWrittenAsPythonDoes(t *testing.T) {
	t.Parallel()
	for _, row := range pythonRows(t, "json", 78) {
		value, err := decodeJSON(row.Text)
		if errorText(err) != row.Error {
			t.Errorf("%.60q: error %q, want %q", row.Text, errorText(err), row.Error)
		} else if err == nil && encodeJSON(value) != row.Want {
			t.Errorf("%.60q: wrote %q, want %q", row.Text, encodeJSON(value), row.Want)
		}
	}
}

func TestJSONThatPythonWroteComesBackUnchanged(t *testing.T) {
	t.Parallel()
	for _, row := range pythonRows(t, "json", 78) {
		if row.Error != "" {
			continue
		}
		if value, err := decodeJSON(row.Want); err != nil || encodeJSON(value) != row.Want {
			t.Errorf("%.60q came back as %q, %v", row.Want, encodeJSON(value), err)
		}
	}
}

func TestEqualIsPythons(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		a, b string
		want bool
	}{
		{`{"a": 1, "b": [2]}`, `{"b": [2], "a": 1}`, true}, // the order of keys does not count
		{`{"a": 1}`, `{"a": 1, "b": 1}`, false}, {`{"a": 1, "c": 1}`, `{"a": 1, "b": 1}`, false}, {`{"a": null}`, `{"b": null}`, false},
		{`[1, 2]`, `[2, 1]`, false}, {`[1]`, `[1, 1]`, false}, {`[]`, `{}`, false}, {`[]`, `[]`, true},
		{`3600`, `3600.0`, true}, {`true`, `1`, true}, {`true`, `1.0`, true}, {`false`, `0`, true}, {`false`, `null`, false}, {`true`, `2`, false},
		{`9007199254740993`, `9007199254740992.0`, false}, {`9007199254740992`, `9007199254740992.0`, true}, {`0.0`, `-0.0`, true},
		{`"1"`, `1`, false}, {`"a"`, `"a"`, true}, {`null`, `null`, true}, {`null`, `0`, false}, {`[NaN]`, `[NaN]`, true},
		{`NaN`, `1.0`, false}, {`Infinity`, `1e400`, true}, {`Infinity`, `-Infinity`, false}, {`Infinity`, `1`, false},
	} {
		a, err := decodeJSON(row.a)
		check(t, err)
		b, err := decodeJSON(row.b)
		check(t, err)
		if equal(a, b) != row.want || equal(b, a) != row.want {
			t.Errorf("%s == %s is not %v both ways", row.a, row.b, row.want)
		}
	}
}

func TestOnlyTheExactCommandIsOurs(t *testing.T) {
	t.Parallel()
	own := 0
	for _, row := range pythonRows(t, "commands", 48) {
		words, ok := splitWords(row.Text)
		if ok == row.Malformed || !slices.Equal(words, row.Words) {
			t.Errorf("%q splits into %q, %v; want %q, %v", row.Text, words, ok, row.Words, !row.Malformed)
		}
		if ours(handler(row.Text)) != row.Ours {
			t.Errorf("%q: ours is not %v", row.Text, row.Ours)
		}
		if row.Ours {
			own++
		}
	}
	if own != 14 {
		t.Errorf("%d commands are ours in Python's table, want 14", own)
	}
	for _, other := range []any{nil, "x", integer("1"), []any{}, new(object), new(object).set("command", integer("5")), (*object)(nil)} {
		if ours(other) {
			t.Errorf("%v is ours", other)
		}
	}
}

func TestQuotingIsShlexQuote(t *testing.T) {
	t.Parallel()
	for _, row := range pythonRows(t, "quotes", 16) {
		got := shellQuote(row.Text)
		if got != row.Want {
			t.Errorf("%q is quoted %s, want %s", row.Text, got, row.Want)
		}
		if words, ok := splitWords(got); !ok || !slices.Equal(words, []string{row.Text}) {
			t.Errorf("%s splits into %q", got, words)
		}
	}
}

func TestANameInAMessageIsPythonsRepr(t *testing.T) {
	t.Parallel()
	for _, row := range pythonRows(t, "names", 9) {
		if got := quoteName(row.Text); got != row.Want {
			t.Errorf("%q is written %s, want %s", row.Text, got, row.Want)
		}
	}
}

func TestWrongUTF8IsNamedAsPythonNamesIt(t *testing.T) {
	t.Parallel()
	for _, row := range pythonRows(t, "decode", 18) {
		if got := errorText(checkUTF8(row.Raw)); got != row.Error {
			t.Errorf("%q: %q, want %q", row.Raw, got, row.Error)
		}
	}
}

func TestHalfASurrogatePairIsNotEncodable(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		`"é😀"`:             "",
		`"\ud83d\u0041"`:   `'utf-8' codec can't encode character '\ud83d' in position 1: surrogates not allowed`,
		`"é\udc80x\ud83d"`: `'utf-8' codec can't encode character '\udc80' in position 2: surrogates not allowed`,
		`"ab\udfff\ud800"`: "'utf-8' codec can't encode characters in position 3-4: surrogates not allowed",
	} {
		value, err := decodeJSON(text)
		check(t, err)
		if got := errorText(checkEncodable(encodeJSON(value))); got != want {
			t.Errorf("%s: %q, want %q", text, got, want)
		}
	}
	// a home whose path is no UTF-8 is read as Python reads it, so it is refused and never written as broken text
	if got := surrogateEscape("/a\xff/é"); got != "/a\xed\xb3\xbf/é" || checkEncodable(got) == nil {
		t.Errorf("the path became %q", got)
	}
}

func TestTheBlockIsSetAndRemovedAsPythonDoes(t *testing.T) {
	t.Parallel()
	for _, row := range pythonRows(t, "blocks", 44) {
		got, err := setBlock(row.Text, row.Body)
		if got != row.Want || errorText(err) != row.Error {
			t.Errorf("%q with %q is %q, %v; want %q, %s", row.Text, row.Body, got, err, row.Want, row.Error)
		}
	}
}

func TestRemovingAnAppendedBlockRestoresTheText(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"", "a", "a\n", "a\n\n", "\n", "a\r\n", "a\r\nb", "\r\n", "é\u2028"} {
		with, err := setBlock(text, instructions)
		check(t, err)
		if back, err := setBlock(with, ""); err != nil || back != text || with == text {
			t.Errorf("%q came back as %q, %v", text, back, err)
		}
	}
}
