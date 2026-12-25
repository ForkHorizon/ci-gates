// The edit-time guard: refuses an agent's edit to an existing test file.
package testprotection

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
)

const (
	guardOverride = "CI_SCOPE_ALLOW_TEST_EDIT"
	guardBlocks   = 3
)

// GuardMain is `ci-scope gate test-guard <folder>`: a PreToolUse hook that refuses (3) an agent's edit to a tracked
// test file; not 2, the hook's own code, because that is also how `go` itself fails. New test files stay allowed, and a guard that cannot look never blocks an edit.
func GuardMain(ctx context.Context, args []string, stdin io.Reader, stderr io.Writer) int {
	if len(args) != 1 || os.Getenv(guardOverride) == "1" {
		return 0
	}
	var payload struct {
		Input struct {
			File string `json:"file_path"`
		} `json:"tool_input"`
	}
	if json.NewDecoder(stdin).Decode(&payload) != nil || payload.Input.File == "" {
		return 0
	}
	top, err := gitfiles.Git(ctx, args[0], "rev-parse", "--show-toplevel")
	if err != nil {
		return 0
	}
	blocked, err := guarded(ctx, strings.TrimSpace(top), payload.Input.File)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "test guard skipped: %v\n", err)
	}
	if !blocked {
		return 0
	}
	_, _ = fmt.Fprintf(stderr, "Existing test files are protected: %s. Add a new test file instead of changing this one. "+
		"If a requirement really changed, make the edit and commit with CI_SCOPE_TEST_EDIT_REASON='why the tests change': "+
		"CI Scope asks the owner, who approves that exact content in the website Inbox with Touch ID. "+
		"(%s=1 only lifts this edit-time guard for the session, not the commit check.)\n", payload.Input.File, guardOverride)
	return guardBlocks
}

func guarded(ctx context.Context, root, file string) (bool, error) {
	if !filepath.IsAbs(file) {
		file = filepath.Join(root, file)
	}
	root, err := resolve(root)
	if err != nil {
		return false, err
	}
	if file, err = resolve(file); err != nil {
		return false, err
	}
	path, err := filepath.Rel(root, file)
	if err != nil || path == ".." || strings.HasPrefix(path, "../") {
		return false, err
	}
	config, err := loadConfig(filepath.Join(root, ".test-protection.json"))
	if err != nil || !config.IsTest(path) {
		return false, err
	}
	_, err = gitfiles.Git(ctx, root, "ls-files", "--error-unmatch", "--", path)
	return err == nil, nil
}
