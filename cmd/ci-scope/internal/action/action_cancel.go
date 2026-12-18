// Distinguishes cancellation of queued and claimed jobs.
package action

import (
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func CancelledWhileRunning(job map[string]any) bool {
	return job["report"] != nil || job["stopping"] == "cancel"
}

func claimedDuringCancel(before, after map[string]any) bool {
	if core.StringValue(before["id"]) == "" || before["id"] != after["id"] || before["status"] != "queued" ||
		(after["status"] != "leased" && after["status"] != "running" && after["status"] != "cancelled") {
		return false
	}
	if after["stopping"] != "cancel" && (after["status"] != "cancelled" ||
		!core.ExactInteger(before["attempts"]) || !core.ExactInteger(after["attempts"])) {
		return false
	}
	if core.ExactInteger(before["agentReruns"]) && core.ExactInteger(after["agentReruns"]) && before["agentReruns"] != after["agentReruns"] {
		return false
	}
	return !core.ExactInteger(before["attempts"]) || !core.ExactInteger(after["attempts"]) || core.IntValue(after["attempts"]) == core.IntValue(before["attempts"])+1
}
