// Formats verdicts and redacts sensitive output.
package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const BashWaitNote = "(Bash timeout 600000 ms)"

type OutputView struct {
	Reply map[string]any
	Now   int64
	JSON  bool
}

func Output(writer io.Writer, v Verdict, t *Target, view OutputView) int {
	reply, now, jsonMode := view.Reply, view.Now, view.JSON
	code := ExitCodes[v.State]
	if v.Accepted {
		code = 0
	}
	if v.Code != 0 {
		code = v.Code
	}
	next := "fix the error above, then run the same ci-scope command again"
	if t != nil {
		next = nextLine(v, *t, now, HomeDir())
	}
	if jsonMode {
		if v.requests == nil {
			v.requests = []any{}
		}
		payload := map[string]any{"state": v.State, "exitCode": code, "detail": v.Detail, "job": v.Job, "sinceProgressMs": nil, "agentSeenAt": reply["agentSeenAt"], "agentPause": reply["agentPause"], "stallMs": reply["stallMs"], "ownerRequests": v.requests, "next": next}
		if v.Job != nil {
			if at := v.Job["progressAt"]; ExactInteger(at) {
				payload["sinceProgressMs"] = now - IntValue(at)
			}
		}
		head := ""
		if t != nil {
			head = t.Head
		}
		clean := ScrubValue(payload, ConfiguredSecrets(), head).(map[string]any)
		clean["next"] = ScrubInstruction(next, ConfiguredSecrets())
		_, _ = fmt.Fprintln(writer, MustJSON(clean))
	} else {
		_, _ = fmt.Fprintf(writer, "CI Scope: %s — %s\n", v.State, OneLine(Redact(v.Detail, ConfiguredSecrets()), 400))
		for _, line := range append(CheckLines(v.Job, now), historyLines(v.Job, now)...) {
			_, _ = fmt.Fprintln(writer, Redact(line, ConfiguredSecrets()))
		}
		if t != nil {
			_, _ = fmt.Fprintf(writer, "next: %s\n", ScrubInstruction(next, ConfiguredSecrets()))
		} else {
			_, _ = fmt.Fprintln(writer, "next: fix the error above, then run the same ci-scope command again")
		}
	}
	if !v.Accepted && t != nil && v.Job != nil && (FinalStates[v.State] || v.State == "NEEDS-OWNER" && v.RequestID > 0) {
		MarkShown(*t, v)
	}
	return code
}
func nextLine(v Verdict, t Target, now int64, home string) string {
	wait := "run " + t.Command("wait") + " " + BashWaitNote
	rerun := "run " + t.Command("rerun")
	switch v.Reason {
	case "timeout", "interrupted":
		return "run " + t.Command("wait") + " again " + BashWaitNote
	case "control":
		return wait
	}
	switch v.State {
	case "PASSED":
		return "nothing to do: the check passed for this commit"
	case "ENVIRONMENT-ERROR", "CANCELLED":
		return rerun
	case "FAILED":
		return failedNext(v, t, rerun, home)
	case "RUNNING":
		if c := runningCheck(v.Job); c != nil {
			if !ExactInteger(c["current"]) {
				return wait + "; do not rerun: a step without a count may take up to 30 minutes"
			}
			if ExactInteger(v.Job["progressAt"]) && now-IntValue(v.Job["progressAt"]) >= 300000 {
				return OneLine(StringValue(c["id"]), 80) + " has not moved for " + Age(now-IntValue(v.Job["progressAt"])) + ": " + rerun
			}
		}
		return wait
	case "NEEDS-OWNER":
		if v.RequestID > 0 {
			unsure := ""
			if v.unsure != "" {
				unsure = " (" + v.unsure + ")"
			}
			return fmt.Sprintf("tell the owner to approve request #%d in the Inbox%s; after approval the check reruns, then %s", v.RequestID, unsure, wait)
		}
		return "the owner request is being recorded; run " + t.Command("status") + " again"
	case "NOT-TRACKED":
		if v.Reason == "not-pushed" {
			return "push the commit to a pull request that is not a draft, then " + wait
		}
		return "open a pull request that is not a draft (or ask the owner to connect " + t.Repository + "), then " + wait
	case "AGENT-OFFLINE":
		return "tell the owner the CI Scope agent on the Mac is not running, then " + wait
	case "ERROR":
		if v.Reason == "server" {
			return "the CI Scope server did not answer; wait a minute, then run " + t.Command("status")
		}
		return "fix the error above, then run " + t.Command("status")
	}
	return pauseNote(v) + wait
}
func MarkShown(t Target, v Verdict) {
	name, ok := ShownMarkerName(v, "0")
	if !ok {
		return
	}
	dir := ShownDir()
	if os.MkdirAll(dir, 0700) == nil {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		cutoff := time.Now().Add(-7 * 24 * time.Hour)
		for _, entry := range entries {
			if info, e := entry.Info(); e == nil && info.ModTime().Before(cutoff) {
				if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
					continue
				}
			}
		}
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			return
		}
	}
}

