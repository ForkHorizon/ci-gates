// Explains a check whose tests failed while the Mac was overloaded: one rerun of it is allowed (owner, 2026-12-30).
package core

import (
	"regexp"
	"strings"
)

// Overload opens the note on the Mac in the verdict line of a run that failed only in tests and only while the Mac was
// overloaded. The run itself decides that: package machine has the limits.
const Overload = "Mac overloaded when "

// macNote is the note in a report's summary. The agent may have cut its end.
var macNote = regexp.MustCompile(`^CI Scope: (PASSED|FAILED) \(([^()]*Mac [^()]*)`)

// MacNote gives the readings of the Mac in a finished job's report, "" when there are none.
func MacNote(job map[string]any) string {
	report, _ := job["report"].(map[string]any)
	if found := macNote.FindStringSubmatch(StringValue(report["summary"])); found != nil {
		return found[2]
	}
	return ""
}

func overloaded(job map[string]any) bool {
	return StringValue(job["status"]) == "failed" && strings.HasPrefix(MacNote(job), Overload)
}

// rerunLeft says whether no agent has asked for a rerun of this commit's check yet. A server that does not count them
// cannot tell, so none is allowed.
func rerunLeft(job map[string]any) bool {
	return ExactInteger(job["agentReruns"]) && IntValue(job["agentReruns"]) == 0
}
