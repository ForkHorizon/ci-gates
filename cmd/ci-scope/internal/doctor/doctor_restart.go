// Validates agent health and coordinates safe restarts.
package doctor

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func validHealth(reply map[string]any) string {
	if _, ok := reply["recent"].([]any); !ok {
		return "the CI Scope server returned an invalid jobs reply"
	}
	seen, exists := reply["agentSeenAt"]
	if !exists || seen != nil && (!core.ExactInteger(seen) || core.IntValue(seen) <= 0) {
		return "the CI Scope server returned an invalid agentSeenAt"
	}
	return ""
}

func launchAgentEndpoint(raw []byte) string {
	lines := strings.Split(string(raw), "\n")
	values := map[string]bool{}
	inside := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "environment = {") {
			inside = true
			continue
		}
		if inside && trimmed == "}" {
			inside = false
			continue
		}
		if inside && strings.HasPrefix(trimmed, "CI_SCOPE_CONTROL_PLANE_URL =>") {
			v := strings.TrimSpace(strings.TrimPrefix(trimmed, "CI_SCOPE_CONTROL_PLANE_URL =>"))
			if strings.HasPrefix(v, `"`) {
				unquoted, err := strconv.Unquote(v)
				if err != nil {
					return ""
				}
				v = unquoted
			}
			values[v] = true
		}
	}
	if len(values) != 1 {
		return ""
	}
	for v := range values {
		return v
	}
	return ""
}

func sameEndpoint(left, right string) bool {
	a, ea := url.Parse(left)
	b, eb := url.Parse(right)
	if ea != nil || eb != nil || a.Hostname() == "" || b.Hostname() == "" || a.User != nil || b.User != nil || a.RawQuery != "" || b.RawQuery != "" || a.Fragment != "" || b.Fragment != "" {
		return false
	}
	port := func(u *url.URL) string {
		if u.Port() != "" {
			return u.Port()
		}
		if u.Scheme == "https" {
			return "443"
		}
		if u.Scheme == "http" {
			return "80"
		}
		return ""
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b) && strings.TrimRight(a.EscapedPath(), "/") == strings.TrimRight(b.EscapedPath(), "/")
}

func safeKickstart(api core.Server, endpoint string, nullConfirmed bool) (bool, string, string) {
	if api.Ctx != nil && api.Ctx.Err() != nil {
		return false, "restart cancelled", ""
	}
	lock, refusal := core.LockRestart()
	if refusal != "" {
		return false, refusal, ""
	}
	restore := snapshotLock(lock)
	kicked := false
	defer func() {
		if !kicked {
			restore()
		}
		core.UnlockRestart(lock)
	}()
	if err := recordRestartCall(lock); err != nil {
		return false, "could not safely coordinate an agent restart", ""
	}
	installed, _, loaded := launchAgentCall("print", 2*time.Second)
	if !installed || !sameEndpoint(api.Base, loaded) || !sameEndpoint(api.Base, endpoint) {
		return false, "LaunchAgent configuration changed", loaded
	}
	checkedAt := time.Now().UnixNano()
	reply, err := api.Fetch(jobsPath, time.Second)
	if err != nil || core.BoolValue(reply["unavailable"]) || validHealth(reply) != "" {
		return false, "fresh health check failed", ""
	}
	if refusal := aliveAtServerTime(reply); refusal != "" {
		return false, refusal, loaded
	}
	if reply["agentSeenAt"] == nil && !nullConfirmed {
		return false, "waiting to confirm absent contact", loaded
	}
	if api.Ctx != nil && api.Ctx.Err() != nil {
		return false, "restart cancelled", loaded
	}
	if err := recordRestartCall(lock); err != nil {
		return false, "could not safely coordinate an agent restart", loaded
	}
	if time.Now().UnixNano()-checkedAt > int64(time.Second) {
		return false, "health check became stale", loaded
	}
	kicked = true
	ok, message, detail := launchAgentCall("kickstart", 15*time.Second)
	_ = recordRestartCall(lock)
	return ok, message, detail
}

var recordRestartCall = core.RecordRestart

// snapshotLock returns a function that puts back the lock's content and modification time: when no kickstart
// ran, a refusal must not look like a fresh restart (the cooldown falls back to the mtime for odd content).
func snapshotLock(lock *os.File) func() {
	previous := make([]byte, 64)
	n, _ := lock.ReadAt(previous, 0)
	info, statErr := lock.Stat()
	return func() {
		_ = core.WriteLock(lock, previous[:n])
		if statErr == nil {
			_ = os.Chtimes(lock.Name(), info.ModTime(), info.ModTime())
		}
	}
}

// aliveAtServerTime judges the last contact by the server's own clock; a missing or bad Date refuses. A paused agent is alive.
func aliveAtServerTime(reply map[string]any) string {
	if pause, paused := core.AgentPause(reply); paused {
		return pausedRefusal + " (" + pause.Text + ")"
	}
	date, _ := reply["_date"].(string)
	parsed, err := http.ParseTime(date)
	if err != nil {
		return "the CI Scope server did not supply a valid response time"
	}
	if seen := core.IntValue(reply["agentSeenAt"]); seen > 0 && parsed.UnixMilli()-seen <= 120000 {
		return "the agent is alive (heard from within 120s)"
	}
	return ""
}

func doctorSleep(ctx context.Context, delay time.Duration) bool {
	if ctx == nil {
		time.Sleep(delay)
		return true
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
