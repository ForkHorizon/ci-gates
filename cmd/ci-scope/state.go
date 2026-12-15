// Maps server jobs and owner requests to verdicts.
package main

import (
	"fmt"
	"strconv"
	"strings"
)

type verdict struct {
	state, detail, reason string
	accepted              bool
	code                  int
	job                   map[string]any
	requestID             int64
	requests              []any
}

var exitCodes = map[string]int{"PASSED": 0, "FAILED": 1, "ENVIRONMENT-ERROR": 1, "CANCELLED": 1, "REJECTED": 1, "REVIEW": 1, "ERROR": 2, "QUEUED": 3, "RUNNING": 3, "AGENT-OFFLINE": 3, "NEEDS-OWNER": 4, "NOT-TRACKED": 5, "INCOMPLETE": 6}
var finalStates = map[string]bool{"PASSED": true, "FAILED": true, "ENVIRONMENT-ERROR": true, "CANCELLED": true, "REJECTED": true, "REVIEW": true, "INCOMPLETE": true}

func classify(reply map[string]any, t target, now int64, pushed *bool, requestRows ...[]any) verdict {
	repo, head := t.repository, t.head
	if boolValue(reply["unavailable"]) {
		return verdict{state: "ERROR", detail: "the CI Scope server cannot read its job queue right now", reason: "server"}
	}
	recent, ok := reply["recent"].([]any)
	if !ok {
		return verdict{state: "ERROR", detail: "the server sent a jobs reply this command cannot read", reason: "server"}
	}
	matches := []map[string]any{}
	for _, value := range recent {
		job, ok := value.(map[string]any)
		if !ok || job == nil {
			return verdict{state: "ERROR", detail: "the server sent a jobs reply this command cannot read", reason: "server"}
		}
		if stringValue(job["headSha"]) == head && strings.EqualFold(stringValue(job["repository"]), repo) {
			matches = append(matches, job)
		}
	}
	job := currentJob(matches)
	if job == nil {
		if pushed != nil && !*pushed {
			return verdict{state: "NOT-TRACKED", detail: "commit " + head[:7] + " is not pushed", reason: "not-pushed"}
		}
		return verdict{state: "NOT-TRACKED", detail: "no check for this commit: no pull request, a draft, or the repository is not connected"}
	}
	var requests []any
	if len(requestRows) > 0 {
		requests = requestRows[0]
	}
	return jobVerdict(job, reply, now, requests)
}

