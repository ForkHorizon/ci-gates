// Package gittest sets up git for the tests of a package that makes repositories. Only tests use it.
package gittest

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Setup changes the environment of the whole process, for all tests that run later. TestMain should do this. The first
// test of the package does, in a file that sorts first: parallel tests go on only after it.
//
// With two objects in .git/objects/17 `git commit` starts a repack that goes on beside the test, which removes the
// repository. And on a Mac /usr/bin/git needs longer to find the real git than that one needs to answer.
func Setup(t *testing.T) {
	t.Helper()
	folder, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"PATH":             strings.TrimSpace(string(folder)) + string(os.PathListSeparator) + os.Getenv("PATH"),
		"GIT_CONFIG_COUNT": "2",
		"GIT_CONFIG_KEY_0": "maintenance.auto", "GIT_CONFIG_VALUE_0": "false",
		"GIT_CONFIG_KEY_1": "gc.auto", "GIT_CONFIG_VALUE_1": "0",
	} {
		if err := os.Setenv(name, value); err != nil {
			t.Fatal(err)
		}
	}
}
