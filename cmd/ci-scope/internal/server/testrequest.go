// The body of a request to the owner, byte for byte as Python's json.dumps writes it.
package server

import (
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

func testRequest(repository string, items []TestEdit, reason string) string {
	texts := make([]string, 0, len(items))
	for _, item := range items {
		texts = append(texts, `{"path": `+ascii(item.Path)+`, "kind": `+ascii(item.Kind)+
			`, "fingerprint": `+orNull(item.Fingerprint)+`, "previous": `+orNull(item.Previous)+"}")
	}
	return `{"repository": ` + ascii(repository) + `, "items": [` + strings.Join(texts, ", ") + `], "reason": ` + ascii(reason) + "}"
}

func orNull(text *string) string {
	if text == nil {
		return "null"
	}
	return ascii(*text)
}

// ascii is a JSON string without any other character. A byte that is no UTF-8 is the half surrogate Python reads it as.
func ascii(text string) string {
	var out strings.Builder
	for text != "" {
		char, size := utf8.DecodeRuneInString(text)
		switch {
		case char < 0x7f:
			quoted := result.Quote(text[:1])
			out.WriteString(quoted[1 : len(quoted)-1])
		case char == utf8.RuneError && size == 1:
			_, _ = fmt.Fprintf(&out, `\u%04x`, 0xdc00+int(text[0]))
		default:
			for _, unit := range utf16.Encode([]rune{char}) {
				_, _ = fmt.Fprintf(&out, `\u%04x`, unit)
			}
		}
		text = text[size:]
	}
	return `"` + out.String() + `"`
}
