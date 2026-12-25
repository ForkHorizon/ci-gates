// The canonical text, byte for byte what the server and Python's canonical_config write.
package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
)

func TestCanonicalText(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ json, want string }{
		{`{}`, `{}`},
		{`[]`, `[]`},
		{`{"b":[1,{"z":1,"a":2}],"a":"é"}`, `{"a":"é","b":[1,{"a":2,"z":1}]}`},
		{`{"o":{},"a":[],"n":null,"t":true,"f":false}`, `{"a":[],"f":false,"n":null,"o":{},"t":true}`},
		{`{"emoji":"😀"}`, `{"emoji":"😀"}`},
		{`{"escaped":"\ud83d\ude00\u00e9"}`, `{"escaped":"😀é"}`},
		{`{"lines":"a\u2028b\u2029c"}`, "{\"lines\":\"a\u2028b\u2029c\"}"},
		{`{"bell":"\u0007\u001F\u007f"}`, "{\"bell\":\"\\u0007\\u001f\x7f\"}"},
		{`{"nul":"\u0000"}`, `{"nul":"\u0000"}`},
		{`{"html":"<&>\u003c"}`, `{"html":"<&><"}`},
		{`{"short":"\"\\\b\f\n\r\t\/"}`, `{"short":"\"\\\b\f\n\r\t/"}`},
		{`{"max":9007199254740991,"min":-9007199254740991}`, `{"max":9007199254740991,"min":-9007199254740991}`},
		{`{"half":0.5,"neg":-1.25}`, `{"half":0.5,"neg":-1.25}`},
		{`{"big":1e+21}`, `{"big":1e+21}`},
		// By code point, as Python. JavaScript compares UTF-16 units and puts 😀 before ﬀ; no config has such keys.
		{`{"ﬀ":1,"😀":2,"z":3,"é":4}`, `{"z":3,"é":4,"ﬀ":1,"😀":2}`},
		{`{"a":{"c":[[],[{}],{"y":1,"x":[2,1]}],"b":null}}`, `{"a":{"b":null,"c":[[],[{}],{"x":[2,1],"y":1}]}}`},
		{`{"B":1,"a":2,"A":3,"_":4,"":5}`, `{"":5,"A":3,"B":1,"_":4,"a":2}`},
		{` { "a b" : "c d , : e" } `, `{"a b":"c d , : e"}`},
		{`{"<k>\u2028\"":"v"}`, "{\"<k>\u2028\\\"\":\"v\"}"},
		{`"text"`, `"text"`},
	} {
		got, err := Canonical(decode([]byte(test.json)))
		if err != nil || got != test.want+"\n" {
			t.Errorf("Canonical(%s) = %q, want %q (error %v)", test.json, got, test.want+"\n", err)
		}
	}
}

func TestCanonicalDigestMatchesTheServer(t *testing.T) {
	t.Parallel()
	text, err := Canonical(decode([]byte(serverConfig)))
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256([]byte(text)); hex.EncodeToString(sum[:]) != serverDigest {
		t.Fatalf("digest of %s is %x", text, sum)
	}
}

func TestCanonicalRefusesANumberThatLostItsText(t *testing.T) {
	t.Parallel()
	for _, value := range []any{1.5, []any{1}, map[string]any{"a": []any{int64(1)}}} {
		text, err := Canonical(value)
		var failure *Error
		if text != "" || !errors.As(err, &failure) || failure.Kind != Failed {
			t.Errorf("Canonical(%v) = %q, %v", value, text, err)
		}
	}
}
