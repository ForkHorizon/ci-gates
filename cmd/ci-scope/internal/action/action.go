// Runs control actions and attributes their results.
package action

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func RunAction(opts core.Options, t core.Target, api core.Server, agent string, out io.Writer) int {
	now := time.Now().UnixMilli()
	var before []map[string]any
	if opts.Command == "cancel" {
		if snapshot, err := core.FetchJobs(api, t, 5*time.Second); err == nil && !core.BoolValue(snapshot["unavailable"]) {
			if _, valid := snapshot["recent"].([]any); valid {
				before = core.MatchingJobs(snapshot, t)
			}
		}
	}
	status, body, err := api.Request("POST", api.Base+"/api/ci/v2/local-gates/"+opts.Command, core.Credential{Header: core.AgentHeader, Token: agent}, map[string]any{"repository": t.Repository, "headSha": t.Head}, 15*time.Second)
	if err != nil {
		detail := "cannot reach the CI Scope server"
		if !strings.Contains(err.Error(), "(ConnectError)") {
			// The request may have arrived: never suggest repeating a rerun that could interrupt the new run.
			detail = "the CI Scope server did not answer; the " + opts.Command + " may have been applied"
		}
		return core.Output(out, core.Verdict{State: "ERROR", Detail: detail, Reason: "server"}, &t, core.OutputView{Now: now, JSON: opts.JSON})
	}
	if status != 202 {
		return core.Output(out, actionRefused(opts.Command, t, status, body), &t, core.OutputView{Now: now, JSON: opts.JSON})
	}
	reply, err := core.FetchJobs(api, t, 5*time.Second)
	v := actionResult(opts.Command, t, api, actionResponse{body: body, reply: reply, before: before, err: err})
	v.Accepted = true
	return core.Output(out, v, &t, core.OutputView{Reply: reply, Now: now, JSON: opts.JSON})
}

func actionRefused(command string, t core.Target, status int, body map[string]any) core.Verdict {
	v := core.Verdict{State: "ERROR", Detail: fmt.Sprintf("the server refused %s (%d): tell the owner", command, status)}
	switch status {
	case 404:
		return core.Verdict{State: "NOT-TRACKED", Detail: "no check for this commit (" + t.Head[:7] + ")"}
	case 401:
		v.Detail = "the server refused the agent token (401): tell the owner"
	case 503:
		if body["error"] == "agent_control_not_configured" {
			v.Detail = "agent control is not configured on the server: tell the owner"
		} else {
			v.Detail, v.Reason = "the CI Scope server is temporarily unavailable; try again in a minute", "server"
		}
	default:
		if status >= 500 {
			// A deploy or proxy error, not a refusal; the request may have reached the server before it failed.
			v.Detail, v.Reason = fmt.Sprintf("the CI Scope server answered %d; the %s may have been applied", status, command), "server"
		}
	}
	return v
}

type actionResponse struct {
	body, reply map[string]any
	before      []map[string]any
	err         error
}

func actionResult(command string, t core.Target, api core.Server, response actionResponse) core.Verdict {
	body, reply, before, readErr := response.body, response.reply, response.before, response.err
	_, valid := reply["recent"].([]any)
	if readErr != nil || !valid || core.BoolValue(reply["unavailable"]) {
		v := core.Verdict{State: "ERROR", Detail: command + " was accepted, but the job state could not be read", Reason: "control"}
		if command == "rerun" {
			if known, ok := rerunCounts(body, t); ok {
				known.Reason = "control"
				return known
			}
		}
		if command == "cancel" && validCount(body["cancelled"]) && core.IntValue(body["cancelled"]) == 0 {
			v.Detail = "nothing to cancel, but the current job state could not be read"
		}
		return v
	}
	if command == "rerun" {
		return rerunOutcome(t, body, core.CurrentJob(core.MatchingJobs(reply, t)))
	}
	return cancelOutcome(t, api, body, reply, before)
}

func rerunOutcome(t core.Target, body, job map[string]any) core.Verdict {
	v := core.Verdict{State: "ERROR", Detail: "rerun was accepted, but the server reply was incomplete", Reason: "control", Job: job}
	if known, ok := rerunCounts(body, t); ok {
		known.Job = job
		known.Reason = "control"
		return known
	}
	if !validCount(body["requeued"]) || !validCount(body["interrupted"]) || job == nil {
		return v
	}
	switch {
	case job["status"] == "queued":
		v.State, v.Detail = "QUEUED", "already queued"
	case job["stopping"] == "restart":
		v.State, v.Detail = "RUNNING", "already restarting"
	case job["stopping"] == "cancel":
		v.State, v.Detail = "RUNNING", "being stopped; run ci-scope wait and follow its next: line"
	case job["status"] == "leased" || job["status"] == "running":
		v.State, v.Detail = "RUNNING", "the check is already running"
	case job["status"] == "succeeded":
		v.State, v.Detail, v.Reason = "PASSED", "check finished before rerun was confirmed", ""
	case job["status"] == "cancelled":
		v.State, v.Detail, v.Reason = "CANCELLED", "check finished before rerun was confirmed", ""
	case job["status"] == "failed":
		report, _ := job["report"].(map[string]any)
		v.State, v.Detail, v.Reason = "FAILED", "check finished before rerun was confirmed", ""
		if core.BoolValue(report["environment"]) {
			v.State, v.Detail = "ENVIRONMENT-ERROR", "machine failed, not the code ("+t.Head[:7]+")"
		}
	}
	return v
}