func ShownDir() string {
	folder, _ := os.UserHomeDir()
	return filepath.Join(folder, ".cache/ci-scope/shown")
}

// shownMarkerName is the contract's shown-verdict marker: sha256(job id)-updatedAt-reviewKey-STATE.
func ShownMarkerName(v Verdict, reviewKey string) (string, bool) {
	id, ok := v.Job["id"].(string)
	at := IntValue(v.Job["updatedAt"])
	if !ok || id == "" || at == 0 || reviewKey == "" {
		return "", false
	}
	hash := sha256.Sum256([]byte(id))
	return fmt.Sprintf("%s-%d-%s-%s", hex.EncodeToString(hash[:]), at, reviewKey, v.State), true
}

func CheckLines(job map[string]any, now int64) []string {
	if job == nil {
		return nil
	}
	report, _ := job["report"].(map[string]any)
	if rows, _ := report["checks"].([]any); len(rows) > 0 && job["status"] != "leased" && job["status"] != "running" {
		lines := []string{}
		for _, row := range rows {
			if c, ok := row.(map[string]any); ok {
				lines = append(lines, "  "+OneLine(StringValue(c["id"]), 80)+"  "+OneLine(StringValue(c["status"]), 20)+"  "+OneLine(StringValue(c["detail"]), 240))
			}
		}
		return lines
	}
	rows, _ := job["progress"].([]any)
	lines := []string{}
	for _, row := range rows {
		if c, ok := row.(map[string]any); ok {
			parts := []string{OneLine(StringValue(c["id"]), 80), OneLine(StringValue(c["state"]), 20), OneLine(StringValue(c["step"]), 80), counts(c)}
			if c["state"] == "running" && ExactInteger(job["progressAt"]) {
				parts = append(parts, "last progress "+Age(now-IntValue(job["progressAt"]))+" ago")
			}
			if detail := OneLine(StringValue(c["detail"]), 240); detail != "" {
				parts = append(parts, detail)
			}
			kept := []string{}
			for _, p := range parts {
				if p != "" {
					kept = append(kept, p)
				}
			}
			lines = append(lines, "  "+strings.Join(kept, "  "))
		}
	}
	return lines
}

func failedNext(v Verdict, t Target, rerun, home string) string {
	first, also := "", ""
	if len(v.blockers) > 0 {
		also = " and fix " + strings.Join(v.blockers, ", ")
	}
	switch v.Reason {
	case "fix-first":
		first = v.fixFirstText() + ": "
	case "owner-approved":
		return fmt.Sprintf("the owner approved request #%d but the check did not rerun: %s", v.RequestID, rerun)
	case "owner-rejected":
		return fmt.Sprintf("the owner rejected request #%d: remove that change%s with a new commit", v.RequestID, also)
	case "owner-gated":
		if v.RequestID > 0 {
			return fmt.Sprintf("the check failed again after the owner approved request #%d: read the detail above, fix, commit, push", v.RequestID)
		}
		return "a protected file or the test runner's config changed and no owner request is open for it: remove that change" + also + " with a new commit and push"
	}
	if v.Reason == "" && overloaded(v.Job) {
		if rerunLeft(v.Job) {
			return "the Mac was overloaded when the tests failed, so one rerun is allowed: " + rerun + ", then " + t.Command("wait") + " " + BashWaitNote + "; if it fails again, fix it with a commit"
		}
		first = "the Mac was overloaded again or the one rerun for it is used up, so fix it with a commit: "
	}
	hooks := os.Getenv("CI_SCOPE_HOOKS_DIR")
	if hooks == "" {
		hooks = filepath.Join(home, ".config/ci-scope/hooks")
	}
	root := t.Root
	if root == "" {
		root = "<your checkout of " + t.Repository + ">"
	}
	command := ShellQuote(filepath.Join(hooks, "ci-scope-check")) + " --root " + ShellQuote(root)
	for i := 0; i < len(t.Flags); i++ {
		if t.Flags[i] == "--root" {
			i++
			continue
		}
		if t.Flags[i] == "--head" && v.Job != nil {
			parts := strings.Split(StringValue(v.Job["id"]), "~")
			if len(parts) == 4 && HeadPattern.MatchString(parts[2]) {
				command += " --event pull_request --base " + parts[2]
			}
		}
		command += " " + ShellQuote(t.Flags[i])
	}
	return first + "the detail above is clipped to 240 characters; for the full output run " + command + " --json, fix, commit, push"
}

func SetupError(opts Options, out io.Writer, err error, secrets []string) int {
	// Text mode ends with a next: line too, as every ci-scope reply does.
	return Output(out, Verdict{State: "ERROR", Detail: Redact(err.Error(), secrets)}, nil, OutputView{JSON: opts.JSON})
}
