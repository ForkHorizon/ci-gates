// Tests that a pause the server still shows never makes an agent that is not running look healthy.
package doctor

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

const deadPausedNext = "\nnext: tell the owner the CI Scope agent on the Mac is not running, although the server still shows a pause (it may be stale)\n"

func TestDoctorPausedButNotRunning(t *testing.T) {
	for _, launchd := range []string{"not installed or unavailable", "not running"} {
		for _, restart := range []bool{false, true} {
			run := runDoctorWithLaunchd(t, launchd, core.Options{RestartAgent: restart}, func(_ int, now time.Time) string {
				return pausedReply(now, silentSince(now), "lid-closed")
			})
			want := "CI Scope: AGENT-OFFLINE — the agent is paused by the Mac (the lid is closed) since 10m00s; last contact 9m00s ago; launchd: " + launchd
			if restart {
				want += "; not restarting: the Mac paused the agent on purpose"
			}
			if run.code != 3 || run.restarts != 0 || !strings.HasPrefix(run.out, want+"\n") || !strings.Contains(run.out, deadPausedNext) {
				t.Errorf("%s restart=%v: %+v", launchd, restart, run)
			}
		}
	}
}

func TestDoctorPauseStartsWhileTheAgentIsNotRunning(t *testing.T) {
	run := runDoctorWithLaunchd(t, "not running", core.Options{RestartAgent: true}, func(call int, now time.Time) string {
		if call > 1 {
			return pausedReply(now, silentSince(now), "heat")
		}
		return fmt.Sprintf(`{"recent":[],"agentSeenAt":%s,"agentPause":null}`, silentSince(now))
	})
	if run.code != 3 || run.restarts != 0 || !strings.Contains(run.out, pausedRefusal+" (it is too hot)\n") || !strings.Contains(run.out, deadPausedNext) {
		t.Fatalf("%+v", run)
	}
}