func cancelOutcome(t core.Target, api core.Server, body, reply map[string]any, before []map[string]any) core.Verdict {
	v := core.Verdict{State: "ERROR", Detail: "cancel was accepted, but the server reply was incomplete", Reason: "control", Job: core.CurrentJob(core.MatchingJobs(reply, t))}
	if !validCount(body["cancelled"]) {
		return v
	}
	count := core.IntValue(body["cancelled"])
	if count == 0 {
		requests, err := core.RequestRowsForFailure(reply, t, api, 5*time.Second)
		if err != nil {
			v.Detail = "nothing to cancel; the owner request state could not be read"
			return v
		}
		v = core.Classify(reply, t, time.Now().UnixMilli(), nil, requests)
		v.Detail = "nothing to cancel"
		return v
	}
	candidate, ambiguous := CanceledCandidate(core.MatchingJobs(reply, t), before, count, body["matched"])
	if ambiguous {
		v.Detail = "cancel was accepted, but concurrent matching job changes make the result ambiguous"
		return v
	}
	if candidate == nil {
		return v
	}
	v.Job = candidate
	if candidate["status"] == "cancelled" {
		if CancelledWhileRunning(candidate) {
			v.State, v.Detail = "RUNNING", "cancel requested for "+t.Head[:7]
		} else {
			v.State, v.Detail, v.Reason = "CANCELLED", "check cancelled for "+t.Head[:7], ""
		}
	} else if candidate["stopping"] == "cancel" {
		v.State, v.Detail = "RUNNING", "cancel requested for "+t.Head[:7]
	}
	return v
}

func validCount(v any) bool { return core.ExactInteger(v) && core.IntValue(v) >= 0 }
func rerunCounts(body map[string]any, t core.Target) (core.Verdict, bool) {
	if !validCount(body["requeued"]) || !validCount(body["interrupted"]) {
		return core.Verdict{}, false
	}
	if core.IntValue(body["requeued"]) > 0 {
		return core.Verdict{State: "QUEUED", Detail: "check restarted for " + t.Head[:7]}, true
	}
	if core.IntValue(body["interrupted"]) > 0 {
		return core.Verdict{State: "RUNNING", Detail: "restart requested for " + t.Head[:7] + "; the current run is being stopped"}, true
	}
	return core.Verdict{}, false
}

func CanceledCandidate(after, before []map[string]any, count int64, matched any) (map[string]any, bool) {
	if len(after) == 0 {
		return nil, false
	}
	if len(before) == 0 {
		if count != 1 || !validCount(matched) || core.IntValue(matched) != 1 || len(after) != 1 {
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
	if count == 1 && validCount(matched) && core.IntValue(matched) == 1 && len(before) == 1 && len(after) == 1 && claimedDuringCancel(before[0], after[0]) {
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
		validCount(matched) && int64(len(after)) > core.IntValue(matched) {
		return nil, true
	}
	if actionable > 1 {
		for _, j := range candidates {
			if j["status"] == "cancelled" && j["report"] != nil && j["stopping"] != "cancel" {
				return nil, true
			}
		}
	}
	return core.CurrentJob(candidates), false
}

func cancelTransitions(after, before []map[string]any) ([]map[string]any, int64, bool, bool) {
	prior := map[string]map[string]any{}
	var actionable int64
	for _, j := range before {
		if id := core.StringValue(j["id"]); id != "" {
			prior[id] = j
		}
		if activeJob(j) && j["stopping"] != "cancel" {
			actionable++
		}
	}
	var candidates []map[string]any
	newlyVisible := false
	for _, j := range after {
		old, exists := prior[core.StringValue(j["id"])]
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
		if core.ExactInteger(old[field]) && core.ExactInteger(job[field]) && core.IntValue(old[field]) != core.IntValue(job[field]) {
			return true
		}
	}
	if core.ExactInteger(job["leasedAt"]) && old["leasedAt"] != job["leasedAt"] {
		return true
	}
	terminal := old["status"] == "succeeded" || old["status"] == "failed" || old["status"] == "cancelled"
	return terminal && activeJob(job)
}

func activeJob(j map[string]any) bool {
	return j["status"] == "queued" || j["status"] == "leased" || j["status"] == "running"
}
