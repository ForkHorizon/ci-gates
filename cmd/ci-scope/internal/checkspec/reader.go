// Reads the fields of the decoded config and writes the files made of it, up to the first error.
package checkspec

import (
	"fmt"
	"os"
	"path/filepath"
)

// reader reads the config and keeps the first error; after one every value is empty and no file is written.
type reader struct{ err error }

func (r *reader) fail(err error) {
	if r.err == nil {
		r.err = err
	}
}

// get is a field of the config. A missing one is worded as Python words it. One of another type, which the server never
// saves, is an error; Python took any value for true or false.
func get[T any](r *reader, fields map[string]any, name string) (value T) {
	if r.err != nil {
		return value
	}
	field, sent := fields[name]
	value, ok := field.(T)
	if !sent {
		r.fail(fmt.Errorf("'%s'", name))
	} else if !ok {
		r.fail(fmt.Errorf("the project config has a wrong value for %s", name))
	}
	return value
}

func texts(r *reader, fields map[string]any, name string) []string {
	items := get[[]any](r, fields, name)
	found := make([]string, 0, len(items))
	for _, item := range items {
		found = append(found, get[string](r, map[string]any{name: item}, name))
	}
	return found
}

func (r *reader) write(path string, text func() (string, error)) {
	if r.err != nil {
		return
	}
	content, err := text()
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o700)
	}
	if err == nil {
		err = os.WriteFile(path, []byte(content), 0o600)
	}
	r.err = err
}
