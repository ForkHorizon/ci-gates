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
	blockers              []string // failed checks an owner's approval cannot clear
	unsure                string   // a check whose detail hides findings, so the approval may not be enough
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
	failed, blockers := []string{}, []string{}
	gated, unsure, asked := false, "", protectedDetail(checks)
	for _, v := range checks {
		c, ok := v.(map[string]any)
		if !ok {
			continue
		}
		id := StringValue(c["id"])
		switch c["status"] {
		case "failed":
			failed = append(failed, id)
			text := StringValue(c["detail"])
			gated = gated || id == "protected-files" || ownerRule(text)
			if !ownerClears(id, text, asked) {
				blockers = append(blockers, OneLine(id, 80))
			} else if moreFindings.MatchString(text) {
				unsure = OneLine(id, 80) + " has findings not shown here, which the approval may not clear"
			}
		case "skipped": // a required check that did not run fails the job too
			if BoolValue(c["required"]) {
				blockers = append(blockers, OneLine(id, 80))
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
	return ownerVerdict(job, report, now, requests, failureInfo{detail: detail, short: short, gated: gated, blockers: blockers, unsure: unsure})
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
