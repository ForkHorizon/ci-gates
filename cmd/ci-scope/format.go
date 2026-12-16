// Formats verdicts and redacts sensitive output.
package main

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

const bashWaitNote = "(Bash timeout 600000 ms)"

type outputView struct {
	reply map[string]any
	now   int64
	json  bool
}

func output(writer io.Writer, v verdict, t *target, view outputView) int {
	reply, now, jsonMode := view.reply, view.now, view.json
	code := exitCodes[v.state]
	if v.accepted {
		code = 0
	}
	if v.code != 0 {
		code = v.code
	}
	next := "fix the error above, then run the same ci-scope command again"
	if t != nil {
		next = nextLine(v, *t, now, homeDir())
	}
	if jsonMode {
		if v.requests == nil {
			v.requests = []any{}
		}
		payload := map[string]any{"state": v.state, "exitCode": code, "detail": v.detail, "job": v.job, "sinceProgressMs": nil, "agentSeenAt": reply["agentSeenAt"], "stallMs": reply["stallMs"], "ownerRequests": v.requests, "next": next}
		if v.job != nil {
			if at := v.job["progressAt"]; exactInteger(at) {
				payload["sinceProgressMs"] = now - intValue(at)
			}
		}
		head := ""
		if t != nil {
			head = t.head
		}
		clean := scrubValue(payload, configuredSecrets(), head).(map[string]any)
		clean["next"] = scrubInstruction(next, configuredSecrets())
		_, _ = fmt.Fprintln(writer, mustJSON(clean))
	} else {
		_, _ = fmt.Fprintf(writer, "CI Scope: %s — %s\n", v.state, oneLine(redact(v.detail, configuredSecrets()), 400))
		for _, line := range checkLines(v.job, now) {
			_, _ = fmt.Fprintln(writer, redact(line, configuredSecrets()))
		}
		if t != nil {
			_, _ = fmt.Fprintf(writer, "next: %s\n", scrubInstruction(next, configuredSecrets()))
		} else {
			_, _ = fmt.Fprintln(writer, "next: fix the error above, then run the same ci-scope command again")
		}
	}
	if !v.accepted && t != nil && v.job != nil && (finalStates[v.state] || v.state == "NEEDS-OWNER" && v.requestID > 0) {
		markShown(*t, v)
	}
	return code
}
func nextLine(v verdict, t target, now int64, home string) string {
	wait := "run " + t.command("wait") + " " + bashWaitNote
	rerun := "run " + t.command("rerun")
	switch v.reason {
	case "timeout", "interrupted":
		return "run " + t.command("wait") + " again " + bashWaitNote
	case "control":
		return wait
	}
	switch v.state {
	case "PASSED":
		return "nothing to do: the check passed for this commit"
	case "ENVIRONMENT-ERROR", "CANCELLED":
		return rerun
	case "FAILED":
		return failedNext(v, t, rerun, home)
	case "RUNNING":
		if c := runningCheck(v.job); c != nil {
			if !exactInteger(c["current"]) {
				return wait + "; do not rerun: a step without a count may take up to 30 minutes"
			}
			if exactInteger(v.job["progressAt"]) && now-intValue(v.job["progressAt"]) >= 300000 {
				return oneLine(stringValue(c["id"]), 80) + " has not moved for " + age(now-intValue(v.job["progressAt"])) + ": " + rerun
			}
		}
		return wait
	case "NEEDS-OWNER":
		if v.requestID > 0 {
			return fmt.Sprintf("tell the owner to approve request #%d in the Inbox; after approval the check reruns, then %s", v.requestID, wait)
		}
		return "the owner request is being recorded; run " + t.command("status") + " again"
	case "NOT-TRACKED":
		if v.reason == "not-pushed" {
			return "push the commit to a pull request that is not a draft, then " + wait
		}
		return "open a pull request that is not a draft (or ask the owner to connect " + t.repository + "), then " + wait
	case "AGENT-OFFLINE":
		return "tell the owner the CI Scope agent on the Mac is not running, then " + wait
	case "ERROR":
		if v.reason == "server" {
			return "the CI Scope server did not answer; wait a minute, then run " + t.command("status")
		}
		return "fix the error above, then run " + t.command("status")
	}
	return wait
}
func markShown(t target, v verdict) {
	name, ok := shownMarkerName(v, "0")
	if !ok {
		return
	}
	dir := shownDir()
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

func shownDir() string {
	folder, _ := os.UserHomeDir()
	return filepath.Join(folder, ".cache/ci-scope/shown")
}

// shownMarkerName is the contract's shown-verdict marker: sha256(job id)-updatedAt-reviewKey-STATE.
func shownMarkerName(v verdict, reviewKey string) (string, bool) {
	id, ok := v.job["id"].(string)
	at := intValue(v.job["updatedAt"])
	if !ok || id == "" || at == 0 || reviewKey == "" {
		return "", false
	}
	hash := sha256.Sum256([]byte(id))
	return fmt.Sprintf("%s-%d-%s-%s", hex.EncodeToString(hash[:]), at, reviewKey, v.state), true
}

func checkLines(job map[string]any, now int64) []string {
	if job == nil {
		return nil
	}
	report, _ := job["report"].(map[string]any)
	if rows, _ := report["checks"].([]any); len(rows) > 0 && job["status"] != "leased" && job["status"] != "running" {
		lines := []string{}
		for _, row := range rows {
			if c, ok := row.(map[string]any); ok {
				lines = append(lines, "  "+oneLine(stringValue(c["id"]), 80)+"  "+oneLine(stringValue(c["status"]), 20)+"  "+oneLine(stringValue(c["detail"]), 240))
			}
		}
		return lines
	}
	rows, _ := job["progress"].([]any)
	lines := []string{}
	for _, row := range rows {
		if c, ok := row.(map[string]any); ok {
			parts := []string{oneLine(stringValue(c["id"]), 80), oneLine(stringValue(c["state"]), 20), oneLine(stringValue(c["step"]), 80), counts(c)}
			if c["state"] == "running" && exactInteger(job["progressAt"]) {
				parts = append(parts, "last progress "+age(now-intValue(job["progressAt"]))+" ago")
			}
			if detail := oneLine(stringValue(c["detail"]), 240); detail != "" {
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

func failedNext(v verdict, t target, rerun, home string) string {
	switch v.reason {
	case "owner-approved":
		return fmt.Sprintf("the owner approved request #%d but the check did not rerun: %s", v.requestID, rerun)
	case "owner-rejected":
		return fmt.Sprintf("the owner rejected request #%d: remove that change with a new commit", v.requestID)
	case "owner-gated":
		if v.requestID > 0 {
			return fmt.Sprintf("the check failed again after the owner approved request #%d: read the detail above, fix, commit, push", v.requestID)
		}
		return "a protected file or the test runner's config changed and no owner request is open for it: remove that change with a new commit and push"
	}
	hooks := os.Getenv("CI_SCOPE_HOOKS_DIR")
	if hooks == "" {
		hooks = filepath.Join(home, ".config/ci-scope/hooks")
	}
	root := t.root
	if root == "" {
		root = "<your checkout of " + t.repository + ">"
	}
	command := shellQuote(filepath.Join(hooks, "ci-scope-check")) + " --root " + shellQuote(root)
	for i := 0; i < len(t.flags); i++ {
		if t.flags[i] == "--root" {
			i++
			continue
		}
		if t.flags[i] == "--head" && v.job != nil {
			parts := strings.Split(stringValue(v.job["id"]), "~")
			if len(parts) == 4 && headPattern.MatchString(parts[2]) {
				command += " --event pull_request --base " + parts[2]
			}
		}
		command += " " + shellQuote(t.flags[i])
	}
	return "the detail above is clipped to 240 characters; for the full output run " + command + " --json, fix, commit, push"
}
