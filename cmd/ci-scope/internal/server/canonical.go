// The text the config digest is made of. encoding/json's encoder must not write it: it always escapes U+2028 and
// U+2029, which the server's JSON.stringify leaves as they are.
package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// Canonical is the server's canonicalConfig: keys sorted by code point, no spaces, numbers as written, a newline at the
// end. The value must come from a decoder with UseNumber.
func Canonical(value any) (string, error) {
	var out strings.Builder
	if err := write(&out, value); err != nil {
		return "", err
	}
	return out.String() + "\n", nil
}

func write(out *strings.Builder, value any) error {
	switch v := value.(type) {
	case nil:
		out.WriteString("null")
	case bool:
		_, _ = fmt.Fprint(out, v)
	case json.Number:
		out.WriteString(v.String())
	case string:
		out.WriteString(result.Quote(v))
	case []any:
		return writeArray(out, v)
	case map[string]any:
		return writeObject(out, v)
	default:
		return &Error{Message: fmt.Sprintf("the config has a value of an unknown type (%T)", v)}
	}
	return nil
}

func writeArray(out *strings.Builder, items []any) error {
	out.WriteByte('[')
	for i, item := range items {
		if i > 0 {
			out.WriteByte(',')
		}
		if err := write(out, item); err != nil {
			return err
		}
	}
	out.WriteByte(']')
	return nil
}

func writeObject(out *strings.Builder, object map[string]any) error {
	out.WriteByte('{')
	for i, key := range slices.Sorted(maps.Keys(object)) { // UTF-8 bytes sort like code points
		if i > 0 {
			out.WriteByte(',')
		}
		out.WriteString(result.Quote(key) + ":")
		if err := write(out, object[key]); err != nil {
			return err
		}
	}
	out.WriteByte('}')
	return nil
}
