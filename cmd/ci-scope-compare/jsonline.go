// The JSON line of a run, read as it is written: encoding/json would take "ID" for "id", and null or nothing for "".
package main

import (
	"errors"
	"fmt"
	"slices"
)

// item is one result: its fields as texts, see plain.
type item struct {
	id     string
	fields map[string]string
	whole  string
}

// itemFields are compared one by one. Another key is an error: it would not be compared.
var itemFields = []string{fieldStatus, fieldDetail, fieldDeferred, fieldUnstructured, fieldExcerpt}

const absent = "(absent)"

// plain is a text itself, and another value marked, so that "null", null and nothing are three things.
func plain(object map[string]any, key string) string {
	value, there := object[key]
	if !there {
		return absent
	}
	if text, is := value.(string); is {
		return text
	}
	return "(JSON) " + compact(value)
}

func readLine(raw string, n normal) (items []item, version string, err error) {
	value, err := decode([]byte(raw))
	if err != nil {
		return nil, "", err
	}
	object, _ := value.(map[string]any)
	if err := only(object, "results", "configVersion", "timings", "machine"); err != nil { // the last two differ between any two runs
		return nil, "", err
	}
	results, is := object["results"].([]any)
	if !is {
		return nil, "", errors.New("results is not a list")
	}
	for _, one := range results {
		result, _ := one.(map[string]any)
		id, is := result["id"].(string)
		if !is {
			return nil, "", errors.New("a result without an id")
		}
		if err := only(result, append([]string{"id"}, itemFields...)...); err != nil {
			return nil, "", err
		}
		found := item{id: id, fields: map[string]string{}, whole: n.text(compact(result))}
		for _, name := range itemFields {
			found.fields[name] = n.text(plain(result, name))
		}
		items = append(items, found)
	}
	return items, plain(object, "configVersion"), nil
}

func only(object map[string]any, known ...string) error {
	for key := range object {
		if !slices.Contains(known, key) {
			return fmt.Errorf("there is no field %q", key)
		}
	}
	return nil
}
