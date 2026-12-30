// Reports an agent that the Mac paused on purpose; such an agent is never restarted.
package doctor

import "github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"

const pausedRefusal = "not restarting: the Mac paused the agent on purpose"

// pausedReport describes a pause that doctor's first read shows.
func pausedReport(report DoctorReport, pause core.Pause, health agentHealth) DoctorReport {
	contact := "no contact reported"
	if health.seen > 0 {
		contact = "last contact " + core.Age(health.now-health.seen) + " ago"
	}
	detail := "the agent is paused by the Mac (" + pause.Text + ") since " + core.Age(health.now-pause.Since) + "; " + contact + "; launchd: " + health.state
	if report.opts.RestartAgent {
		detail += "; " + pausedRefusal
	}
	return pausedVerdict(report, detail, health.state)
}

// pausedVerdict is healthy only while launchd shows the agent running: the server keeps a pause, so it outlives an
// agent that died or was removed.
func pausedVerdict(report DoctorReport, detail, launchd string) DoctorReport {
	state := "PASSED"
	report.next = "nothing to do: " + core.PauseHint
	if launchd != "running" {
		state = "AGENT-OFFLINE"
		report.next = "tell the owner the CI Scope agent on the Mac is not running, although the server still shows a pause (it may be stale)"
	}
	report.Verdict = core.Verdict{State: state, Detail: detail, Reason: "doctor"}
	return report
}
