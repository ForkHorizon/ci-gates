// Maps server jobs and owner requests to verdicts.
package core

import (
	"fmt"
	"strconv"
	"strings"
)

type Verdict struct {
	State, Detail, Reason string
	Accepted              bool
	Code                  int
	Job                   map[string]any
	RequestID             int64
	requests              []any
}

var ExitCodes = map[string]int{"PASSED": 0, "FAILED": 1, "ENVIRONMENT-ERROR": 1, "CANCELLED": 1, "REJECTED": 1, "REVIEW": 1, "ERROR": 2, "QUEUED": 3, "RUNNING": 3, "AGENT-OFFLINE": 3, "NEEDS-OWNER": 4, "NOT-TRACKED": 5, "INCOMPLETE": 6}
var FinalStates = map[string]bool{"PASSED": true, "FAILED": true, "ENVIRONMENT-ERROR": true, "CANCELLED": true, "REJECTED": true, "REVIEW": true, "INCOMPLETE": true}

func Classify(reply map[string]any, t Target, now int64, pushed *bool, requestRows ...[]any) Verdict {
	repo, head := t.Repository, t.Head
	if BoolValue(reply["unavailable"]) {
		return Verdict{State: "ERROR", Detail: "the CI Scope server cannot read its job queue right now", Reason: "server"}
	}
	recent, ok := reply["recent"].([]any)
	if !ok {
		return Verdict{State: "ERROR", Detail: "the server sent a jobs reply this command cannot read", Reason: "server"}
	}
	matches := []map[string]any{}
	for _, value := range recent {
		job, ok := value.(map[string]any)
		if !ok || job == nil {
			return Verdict{State: "ERROR", Detail: "the server sent a jobs reply this command cannot read", Reason: "server"}
		}
		if StringValue(job["headSha"]) == head && strings.EqualFold(StringValue(job["repository"]), repo) {
			matches = append(matches, job)
		}
	}
	job := CurrentJob(matches)
	if job == nil {
		if pushed != nil && !*pushed {
			return Verdict{State: "NOT-TRACKED", Detail: "commit " + head[:7] + " is not pushed", Reason: "not-pushed"}
		}
		return Verdict{State: "NOT-TRACKED", Detail: "no check for this commit: no pull request, a draft, or the repository is not connected"}
	}
	var requests []any
	if len(requestRows) > 0 {
		requests = requestRows[0]
	}
	return jobVerdict(job, reply, now, requests)
}

func CurrentJob(jobs []map[string]any) map[string]any {
	live := []map[string]any{}
	for _, j := range jobs {
		if !BoolValue(j["superseded"]) {
			live = append(live, j)
		}
	}
	if len(live) == 0 {
		live = jobs
	}
	if len(live) == 0 {
		return nil
	}
	best := live[0]
	for _, job := range live[1:] {
		if IntValue(job["createdAt"]) > IntValue(best["createdAt"]) {
			best = job
		}
	}
	return best
}

func jobVerdict(job, reply map[string]any, now int64, requests []any) Verdict {
	short := StringValue(job["headSha"])
	if len(short) > 7 {
		short = short[:7]
	}
	status := StringValue(job["status"])
	report, _ := job["report"].(map[string]any)
	switch status {
	case "succeeded":
		return Verdict{State: "PASSED", Detail: "all checks passed for " + short, Job: job}
	case "cancelled":
		return Verdict{State: "CANCELLED", Detail: "the check was cancelled for " + short, Job: job}
	case "failed":
		if BoolValue(report["environment"]) {
			return Verdict{State: "ENVIRONMENT-ERROR", Detail: "the machine failed, not the code (" + short + ")", Job: job}
		}
		return failedVerdict(job, report, now, requests)
	case "queued":
		seen, ok := reply["agentSeenAt"]
		if !ok || seen == nil || now-IntValue(seen) > 120000 {
			since := "since the server restarted"
			if seen != nil {
				since = "for " + Age(now-IntValue(seen))
			}
			return Verdict{State: "AGENT-OFFLINE", Detail: "queued, but the Mac agent has not been heard from " + since, Job: job}
		}
		queued, active := IntValue(reply["queued"]), IntValue(reply["active"])
		unit := "jobs"
		if queued == 1 {
			unit = "job"
		}
		return Verdict{State: "QUEUED", Detail: fmt.Sprintf("%d %s queued, %d running on the Mac", queued, unit, active), Job: job}
	case "leased", "running":
		return Verdict{State: "RUNNING", Detail: runningDetail(job, now), Job: job}
	default:
		return Verdict{State: "ERROR", Detail: fmt.Sprintf("the server reported an unknown job status %q", status), Job: job}
	}
}

