// JSON values that keep the order of their keys, and when Python calls two of them equal.
package agenthooks

import (
	"math/big"
	"slices"
)

// A JSON value is nil, a bool, a string, an integer, a float64, a []any or an *object. A string may hold half of a
// surrogate pair, in the three bytes UTF-8 would use for it.

// integer is a whole number of any size, as written.
type integer string

// object is a JSON object that keeps the order of its keys. Reading a nil object finds nothing.
type object struct {
	keys   []string
	values map[string]any
}

func (o *object) names() []string {
	if o == nil {
		return nil
	}
	return o.keys
}

func (o *object) get(key string) any {
	if o == nil {
		return nil
	}
	return o.values[key]
}

func (o *object) has(key string) bool { return slices.Contains(o.names(), key) }

// set changes a key where it stands, or adds it last.
func (o *object) set(key string, value any) *object {
	if o.values == nil {
		o.values = map[string]any{}
	}
	if _, known := o.values[key]; !known {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
	return o
}

func (o *object) remove(key string) *object {
	o.keys = slices.DeleteFunc(o.keys, func(name string) bool { return name == key })
	delete(o.values, key)
	return o
}

func (o *object) clone() *object {
	result := new(object)
	for _, key := range o.keys {
		result.set(key, o.values[key])
	}
	return result
}

// equal compares as Python's == does: the order of keys does not matter, and 1, 1.0 and true are the same.
func equal(a, b any) bool {
	switch a := a.(type) {
	case nil:
		return b == nil
	case string:
		other, ok := b.(string)
		return ok && a == other
	case []any:
		other, ok := b.([]any)
		return ok && slices.EqualFunc(a, other, equal)
	case *object:
		other, ok := b.(*object)
		return ok && len(a.keys) == len(other.keys) &&
			!slices.ContainsFunc(a.keys, func(key string) bool { return !other.has(key) || !equal(a.get(key), other.get(key)) })
	}
	return equalNumbers(a, b)
}

func equalNumbers(a, b any) bool {
	x, xExact := rational(a)
	y, yExact := rational(b)
	if xExact && yExact {
		return x.Cmp(y) == 0
	}
	first, ok := a.(float64)
	second, both := b.(float64)
	// every NaN of a document is one object in Python, and an object in a list equals itself
	return ok && both && (first == second || first != first && second != second)
}

// rational is the exact value of a number or bool; none for an infinity or NaN.
func rational(value any) (*big.Rat, bool) {
	switch value := value.(type) {
	case bool:
		if value {
			return big.NewRat(1, 1), true
		}
		return new(big.Rat), true
	case integer:
		return new(big.Rat).SetString(string(value))
	case float64:
		exact := new(big.Rat).SetFloat64(value)
		return exact, exact != nil
	}
	return nil, false
}
