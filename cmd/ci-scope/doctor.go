// Inspects agent health and controls safe restarts.
package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const agentService = "com.forkhorizon.ci-scope.agent"
const jobsPath = "/api/ci/v2/local-gates/jobs"

var launchAgentCall = launchAgent
var doctorNow = time.Now
var doctorPause = doctorSleep

func runDoctor(opts options, out, errOut io.Writer) int {
	settings, secrets, err := loadSettings()
	defer rememberSecrets(secrets)()
	if err != nil {
		return setupError(opts, out, err, secrets)
	}
	api := server{base: settings.url, read: settings.readToken, ctx: commandContext}
	return doctor(api, nil, opts, out, secrets)
}
func runDoctorForTarget(opts options, t target, api server, out io.Writer, secrets []string) int {
	return doctor(api, &t, opts, out, secrets)
}

func doctor(api server, t *target, opts options, out io.Writer, secrets []string) int {
	reply, err := api.fetch(jobsPath, 5*time.Second)
	if err != nil {
		return doctorUnavailable(out, doctorReport{target: t, opts: opts, reply: reply, secrets: secrets}, "the CI Scope server could not confirm agent contact")
	}
	if boolValue(reply["unavailable"]) {
		return doctorUnavailable(out, doctorReport{target: t, opts: opts, reply: reply, secrets: secrets}, "the CI Scope server job queue is unavailable")
	}
	if problem := validHealth(reply); problem != "" {
		return doctorUnavailable(out, doctorReport{target: t, opts: opts, reply: reply, secrets: secrets}, problem)
	}
	now := intValue(reply["_serverNowMs"])
	date, hasDate := reply["_date"].(string)
	if parsed, parseErr := http.ParseTime(date); parseErr == nil {
		now = parsed.UnixMilli()
	} else {
		hasDate = false
	}
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	seen := intValue(reply["agentSeenAt"])
	installed, state, endpoint := launchAgentCall("print", 2*time.Second)
	detail := "agentSeenAt: no contact reported"
	if seen > 0 {
		detail = "agentSeenAt: " + age(now-seen) + " ago"
	}
	detail += "; launchd: " + state
	restartBlocked := false
	if opts.restartAgent {
		message, blocked := restartDecision(api, agentHealth{seen: seen, now: now, dated: hasDate, installed: installed, endpoint: endpoint})
		detail += "; " + message
		restartBlocked = blocked
	}
	stateName := "PASSED"
	if opts.restartAgent && restartBlocked {
		stateName = "ERROR"
	} else if (seen == 0 || now-seen > 120000) && !opts.restartAgent {
		stateName = "AGENT-OFFLINE"
	}
	return reportDoctor(out, doctorReport{target: t, opts: opts, reply: reply, verdict: verdict{state: stateName, detail: detail, reason: "doctor"}, secrets: secrets})
}

func doctorUnavailable(out io.Writer, report doctorReport, problem string) int {
	_, state, _ := launchAgentCall("print", 2*time.Second)
	report.verdict = verdict{state: "ERROR", detail: problem + "; launchd: " + state, reason: "doctor"}
	return reportDoctor(out, report)
}

type doctorReport struct {
	target  *target
	opts    options
	reply   map[string]any
	verdict verdict
	secrets []string
}

func reportDoctor(out io.Writer, report doctorReport) int {
	t, opts, reply, v, secrets := report.target, report.opts, report.reply, report.verdict, report.secrets
	detail := v.detail
	log := errorLog(secrets)
	next := "check the agent diagnostics above"
	command := "ci-scope doctor"
	if t != nil {
		command = t.command("doctor")
	}
	if strings.Contains(detail, "restart requested") {
		next = "run " + command + " again to check agent contact"
	}
	if opts.json {
		payload := map[string]any{"state": v.state, "exitCode": exitCodes[v.state], "detail": v.detail, "job": nil,
			"sinceProgressMs": nil, "agentSeenAt": reply["agentSeenAt"], "stallMs": reply["stallMs"],
			"ownerRequests": []any{}, "log": log, "next": next}
		clean := scrubValue(payload, secrets, "").(map[string]any)
		clean["next"] = scrubInstruction(next, secrets)
		_, _ = fmt.Fprintln(out, mustJSON(clean))
	} else {
		_, _ = fmt.Fprintf(out, "CI Scope: %s — %s\n", v.state, redact(detail, secrets))
		for _, line := range log {
			_, _ = fmt.Fprintln(out, line)
		}
		_, _ = fmt.Fprintf(out, "next: %s\n", scrubInstruction(next, secrets))
	}
	return exitCodes[v.state]
}

