// Distinguishes cancellation of queued and claimed jobs.
package main

func cancelledWhileRunning(job map[string]any) bool {
	return job["report"] != nil || job["stopping"] == "cancel"
}

func claimedDuringCancel(before, after map[string]any) bool {
	if stringValue(before["id"]) == "" || before["id"] != after["id"] || before["status"] != "queued" ||
		(after["status"] != "leased" && after["status"] != "running" && after["status"] != "cancelled") {
		return false
	}
	if after["stopping"] != "cancel" && (after["status"] != "cancelled" ||
		!exactInteger(before["attempts"]) || !exactInteger(after["attempts"])) {
		return false
	}
	if exactInteger(before["agentReruns"]) && exactInteger(after["agentReruns"]) && before["agentReruns"] != after["agentReruns"] {
		return false
	}
	return !exactInteger(before["attempts"]) || !exactInteger(after["attempts"]) || intValue(after["attempts"]) == intValue(before["attempts"])+1
}