func failedVerdict(job, report map[string]any, now int64, requests []any) Verdict {
	short := StringValue(job["headSha"])
	if len(short) > 7 {
		short = short[:7]
	}
	checks, _ := report["checks"].([]any)
	failed := []string{}
	gated := false
	for _, v := range checks {
		c, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if c["status"] == "failed" {
			id := StringValue(c["id"])
			failed = append(failed, id)
			if id == "protected-files" || strings.Contains(StringValue(c["detail"]), "runner-config-changed") || strings.Contains(StringValue(c["detail"]), "test-build-config-changed") {
				gated = true
			}
		}
	}
	detail := "the check failed for " + short
	if len(failed) > 0 {
		detail = "checks failed for " + short + ": " + strings.Join(failed, ", ")
	} else if summary := StringValue(report["summary"]); summary != "" {
		for strings.HasPrefix(summary, "CI Scope: ") {
			_, rest, ok := strings.Cut(summary, " — ")
			if !ok {
				break
			}
			summary = rest
		}
		detail += ": " + summary
	}
	return ownerVerdict(job, report, now, requests, failureInfo{detail: detail, short: short, gated: gated})
}

type failureInfo struct {
	detail, short string
	gated         bool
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
	var pending map[string]any
	for _, row := range mine {
		item := row.(map[string]any)
		if item["status"] == "pending" && IntValue(item["id"]) > IntValue(pending["id"]) {
			pending = item
		}
	}
	if pending != nil {
		id := IntValue(pending["id"])
		return Verdict{State: "NEEDS-OWNER", Detail: fmt.Sprintf("owner request #%d is pending for %s", id, short), RequestID: id, Job: job, requests: mine}
	}
	if !gated {
		return Verdict{State: "FAILED", Detail: detail, Job: job, requests: mine}
	}
	var decided map[string]any
	for _, row := range mine {
		item := row.(map[string]any)
		status := item["status"]
		if status == "approved" || status == "applied" || status == "rejected" {
			if decided == nil || IntValue(item["id"]) > IntValue(decided["id"]) {
				decided = item
			}
		}
	}
	if decided != nil {
		v := decidedVerdict(job, report, decided, detail)
		v.requests = mine
		return v
	}
	completed := IntValue(report["completedAt"])
	if completed > 0 && now-completed < 60000 {
		return Verdict{State: "NEEDS-OWNER", Detail: "the owner request is being recorded", Reason: "recording", Job: job, requests: mine}
	}
	return Verdict{State: "FAILED", Detail: detail, Reason: "owner-gated", Job: job, requests: mine}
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

func runningCheck(job map[string]any) map[string]any {
	items, _ := job["progress"].([]any)
	for _, v := range items {
		c, ok := v.(map[string]any)
		if ok && c["state"] == "running" {
			return c
		}
	}
	return nil
}
func runningDetail(job map[string]any, now int64) string {
	c := runningCheck(job)
	if c == nil {
		progress, _ := job["progress"].([]any)
		done := 0
		for _, row := range progress {
			if item, ok := row.(map[string]any); ok && (item["state"] == "passed" || item["state"] == "failed") {
				done++
			}
		}
		short := StringValue(job["headSha"])
		if len(short) > 7 {
			short = short[:7]
		}
		if done > 0 {
			return fmt.Sprintf("%d checks finished, the next one is starting for %s", done, short)
		}
		return "the check is starting for " + short
	}
	text := StringValue(c["id"])
	if step := StringValue(c["step"]); step != "" {
		text += " " + step
	}
	if n := counts(c); n != "" {
		text += " " + n
	}
	if at := job["progressAt"]; ExactInteger(at) {
		text += ", last progress " + Age(now-IntValue(at)) + " ago"
	}
	return strings.TrimSpace(text)
}
func counts(item map[string]any) string {
	current, cok := item["current"]
	total, tok := item["total"]
	cok, tok = cok && ExactInteger(current), tok && ExactInteger(total)
	if !cok && !tok {
		return ""
	}
	c, t := "?", ""
	if cok {
		c = strconv.FormatInt(IntValue(current), 10)
	}
	if tok {
		t = "/"
		if BoolValue(item["approx"]) {
			t += "≈"
		}
		t += strconv.FormatInt(IntValue(total), 10)
	}
	return "[" + c + t + "]"
}
func Age(ms int64) string {
	s := ms / 1000
	if s < 0 {
		s = 0
	}
	if s < 120 {
		return fmt.Sprintf("%ds", s)
	}
	if s < 7200 {
		return fmt.Sprintf("%dm%02ds", s/60, s%60)
	}
	return fmt.Sprintf("%dh%02dm", s/3600, s%3600/60)
}
func BoolValue(v any) bool { b, _ := v.(bool); return b }
