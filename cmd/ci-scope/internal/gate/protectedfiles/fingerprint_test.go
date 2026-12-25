// Fingerprints against the vectors every side shares.
package protectedfiles

import (
	"encoding/json"
	"os"
	"testing"
)

// The vectors are those of tests/policy (made by CI-Scope-Web's fingerprintFile) and some made by the Python run path.
// An owner's approval holds only while every side computes the same.
func TestEveryVectorMatchesTheOtherSides(t *testing.T) {
	raw, err := os.ReadFile("testdata/fingerprints.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct{ Path, Content, Fingerprint string }
	if err := json.Unmarshal(raw, &vectors); err != nil || len(vectors) < 35 {
		t.Fatalf("%d vectors, %v", len(vectors), err)
	}
	for _, vector := range vectors {
		if got := Fingerprint(vector.Path, vector.Content); got != vector.Fingerprint {
			t.Errorf("%s %q: scope %q", vector.Path, vector.Content, scope(vector.Path, vector.Content))
		}
	}
}

func TestContentFingerprintSharesItsVectorWithTheServer(t *testing.T) {
	const vector = "356f51a1b8af9396d50dd6fe08839a42eb86024d37b1fec0012b757c4149446f"
	for _, content := range []string{"[[test]]\r\nname = \"x\"\n", "[[test]]\nname = \"x\"\n", "[[test]]\rname = \"x\"\r"} {
		if got := ContentFingerprint(content); got != vector {
			t.Errorf("%q: %s", content, got)
		}
	}
}

func TestScriptsWithHalfASurrogatePairDoNotLookAlike(t *testing.T) {
	seen := map[string]string{}
	for _, script := range []string{`\ud800`, `\ud801`, `\udc00`, `\ud800\ud800`, `\ud800x\udc00`, `\\ud800`, `\ud83d\ude00`, `\ufffd`} {
		content := `{"scripts":{"test":"` + script + `"}}`
		sum := Fingerprint("package.json", content)
		if other, taken := seen[sum]; taken {
			t.Errorf("%s and %s", script, other)
		}
		seen[sum] = script
	}
	if Fingerprint("package.json", `{"scripts":{"a":"\ud83d\ude00"}}`) != Fingerprint("package.json", `{"scripts":{"a":"😀"}}`) {
		t.Error("a whole pair is not its character")
	}
}
