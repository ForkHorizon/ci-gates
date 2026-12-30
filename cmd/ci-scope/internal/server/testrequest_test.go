// Tests that a request to the owner has the bytes of Python's json.dumps.
package server

import "testing"

func TestTheBodyOfATestRequestIsPythons(t *testing.T) {
	t.Parallel()
	items := []TestEdit{{Path: "a/é\xff", Kind: "deleted", Previous: print1("p")}, {Path: "😀", Kind: "added", Fingerprint: print1("f")}}
	const want = `{"repository": "o/r", "items": [` +
		`{"path": "a/\u00e9\udcff", "kind": "deleted", "fingerprint": null, "previous": "p"}, ` +
		`{"path": "\ud83d\ude00", "kind": "added", "fingerprint": "f", "previous": null}], ` +
		`"reason": "\"\\/<&>~\u007f\u0000\u001f\b\f\n\r\t\u2028\ufffd"}`
	if got := testRequest("o/r", items, "\"\\/<&>~\x7f\x00\x1f\b\f\n\r\t\u2028\ufffd"); got != want {
		t.Errorf("%s\nwant %s", got, want)
	}
	if got := testRequest("o/r", nil, ""); got != `{"repository": "o/r", "items": [], "reason": ""}` {
		t.Error(got)
	}
}
