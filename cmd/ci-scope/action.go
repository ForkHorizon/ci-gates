// Runs control actions and attributes their results.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
)

type credential struct{ header, token string }

func readDevice(path string) (map[string]any, bool, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("device settings are not a regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 1_000_001))
	if err != nil || len(raw) > 1_000_000 {
		return nil, false, fmt.Errorf("cannot read device settings")
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, false, err
	}
	return data, info.Mode().Perm()&0o077 == 0, nil
}

func runAction(opts options, t target, api server, agent string, out io.Writer) int {
	now := time.Now().UnixMilli()
	var before []map[string]any
	if opts.command == "cancel" {
		if snapshot, err := fetchJobs(api, t, 5*time.Second); err == nil && !boolValue(snapshot["unavailable"]) {
			if _, valid := snapshot["recent"].([]any); valid {
				before = matchingJobs(snapshot, t)
			}
		}
	}
	status, body, err := api.request("POST", api.base+"/api/ci/v2/local-gates/"+opts.command, credential{header: agentHeader, token: agent}, map[string]any{"repository": t.repository, "headSha": t.head}, 15*time.Second)
	if err != nil {
		detail := "cannot reach the CI Scope server"
		if !strings.Contains(err.Error(), "(ConnectError)") {
			// The request may have arrived: never suggest repeating a rerun that could interrupt the new run.
			detail = "the CI Scope server did not answer; the " + opts.command + " may have been applied"
		}
		return output(out, verdict{state: "ERROR", detail: detail, reason: "server"}, &t, outputView{now: now, json: opts.json})
	}
	if status != 202 {
		return output(out, actionRefused(opts.command, t, status, body), &t, outputView{now: now, json: opts.json})
	}
	reply, err := fetchJobs(api, t, 5*time.Second)
	v := actionResult(opts.command, t, api, actionResponse{body: body, reply: reply, before: before, err: err})
	v.accepted = true
	return output(out, v, &t, outputView{reply: reply, now: now, json: opts.json})
}

func actionRefused(command string, t target, status int, body map[string]any) verdict {
	v := verdict{state: "ERROR", detail: fmt.Sprintf("the server refused %s (%d): tell the owner", command, status)}
	switch status {
	case 404:
		return verdict{state: "NOT-TRACKED", detail: "no check for this commit (" + t.head[:7] + ")"}
	case 401:
		v.detail = "the server refused the agent token (401): tell the owner"
	case 503:
		if body["error"] == "agent_control_not_configured" {
			v.detail = "agent control is not configured on the server: tell the owner"
		} else {
			v.detail, v.reason = "the CI Scope server is temporarily unavailable; try again in a minute", "server"
		}
	default:
		if status >= 500 {
			// A deploy or proxy error, not a refusal; the request may have reached the server before it failed.
			v.detail, v.reason = fmt.Sprintf("the CI Scope server answered %d; the %s may have been applied", status, command), "server"
		}
	}
	return v
}

type actionResponse struct {
	body, reply map[string]any
	before      []map[string]any
	err         error
}

func actionResult(command string, t target, api server, response actionResponse) verdict {
	body, reply, before, readErr := response.body, response.reply, response.before, response.err
	_, valid := reply["recent"].([]any)
	if readErr != nil || !valid || boolValue(reply["unavailable"]) {
		v := verdict{state: "ERROR", detail: command + " was accepted, but the job state could not be read", reason: "control"}
		if command == "rerun" {
			if known, ok := rerunCounts(body, t); ok {
				known.reason = "control"
				return known
			}
		}
		if command == "cancel" && validCount(body["cancelled"]) && intValue(body["cancelled"]) == 0 {
			v.detail = "nothing to cancel, but the current job state could not be read"
		}
		return v
	}
	if command == "rerun" {
		return rerunOutcome(t, body, currentJob(matchingJobs(reply, t)))
	}
	return cancelOutcome(t, api, body, reply, before)
}

func rerunOutcome(t target, body, job map[string]any) verdict {
	v := verdict{state: "ERROR", detail: "rerun was accepted, but the server reply was incomplete", reason: "control", job: job}
	if known, ok := rerunCounts(body, t); ok {
		known.job = job
		known.reason = "control"
		return known
	}
	if !validCount(body["requeued"]) || !validCount(body["interrupted"]) || job == nil {
		return v
	}
	switch {
	case job["status"] == "queued":
		v.state, v.detail = "QUEUED", "already queued"
	case job["stopping"] == "restart":
		v.state, v.detail = "RUNNING", "already restarting"
	case job["stopping"] == "cancel":
		v.state, v.detail = "RUNNING", "being stopped; run ci-scope wait and follow its next: line"
	case job["status"] == "leased" || job["status"] == "running":
		v.state, v.detail = "RUNNING", "the check is already running"
	case job["status"] == "succeeded":
		v.state, v.detail, v.reason = "PASSED", "check finished before rerun was confirmed", ""
	case job["status"] == "cancelled":
		v.state, v.detail, v.reason = "CANCELLED", "check finished before rerun was confirmed", ""
	case job["status"] == "failed":
		report, _ := job["report"].(map[string]any)
		v.state, v.detail, v.reason = "FAILED", "check finished before rerun was confirmed", ""
		if boolValue(report["environment"]) {
			v.state, v.detail = "ENVIRONMENT-ERROR", "machine failed, not the code ("+t.head[:7]+")"
		}
	}
	return v
}

func cancelOutcome(t target, api server, body, reply map[string]any, before []map[string]any) verdict {
	v := verdict{state: "ERROR", detail: "cancel was accepted, but the server reply was incomplete", reason: "control", job: currentJob(matchingJobs(reply, t))}
	if !validCount(body["cancelled"]) {
		return v
	}
	count := intValue(body["cancelled"])
	if count == 0 {
		requests, err := requestRowsForFailure(reply, t, api, 5*time.Second)
		if err != nil {
			v.detail = "nothing to cancel; the owner request state could not be read"
			return v
		}
		v = classify(reply, t, time.Now().UnixMilli(), nil, requests)
		v.detail = "nothing to cancel"
		return v
	}
	candidate, ambiguous := canceledCandidate(matchingJobs(reply, t), before, count, body["matched"])
	if ambiguous {
		v.detail = "cancel was accepted, but concurrent matching job changes make the result ambiguous"
		return v
	}
	if candidate == nil {
		return v
	}
	v.job = candidate
	if candidate["status"] == "cancelled" {
		if cancelledWhileRunning(candidate) {
			v.state, v.detail = "RUNNING", "cancel requested for "+t.head[:7]
		} else {
			v.state, v.detail, v.reason = "CANCELLED", "check cancelled for "+t.head[:7], ""
		}
	} else if candidate["stopping"] == "cancel" {
		v.state, v.detail = "RUNNING", "cancel requested for "+t.head[:7]
	}
	return v
}

func validCount(v any) bool { return exactInteger(v) && intValue(v) >= 0 }
func rerunCounts(body map[string]any, t target) (verdict, bool) {
	if !validCount(body["requeued"]) || !validCount(body["interrupted"]) {
		return verdict{}, false
	}
	if intValue(body["requeued"]) > 0 {
		return verdict{state: "QUEUED", detail: "check restarted for " + t.head[:7]}, true
	}
	if intValue(body["interrupted"]) > 0 {
		return verdict{state: "RUNNING", detail: "restart requested for " + t.head[:7] + "; the current run is being stopped"}, true
	}
	return verdict{}, false
}

func matchingJobs(reply map[string]any, t target) []map[string]any {
	rows, _ := reply["recent"].([]any)
	found := []map[string]any{}
	for _, row := range rows {
		job, ok := row.(map[string]any)
		if ok && job["headSha"] == t.head && strings.EqualFold(stringValue(job["repository"]), t.repository) {
			found = append(found, job)
		}
	}
	return found
}

func canceledCandidate(after, before []map[string]any, count int64, matched any) (map[string]any, bool) {
	if len(after) == 0 {
		return nil, false
	}
	if len(before) == 0 {
		if count != 1 || !validCount(matched) || intValue(matched) != 1 || len(after) != 1 {
			return nil, false
		}
		j := after[0]
		// matched 1 and cancelled 1 mean this job changed; with a report it was running when the cancel came.
		if j["status"] == "cancelled" {
			return j, false
		}
		if j["stopping"] == "cancel" && (j["status"] == "leased" || j["status"] == "running") {
			return j, false
		}
		return nil, true
	}
	if count == 1 && validCount(matched) && intValue(matched) == 1 && len(before) == 1 && len(after) == 1 && claimedDuringCancel(before[0], after[0]) {
		return after[0], false
	}
	candidates, actionable, newlyVisible, changed := cancelTransitions(after, before)
	if changed || int64(len(candidates)) > count {
		return nil, true
	}
	if int64(len(candidates)) != count {
		return nil, false
	}
	if newlyVisible && actionable > 0 || len(candidates) > 0 && actionable > count ||
		validCount(matched) && int64(len(after)) > intValue(matched) {
		return nil, true
	}
	if actionable > 1 {
		for _, j := range candidates {
			if j["status"] == "cancelled" && j["report"] != nil && j["stopping"] != "cancel" {
				return nil, true
			}
		}
	}
	return currentJob(candidates), false
}

func cancelTransitions(after, before []map[string]any) ([]map[string]any, int64, bool, bool) {
	prior := map[string]map[string]any{}
	var actionable int64
	for _, j := range before {
		if id := stringValue(j["id"]); id != "" {
			prior[id] = j
		}
		if activeJob(j) && j["stopping"] != "cancel" {
			actionable++
		}
	}
	var candidates []map[string]any
	newlyVisible := false
	for _, j := range after {
		old, exists := prior[stringValue(j["id"])]
		if !exists {
			if j["status"] == "cancelled" || j["stopping"] == "cancel" {
				candidates, newlyVisible = append(candidates, j), true
			}
			continue
		}
		if cancelSnapshotChanged(old, j) {
			return nil, actionable, newlyVisible, true
		}
		if activeJob(old) && old["stopping"] != "cancel" && (j["status"] == "cancelled" ||
			(j["status"] == "leased" || j["status"] == "running") && j["stopping"] == "cancel") {
			candidates = append(candidates, j)
		}
	}
	return candidates, actionable, newlyVisible, false
}

func cancelSnapshotChanged(old, job map[string]any) bool {
	for _, field := range []string{"agentReruns", "attempts"} {
		if exactInteger(old[field]) && exactInteger(job[field]) && intValue(old[field]) != intValue(job[field]) {
			return true
		}
	}
	if exactInteger(job["leasedAt"]) && old["leasedAt"] != job["leasedAt"] {
		return true
	}
	terminal := old["status"] == "succeeded" || old["status"] == "failed" || old["status"] == "cancelled"
	return terminal && activeJob(job)
}

func activeJob(j map[string]any) bool {
	return j["status"] == "queued" || j["status"] == "leased" || j["status"] == "running"
}
