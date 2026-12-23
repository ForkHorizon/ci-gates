// Tests what the Stop hook does with a failure that no owner decision can clear.
package hook

import (
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func TestStopShowsAFailureTheOwnerCannotClearAndStopsWaiting(t *testing.T) {
	for _, status := range []string{"pending", "approved"} {
		t.Setenv("HOME", t.TempDir())
		job := jobState("FAILED", 5).Job
		job["report"] = map[string]any{"completedAt": 1000, "checks": []any{
			map[string]any{"id": "protected-files", "status": "failed", "detail": "added .github/workflows/ci.yml"},
			map[string]any{"id": "legacy-gates", "status": "failed", "detail": "remove .github/workflows/ci.yml"}}}
		request := map[string]any{"id": 42, "kind": "protected", "headSha": testHead, "pullRequest": 7, "status": status, "decidedAt": 2000}
		f := newFakeHook(func(now time.Time, _ int) (core.Verdict, error) {
			target := core.Target{Repository: "owner/repo", Head: testHead}
			return core.Classify(map[string]any{"recent": []any{job}}, target, now.UnixMilli(), nil, []any{request}), nil
		})
		sessionWith(t, sid, repoTarget("/r", f.now().Add(-time.Hour)))
		reason, _ := stopOnce(t, f)
		if !strings.HasPrefix(reason, "CI Scope: FAILED") || !strings.Contains(reason, "next: fix legacy-gates first, owner request #42 cannot clear it") {
			t.Errorf("%s: shown %q", status, reason)
		}
		if left := readSession(sid); len(left) != 0 {
			t.Errorf("%s: still waiting for %v", status, left)
		}
		if again, _ := stopOnce(t, f); again != "" {
			t.Errorf("%s: shown again %q", status, again)
		}
	}
}
