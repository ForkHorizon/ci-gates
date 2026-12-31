// Tests when a failed check may run again because the Mac was overloaded, and the line that tells why.
package core

import (
	"strings"
	"testing"
)

const busy = "Mac overloaded when project-tests failed twice: load 88.0/9.0/8.0 on 10 cores, memory warning, swap 4.7/6.1 GB, display on, unlocked; at start: load 4.0/9.0/8.0"

func failedJob(summary string, reruns any, checks ...any) map[string]any {
	if len(checks) == 0 {
		checks = []any{map[string]any{"id": "project-tests", "status": "failed", "required": true, "detail": "a_test.go:7 TestA: too late"}}
	}
	return map[string]any{"id": "j", "status": "failed", "agentReruns": reruns, "report": map[string]any{"summary": summary, "checks": checks}}
}

func TestOneRerunIsAllowedForAnOverloadedMac(t *testing.T) {
	const allowed, used, fix = "so one rerun is allowed: run ci-scope rerun --root ", "is used up, so fix it with a commit: ", "fix, commit, push"
	quiet := strings.Replace(busy, "overloaded when", "when", 1)
	for name, row := range map[string]struct {
		job       map[string]any
		want, not string
	}{
		"overloaded":                        {failedJob("CI Scope: FAILED ("+busy+") — project-tests: x", 0.0), allowed, fix},
		"cut by the agent":                  {failedJob("CI Scope: FAILED ("+busy[:90]+"...", 0.0), allowed, fix},
		"the rerun was used":                {failedJob("CI Scope: FAILED ("+busy+") — project-tests: x", 1.0), used, allowed},
		"a server that does not count":      {failedJob("CI Scope: FAILED ("+busy+") — project-tests: x", nil), used, allowed},
		"quiet":                             {failedJob("CI Scope: FAILED ("+quiet+") — project-tests: x", 0.0), fix, "rerun"},
		"no reading":                        {failedJob("CI Scope: FAILED — project-tests: x", 0.0), fix, "rerun"},
		"the words in the project's output": {failedJob("CI Scope: FAILED — project-tests: ("+busy+") — x", 0.0), fix, "rerun"},
	} {
		code, out := printPause(t, row.job, nil, false)
		_, next, _ := strings.Cut(out, "\nnext: ")
		if code != 1 || !strings.Contains(next, row.want) || strings.Contains(next, row.not) {
			t.Errorf("%s: exit %d, %q", name, code, out)
		}
	}
}

func TestTheReadingsOfAFinishedCheckAreShown(t *testing.T) {
	_, out := printPause(t, failedJob("CI Scope: FAILED ("+busy+") — project-tests: x", 0.0), nil, false)
	if !strings.Contains(out, "too late\n"+busy+"\nnext: ") {
		t.Errorf("%q", out)
	}
	passed := map[string]any{"status": "succeeded", "report": map[string]any{"summary": "CI Scope: PASSED (1 unstable under load; Mac at start: load 4.0) — 2 of 2 checks passed"}}
	if _, out := printPause(t, passed, nil, false); !strings.Contains(out, "\n1 unstable under load; Mac at start: load 4.0\nnext: nothing to do") {
		t.Errorf("%q", out)
	}
}

func TestAnOwnersDecisionComesBeforeTheLoad(t *testing.T) {
	protected := map[string]any{"id": "protected-files", "status": "failed", "required": true, "detail": "modified Cargo.toml"}
	broken := map[string]any{"id": "project-tests", "status": "failed", "required": true, "detail": "a_test.go:7 TestA: too late"}
	for _, checks := range [][]any{{protected}, {protected, broken}} {
		job := failedJob("CI Scope: FAILED ("+busy+") — x", 0.0, checks...)
		job["report"].(map[string]any)["completedAt"] = float64(pauseNow - 1000)
		if _, out := printPause(t, job, nil, false); strings.Contains(out, "one rerun is allowed") {
			t.Errorf("%q", out)
		}
	}
}
