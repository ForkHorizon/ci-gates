// A question that git may refuse.
package gitfiles

import (
	"strings"
	"testing"
)

func TestARefusalIsNoAnswerAndAMissingGitIsAnError(t *testing.T) {
	root := t.TempDir()
	git(t, root, "init", "-q")
	git(t, root, "config", "test.name", " a b ")
	for _, row := range []struct{ name, key, want string }{
		{"an answer", "test.name", " a b "},
		{"a silent refusal", "test.none", ""},
		{"a refusal with a reason", "no-section", ""},
	} {
		if got, err := Ask(t.Context(), root, "config", "--get", row.key); err != nil || got != row.want {
			t.Errorf("%s: %q, error %v", row.name, got, err)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if got, err := Ask(t.Context(), root, "config", "--get", "test.name"); err == nil || !strings.HasPrefix(err.Error(), "cannot run git: ") {
		t.Errorf("without git: %q, error %v", got, err)
	}
}
