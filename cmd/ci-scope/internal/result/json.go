// The JSON line of a run, written by hand: encoding/json has other separators and always escapes U+2028 and U+2029.
package result

import (
	"fmt"
	"strconv"
	"strings"
)

// JSONLine is what --json prints after the verdict line, as Python's json.dumps(..., ensure_ascii=False) writes it.
func JSONLine(results []Result, configVersion int) string {
	items := make([]string, 0, len(results))
	for _, item := range results {
		text := `{"id": ` + quote(item.ID) + `, "status": ` + quote(item.Status) + `, "detail": ` + quote(item.Detail)
		if item.Unstructured { // Python then writes the excerpt too, even an empty one
			text += `, "unstructured": true, "excerpt": ` + quote(item.Excerpt)
		}
		if item.Deferred {
			text += `, "deferred": true`
		}
		items = append(items, text+"}")
	}
	return `{"results": [` + strings.Join(items, ", ") + `], "configVersion": ` + strconv.Itoa(configVersion) + "}"
}

func quote(text string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range text {
		switch r {
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		case '\f':
			out.WriteString(`\f`)
		case '\b':
			out.WriteString(`\b`)
		default:
			if r < 0x20 {
				_, _ = fmt.Fprintf(&out, `\u%04x`, r)
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}
