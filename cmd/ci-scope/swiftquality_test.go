// Tests that `ci-scope gate swift-quality` reaches the gate with its arguments.
package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSwiftQualityIsAGateCommand(t *testing.T) {
	t.Setenv("CI_SCOPE_INSTALL_CHECK", "1") // a caller's environment must not turn the gate off
	output, err := os.Create(filepath.Join(t.TempDir(), "output"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = output.Close() }()
	root := t.TempDir()
	code := run([]string{"gate", "swift-quality", "--stage", "build", "--root", root}, output, output)
	raw, err := os.ReadFile(output.Name())
	want := "::group::Build\n::error::No SwiftPM package or root Xcode project/workspace found.\n::endgroup::\n"
	if err != nil || code != 2 || string(raw) != want {
		t.Errorf("exit %d: %s%v", code, raw, err)
	}
}