func currentJob(jobs []map[string]any) map[string]any {
	live := []map[string]any{}
	for _, j := range jobs {
		if !boolValue(j["superseded"]) {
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
		if intValue(job["createdAt"]) > intValue(best["createdAt"]) {
			best = job
		}
	}
	return best
}

func jobVerdict(job, reply map[string]any, now int64, requests []any) verdict {
	short := stringValue(job["headSha"])
	if len(short) > 7 {
		short = short[:7]
	}
	status := stringValue(job["status"])
	report, _ := job["report"].(map[string]any)
	switch status {
	case "succeeded":
		return verdict{state: "PASSED", detail: "all checks passed for " + short, job: job}
	case "cancelled":
		return verdict{state: "CANCELLED", detail: "the check was cancelled for " + short, job: job}
	case "failed":
		if boolValue(report["environment"]) {
			return verdict{state: "ENVIRONMENT-ERROR", detail: "the machine failed, not the code (" + short + ")", job: job}
		}
		return failedVerdict(job, report, now, requests)
	case "queued":
		seen, ok := reply["agentSeenAt"]
		if !ok || seen == nil || now-intValue(seen) > 120000 {
			since := "since the server restarted"
			if seen != nil {
				since = "for " + age(now-intValue(seen))
			}
			return verdict{state: "AGENT-OFFLINE", detail: "queued, but the Mac agent has not been heard from " + since, job: job}
		}
		queued, active := intValue(reply["queued"]), intValue(reply["active"])
		unit := "jobs"
		if queued == 1 {
			unit = "job"
		}
		return verdict{state: "QUEUED", detail: fmt.Sprintf("%d %s queued, %d running on the Mac", queued, unit, active), job: job}
	case "leased", "running":
		return verdict{state: "RUNNING", detail: runningDetail(job, now), job: job}
	default:
		return verdict{state: "ERROR", detail: fmt.Sprintf("the server reported an unknown job status %q", status), job: job}
	}
}

func failedVerdict(job, report map[string]any, now int64, requests []any) verdict {
	short := stringValue(job["headSha"])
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
			id := stringValue(c["id"])
			failed = append(failed, id)
			if id == "protected-files" || strings.Contains(stringValue(c["detail"]), "runner-config-changed") || strings.Contains(stringValue(c["detail"]), "test-build-config-changed") {
				gated = true
			}
		}
	}
	detail := "the check failed for " + short
	if len(failed) > 0 {
		detail = "checks failed for " + short + ": " + strings.Join(failed, ", ")
	} else if summary := stringValue(report["summary"]); summary != "" {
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

func ownerVerdict(job, report map[string]any, now int64, requests []any, info failureInfo) verdict {
	detail, short, gated := info.detail, info.short, info.gated
	mine := []any{}
	for _, row := range requests {
		item, ok := row.(map[string]any)
		if ok && item["kind"] == "protected" && stringValue(item["headSha"]) == stringValue(job["headSha"]) &&
			exactInteger(item["pullRequest"]) && exactInteger(job["pullRequest"]) && intValue(item["pullRequest"]) == intValue(job["pullRequest"]) {
			mine = append(mine, item)
		}
	}
	var pending map[string]any
	for _, row := range mine {
		item := row.(map[string]any)
		if item["status"] == "pending" && intValue(item["id"]) > intValue(pending["id"]) {
			pending = item
		}
	}
	if pending != nil {
		id := intValue(pending["id"])
		return verdict{state: "NEEDS-OWNER", detail: fmt.Sprintf("owner request #%d is pending for %s", id, short), requestID: id, job: job, requests: mine}
	}
	if !gated {
		return verdict{state: "FAILED", detail: detail, job: job, requests: mine}
	}
	var decided map[string]any
	for _, row := range mine {
		item := row.(map[string]any)
		status := item["status"]
		if status == "approved" || status == "applied" || status == "rejected" {
			if decided == nil || intValue(item["id"]) > intValue(decided["id"]) {
				decided = item
			}
		}
	}
	if decided != nil {
		v := decidedVerdict(job, report, decided, detail)
		v.requests = mine
		return v
	}
	completed := intValue(report["completedAt"])
	if completed > 0 && now-completed < 60000 {
		return verdict{state: "NEEDS-OWNER", detail: "the owner request is being recorded", reason: "recording", job: job, requests: mine}
	}
	return verdict{state: "FAILED", detail: detail, reason: "owner-gated", job: job, requests: mine}
}

func decidedVerdict(job, report, decided map[string]any, detail string) verdict {
	v := verdict{state: "FAILED", detail: detail, reason: "owner-gated", requestID: intValue(decided["id"]), job: job}
	if decided["status"] == "rejected" {
		v.reason = "owner-rejected"
		return v
	}
	completed, decidedAt, updated := intValue(report["completedAt"]), intValue(decided["decidedAt"]), intValue(job["updatedAt"])
	if completed > 0 && decidedAt > 0 && completed < decidedAt && (updated == 0 || updated < decidedAt) {
		v.reason = "owner-approved"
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
		short := stringValue(job["headSha"])
		if len(short) > 7 {
			short = short[:7]
		}
		if done > 0 {
			return fmt.Sprintf("%d checks finished, the next one is starting for %s", done, short)
		}
		return "the check is starting for " + short
	}
	text := stringValue(c["id"])
	if step := stringValue(c["step"]); step != "" {
		text += " " + step
	}
	if n := counts(c); n != "" {
		text += " " + n
	}
	if at := job["progressAt"]; exactInteger(at) {
		text += ", last progress " + age(now-intValue(at)) + " ago"
	}
	return strings.TrimSpace(text)
}
func counts(item map[string]any) string {
	current, cok := item["current"]
	total, tok := item["total"]
	cok, tok = cok && exactInteger(current), tok && exactInteger(total)
	if !cok && !tok {
		return ""
	}
	c, t := "?", ""
	if cok {
		c = strconv.FormatInt(intValue(current), 10)
	}
	if tok {
		t = "/"
		if boolValue(item["approx"]) {
			t += "≈"
		}
		t += strconv.FormatInt(intValue(total), 10)
	}
	return "[" + c + t + "]"
}
func age(ms int64) string {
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
func boolValue(v any) bool { b, _ := v.(bool); return b }
