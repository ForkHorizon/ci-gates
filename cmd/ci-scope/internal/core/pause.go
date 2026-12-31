// Explains a check that waits for, or came back from, a Mac that paused CI Scope on purpose.
package core

import "fmt"

// PauseHint is what a paused Mac's next: lines promise.
const PauseHint = "the check goes on by itself when the Mac can work again"

var pauseTexts = map[string]string{
	"lid-closed": "the lid is closed", "battery": "the battery is below its threshold",
	"heat": "it is too hot", "sleep": "it went to sleep",
}
var thermalLevels = map[string]bool{"nominal": true, "fair": true, "serious": true, "critical": true}

type Pause struct {
	Text  string
	Since int64
}

// AgentPause reads the jobs reply's agentPause. Only a well-formed one counts: anything else must not hide a dead agent.
func AgentPause(reply map[string]any) (Pause, bool) {
	row, _ := reply["agentPause"].(map[string]any)
	text := pauseTexts[StringValue(row["reason"])]
	if text == "" || !ExactInteger(row["since"]) || IntValue(row["since"]) <= 0 {
		return Pause{}, false
	}
	return Pause{Text: text, Since: IntValue(row["since"])}, true
}

func queuedVerdict(job, reply map[string]any, now int64) Verdict {
	if pause, ok := AgentPause(reply); ok {
		detail := "waiting for the Mac: " + pause.Text + " since " + Age(now-pause.Since)
		if n := returnCount(job); n > 0 {
			detail += "; this check was paused there " + times(n)
		}
		return Verdict{State: "QUEUED", Detail: detail, Job: job, Paused: pause.Text}
	}
	seen, ok := reply["agentSeenAt"]
	if !ok || seen == nil || now-IntValue(seen) > 120000 {
		since := "since the server restarted"
		if seen != nil {
			since = "for " + Age(now-IntValue(seen))
		}
		return Verdict{State: "AGENT-OFFLINE", Detail: "queued, but the Mac agent has not been heard from " + since, Job: job}
	}
	if text := pauseTexts[StringValue(job["waitingFor"])]; text != "" {
		detail := "given back by the Mac (" + text + ")"
		if _, at, ok := lastReturn(job); ok {
			detail += " " + Age(now-at) + " ago"
		}
		return Verdict{State: "QUEUED", Detail: detail + ", waiting to run again", Job: job}
	}
	queued, active := IntValue(reply["queued"]), IntValue(reply["active"])
	unit := "jobs"
	if queued == 1 {
		unit = "job"
	}
	return Verdict{State: "QUEUED", Detail: fmt.Sprintf("%d %s queued, %d running on the Mac", queued, unit, active), Job: job}
}

// historyLines tells what the Mac did to a claimed or finished job: earlier pauses, and how busy and how hot it was in a finished run.
func historyLines(job map[string]any, now int64) []string {
	status := StringValue(job["status"])
	if job == nil || status == "queued" {
		return nil
	}
	lines := []string{}
	if n := returnCount(job); n > 0 {
		line := "paused by the Mac " + times(n) + " before"
		if reason, at, ok := lastReturn(job); ok {
			line += " (last: " + reason + ", " + Age(now-at) + " ago)"
		}
		lines = append(lines, line)
	}
	report, _ := job["report"].(map[string]any)
	thermal, _ := report["thermal"].(map[string]any)
	level := StringValue(thermal["maxLevel"])
	if status == "leased" || status == "running" {
		return lines
	}
	if note := MacNote(job); note != "" {
		lines = append(lines, note)
	}
	if !thermalLevels[level] {
		return lines
	}
	line := "Mac temperature during the check: "
	if ExactInteger(thermal["maxC"]) {
		line += fmt.Sprintf("max %d °C, ", IntValue(thermal["maxC"]))
	}
	return append(lines, line+"level "+level)
}

// pauseNote opens the next: line of a queued check that waits for a paused Mac.
func pauseNote(v Verdict) string {
	if v.Paused == "" {
		return ""
	}
	return "the Mac paused CI Scope (" + v.Paused + "); " + PauseHint + "; tell the owner only if that is unexpected, then "
}

func lastReturn(job map[string]any) (string, int64, bool) {
	last, _ := job["lastReturn"].(map[string]any)
	reason, at := StringValue(last["reason"]), last["at"]
	return reason, IntValue(at), pauseTexts[reason] != "" && ExactInteger(at) && IntValue(at) > 0
}

func returnCount(job map[string]any) int64 {
	if !ExactInteger(job["returns"]) {
		return 0
	}
	return IntValue(job["returns"])
}

func times(n int64) string {
	if n == 1 {
		return "1 time"
	}
	return fmt.Sprintf("%d times", n)
}