func launchAgent(operation string, timeout time.Duration) (bool, string, string) {
	if runtime.GOOS != "darwin" {
		return false, "unavailable", ""
	}
	uid := os.Getuid()
	args := []string{operation, fmt.Sprintf("gui/%d/%s", uid, agentService)}
	if operation == "kickstart" {
		args = []string{"kickstart", "-k", fmt.Sprintf("gui/%d/%s", uid, agentService)}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/launchctl", args...)
	out, err := cmd.Output()
	if err != nil {
		return false, "not installed or unavailable", ""
	}
	return true, launchState(out), launchAgentEndpoint(out)
}

// launchState is the service's own state: the first "state = " line; later ones belong to nested sections.
func launchState(out []byte) string {
	for _, line := range strings.Split(string(out), "\n") {
		if value, found := strings.CutPrefix(strings.TrimSpace(line), "state = "); found {
			return strings.TrimSpace(value)
		}
	}
	return "installed"
}

func exactInteger(v any) bool {
	switch n := v.(type) {
	case int, int64:
		return true
	case float64:
		return n == float64(int64(n))
	}
	return false
}
func errorLog(secrets []string) []string {
	home := homeDir()
	path := filepath.Join(home, "Library/Logs/CI-Scope/agent.err.log")
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return []string{"agent.err.log: missing"}
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return []string{"agent.err.log: unavailable"}
	}
	partial := info.Size() > 128*1024
	if partial {
		if _, err = f.Seek(-128*1024, io.SeekEnd); err != nil {
			return []string{"agent.err.log: unavailable"}
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, 128*1024))
	if err != nil {
		return []string{"agent.err.log: unavailable"}
	}
	if partial {
		if index := strings.IndexByte(string(raw), '\n'); index >= 0 {
			raw = raw[index+1:]
		} else {
			raw = nil
		}
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) > 20 {
		lines = lines[len(lines)-20:]
	}
	for i := range lines {
		lines[i] = redactLog(lines[i], secrets)
	}
	return lines
}

type agentHealth struct {
	seen, now        int64
	dated, installed bool
	endpoint         string
}

func restartDecision(api server, health agentHealth) (string, bool) {
	switch {
	case !health.dated:
		return "the CI Scope server did not supply a valid response time", true
	case !health.installed:
		return "the LaunchAgent is not installed or its state could not be read", true
	case !sameEndpoint(api.base, health.endpoint):
		return "the configured CI Scope server does not match the installed LaunchAgent", true
	case health.seen > 0 && health.now-health.seen <= 120000:
		return "the agent is alive (heard from within 120s)", true
	}
	absent := health.seen == 0
	if absent {
		if problem := confirmAbsent(api); problem != "" {
			return problem, true
		}
	}
	ok, message, _ := safeKickstart(api, health.endpoint, absent)
	if !ok {
		return message, true
	}
	return "restart requested", false
}

func confirmAbsent(api server) string {
	until := doctorNow().Add(45 * time.Second)
	for doctorNow().Before(until) {
		if !doctorPause(api.ctx, minDuration(pollInterval, until.Sub(doctorNow()))) {
			return "restart cancelled"
		}
		reply, err := api.fetch(jobsPath, 5*time.Second)
		if err != nil || boolValue(reply["unavailable"]) || validHealth(reply) != "" {
			return "the CI Scope server could not confirm agent contact"
		}
		if reply["agentSeenAt"] != nil {
			return "the agent contacted the server during the 45s grace period"
		}
	}
	return ""
}
