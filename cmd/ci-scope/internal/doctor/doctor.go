// Inspects agent health and controls safe restarts.
package doctor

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

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

const agentService = "com.forkhorizon.ci-scope.agent"
const jobsPath = "/api/ci/v2/local-gates/jobs"

var launchAgentCall = launchAgent
var doctorNow = time.Now
var doctorPause = doctorSleep

func RunDoctor(opts core.Options, out, errOut io.Writer) int {
	settings, secrets, err := core.LoadSettings()
	defer core.RememberSecrets(secrets)()
	if err != nil {
		return core.SetupError(opts, out, err, secrets)
	}
	api := core.Server{Base: settings.URL, Read: settings.ReadToken, Ctx: core.CommandContext}
	return Doctor(api, nil, opts, out, secrets)
}
func RunDoctorForTarget(opts core.Options, t core.Target, api core.Server, out io.Writer, secrets []string) int {
	return Doctor(api, &t, opts, out, secrets)
}

func Doctor(api core.Server, t *core.Target, opts core.Options, out io.Writer, secrets []string) int {
	reply, err := api.Fetch(jobsPath, 5*time.Second)
	if err != nil {
		return doctorUnavailable(out, DoctorReport{Target: t, opts: opts, reply: reply, Secrets: secrets, ctx: api.Ctx}, "the CI Scope server could not confirm agent contact")
	}
	if core.BoolValue(reply["unavailable"]) {
		return doctorUnavailable(out, DoctorReport{Target: t, opts: opts, reply: reply, Secrets: secrets, ctx: api.Ctx}, "the CI Scope server job queue is unavailable")
	}
	if problem := validHealth(reply); problem != "" {
		return doctorUnavailable(out, DoctorReport{Target: t, opts: opts, reply: reply, Secrets: secrets, ctx: api.Ctx}, problem)
	}
	now := core.IntValue(reply["_serverNowMs"])
	date, hasDate := reply["_date"].(string)
	if parsed, parseErr := http.ParseTime(date); parseErr == nil {
		now = parsed.UnixMilli()
	} else {
		hasDate = false
	}
	if now == 0 {
		now = time.Now().UnixMilli()
	}
	seen := core.IntValue(reply["agentSeenAt"])
	installed, state, endpoint := launchAgentCall("print", 2*time.Second)
	report := DoctorReport{Target: t, opts: opts, reply: reply, Secrets: secrets, ctx: api.Ctx}
	if pause, paused := core.AgentPause(reply); paused {
		return ReportDoctor(out, pausedReport(report, pause, agentHealth{seen: seen, now: now, state: state}))
	}
	detail := "agentSeenAt: no contact reported"
	if seen > 0 {
		detail = "agentSeenAt: " + core.Age(now-seen) + " ago"
	}
	detail += "; launchd: " + state
	restartBlocked := false
	if opts.RestartAgent {
		message, blocked := restartDecision(api, agentHealth{seen: seen, now: now, dated: hasDate, installed: installed, endpoint: endpoint})
		detail += "; " + message
		if strings.HasPrefix(message, pausedRefusal) { // paused since the first read
			return ReportDoctor(out, pausedVerdict(report, detail, state))
		}
		restartBlocked = blocked
	}
	stateName := "PASSED"
	if opts.RestartAgent && restartBlocked {
		stateName = "ERROR"
	} else if (seen == 0 || now-seen > 120000) && !opts.RestartAgent {
		stateName = "AGENT-OFFLINE"
	}
	report.Verdict = core.Verdict{State: stateName, Detail: detail, Reason: "doctor"}
	return ReportDoctor(out, report)
}

func doctorUnavailable(out io.Writer, report DoctorReport, problem string) int {
	_, state, _ := launchAgentCall("print", 2*time.Second)
	report.Verdict = core.Verdict{State: "ERROR", Detail: problem + "; launchd: " + state, Reason: "doctor"}
	return ReportDoctor(out, report)
}

type DoctorReport struct {
	Target  *core.Target
	opts    core.Options
	reply   map[string]any
	Verdict core.Verdict
	Secrets []string
	ctx     context.Context // ends the search for leftovers when the caller stops waiting
	next    string          // replaces the usual next: line
}

func ReportDoctor(out io.Writer, report DoctorReport) int {
	t, opts, reply, v, secrets := report.Target, report.opts, report.reply, report.Verdict, report.Secrets
	detail := v.Detail
	log := ErrorLog(secrets)
	next := "check the agent diagnostics above"
	command := "ci-scope doctor"
	if t != nil {
		command = t.Command("doctor")
	}
	if strings.Contains(detail, "restart requested") {
		next = "run " + command + " again to check agent contact"
	}
	if report.next != "" {
		next = report.next
	}
	leftoverLines, leftovers := leftoverReport(report.ctx, secrets)
	if len(leftovers) > 0 {
		// The owner decides: an agent that reads this line must not take it as an order to kill.
		next += "; tell the owner about the leftover processes above, each with the command that stops it"
	}
	if opts.JSON {
		payload := map[string]any{"state": v.State, "exitCode": core.ExitCodes[v.State], "detail": v.Detail, "job": nil,
			"sinceProgressMs": nil, "agentSeenAt": reply["agentSeenAt"], "agentPause": reply["agentPause"], "stallMs": reply["stallMs"],
			"ownerRequests": []any{}, "log": log, "leftoverProcesses": leftovers, "next": next}
		clean := core.ScrubValue(payload, secrets, "").(map[string]any)
		clean["next"] = core.ScrubInstruction(next, secrets)
		_, _ = fmt.Fprintln(out, core.MustJSON(clean))
	} else {
		_, _ = fmt.Fprintf(out, "CI Scope: %s — %s\n", v.State, core.Redact(detail, secrets))
		for _, line := range append(log, leftoverLines...) {
			_, _ = fmt.Fprintln(out, line)
		}
		_, _ = fmt.Fprintf(out, "next: %s\n", core.ScrubInstruction(next, secrets))
	}
	return core.ExitCodes[v.State]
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

func ErrorLog(secrets []string) []string {
	home := core.HomeDir()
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
		lines[i] = core.RedactLog(lines[i], secrets)
	}
	return lines
}

type agentHealth struct {
	seen, now        int64
	dated, installed bool
	endpoint, state  string
}

func restartDecision(api core.Server, health agentHealth) (string, bool) {
	switch {
	case !health.dated:
		return "the CI Scope server did not supply a valid response time", true
	case !health.installed:
		return "the LaunchAgent is not installed or its state could not be read", true
	case !sameEndpoint(api.Base, health.endpoint):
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

func confirmAbsent(api core.Server) string {
	until := doctorNow().Add(45 * time.Second)
	for doctorNow().Before(until) {
		if !doctorPause(api.Ctx, core.MinDuration(core.PollInterval, until.Sub(doctorNow()))) {
			return "restart cancelled"
		}
		reply, err := api.Fetch(jobsPath, 5*time.Second)
		if err != nil || core.BoolValue(reply["unavailable"]) || validHealth(reply) != "" {
			return "the CI Scope server could not confirm agent contact"
		}
		if pause, paused := core.AgentPause(reply); paused {
			return pausedRefusal + " (" + pause.Text + ")"
		}
		if reply["agentSeenAt"] != nil {
			return "the agent contacted the server during the 45s grace period"
		}
	}
	return ""
}
