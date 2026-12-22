// The tests run git in temporary repositories: the caller's GIT_* variables (a git hook's, or the config Claude Code
// passes such as safe.bareRepository=explicit) must not reach them. runGit sets the rest.
package hook

import (
	"os"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	for _, entry := range os.Environ() {
		if name, _, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "GIT_") {
			if err := os.Unsetenv(name); err != nil {
				panic(err)
			}
		}
	}
	os.Exit(m.Run())
}
