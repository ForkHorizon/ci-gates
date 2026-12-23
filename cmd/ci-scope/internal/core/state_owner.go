// Decides what an owner request means for a failed job: whose turn it is, and what an approval can clear.
package core

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type failureInfo struct {
	detail, short string
	gated         bool
	blockers      []string
	unsure        string
}

// ruleFinding finds the rule of each finding in a check's detail. Group 1: "path rule: message" from the digest.
// Group 2: the tool's own "path  high  rule  message", left when the digest cannot read the path (Makefile).
var ruleFinding = regexp.MustCompile(`(?:^|; )\S+( [\w.-]+):|\S( (?:high|medium) [\w-]+) `)

// rewritten joins the parts of a detail that the agent's optional model step wrote ("cause | fix: ...").
const rewritten = " | "

// moreFindings marks a detail that does not show every finding: "(+2 more)", cut to its length limit, or rewritten.
var moreFindings = regexp.MustCompile(`\(\+\d+ more\)|…|\.\.\.| \| `)

func protectedDetail(checks []any) string {
	for _, v := range checks {
		if c, _ := v.(map[string]any); c["id"] == "protected-files" && c["status"] == "failed" {
			return StringValue(c["detail"])
		}
	}
	return ""
}

func ownerRule(text string) bool {
	return strings.Contains(text, "runner-config-changed") || strings.Contains(text, "test-build-config-changed")
}

// ownerClears tells whether the owner's approval of a protected change clears every finding a failed check shows.
// The server asks for the paths of the protected-files detail (asked) and of the digest's runner-config findings; a
// runner-config finding in any other form is in the request only when protected-files names its path too.
func ownerClears(id, detail, asked string) bool {
	if id == "protected-files" || id == "test-protection" && strings.Contains(detail, rewritten) {
		return true // a rewritten detail keeps no rule to judge by: the note about hidden findings covers it
	}
	found := ruleFinding.FindAllStringSubmatchIndex(detail, -1)
	for _, at := range found {
		if at[2] >= 0 && !ownerRule(detail[at[2]:at[3]]) {
			return false
		}
		if at[2] < 0 && !(ownerRule(detail[at[4]:at[5]]) && asksFor(asked, detail[:at[4]])) {
			return false
		}
	}
	return len(found) > 0
}

// asksFor tells whether the protected-files detail ("modified a, added b") names the path that text ends with. When
// the agent cut the list, or the path in its middle ("serv...Makefile"), nobody can tell: the note about hidden
// findings covers it.
func asksFor(asked, text string) bool {
	if strings.HasSuffix(asked, "...") || strings.Contains(text[strings.LastIndex(text, " ")+1:], "...") {
		return true
	}
	for _, item := range strings.Split(asked, ", ") {
		if _, path, ok := strings.Cut(item, " "); ok && strings.HasSuffix(" "+text, " "+path) {
			return true
		}
	}
	return false
}

// fixFirst is the verdict when the owner's approval alone cannot make the check pass: a commit has to come first.
func fixFirst(job map[string]any, requests []any, info failureInfo, request int64) Verdict {
	v := Verdict{State: "FAILED", Reason: "fix-first", RequestID: request, Job: job, requests: requests, blockers: info.blockers}
	v.Detail = v.fixFirstText() + "; " + info.detail
	return v
}

func (v Verdict) fixFirstText() string {
	approval := "the owner's approval"
	if v.RequestID > 0 {
		approval = fmt.Sprintf("owner request #%d", v.RequestID)
	}
	return "fix " + strings.Join(v.blockers, ", ") + " first, " + approval + " cannot clear it"
}

func ownerVerdict(job, report map[string]any, now int64, requests []any, info failureInfo) Verdict {
	detail, short, gated := info.detail, info.short, info.gated
	mine := []any{}
	for _, row := range requests {
		item, ok := row.(map[string]any)
		if ok && item["kind"] == "protected" && StringValue(item["headSha"]) == StringValue(job["headSha"]) &&
			ExactInteger(item["pullRequest"]) && ExactInteger(job["pullRequest"]) && IntValue(item["pullRequest"]) == IntValue(job["pullRequest"]) {
			mine = append(mine, item)
		}
	}
	pending := latestRequest(mine, "pending")
	if pending != nil {
		id := IntValue(pending["id"])
		if len(info.blockers) > 0 {
			return fixFirst(job, mine, info, id)
		}
		return Verdict{State: "NEEDS-OWNER", Detail: fmt.Sprintf("owner request #%d is pending for %s", id, short), RequestID: id, Job: job, requests: mine, unsure: info.unsure}
	}
	if !gated {
		return Verdict{State: "FAILED", Detail: detail, Job: job, requests: mine}
	}
	decided := latestRequest(mine, "approved", "applied", "rejected")
	if decided != nil {
		if decided["status"] != "rejected" && len(info.blockers) > 0 {
			return fixFirst(job, mine, info, IntValue(decided["id"]))
		}
		v := decidedVerdict(job, report, decided, detail)
		v.requests, v.blockers = mine, info.blockers
		return v
	}
	completed := IntValue(report["completedAt"])
	if completed > 0 && now-completed < 60000 {
		if len(info.blockers) > 0 {
			return fixFirst(job, mine, info, 0)
		}
		return Verdict{State: "NEEDS-OWNER", Detail: "the owner request is being recorded", Reason: "recording", Job: job, requests: mine}
	}
	return Verdict{State: "FAILED", Detail: detail, Reason: "owner-gated", Job: job, requests: mine, blockers: info.blockers}
}

// latestRequest is the newest of the commit's requests in one of the given states, or nil.
func latestRequest(requests []any, statuses ...string) map[string]any {
	var latest map[string]any
	for _, row := range requests {
		item := row.(map[string]any)
		if slices.Contains(statuses, StringValue(item["status"])) && IntValue(item["id"]) > IntValue(latest["id"]) {
			latest = item
		}
	}
	return latest
}

func decidedVerdict(job, report, decided map[string]any, detail string) Verdict {
	v := Verdict{State: "FAILED", Detail: detail, Reason: "owner-gated", RequestID: IntValue(decided["id"]), Job: job}
	if decided["status"] == "rejected" {
		v.Reason = "owner-rejected"
		return v
	}
	completed, decidedAt, updated := IntValue(report["completedAt"]), IntValue(decided["decidedAt"]), IntValue(job["updatedAt"])
	if completed > 0 && decidedAt > 0 && completed < decidedAt && (updated == 0 || updated < decidedAt) {
		v.Reason = "owner-approved"
	}
	return v
}
