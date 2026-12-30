// Polls job state with bounded recovery and progress reporting.
package wait

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/doctor"
)

const serverGrace = 60 * time.Second
const pushGrace = 90 * time.Second

type FirstCount struct {
	value   int64
	elapsed time.Duration
}

func RunWaitLoop(opts core.Options, t core.Target, api core.Server, out io.Writer, secrets []string) int {
	return runWaitWith(opts, t, api, out, waitClock{now: time.Now, sleep: interruptibleSleep})
}

func interruptibleSleep(delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-core.CommandContext.Done():
	}
}

func runWaitWith(opts core.Options, t core.Target, api core.Server, out io.Writer, timing waitClock) int {
	clock, sleep := timing.now, timing.sleep
	pushed := core.IsPushed(t)
	poller := waitPoller{
		clock: clock, target: t, pushed: pushed,
		jobs: func(budget time.Duration) (map[string]any, error) { return core.FetchJobs(api, t, budget) },
		requests: func(reply map[string]any, budget time.Duration) ([]any, error) {
			return core.RequestRowsForFailure(reply, t, api, budget)
		},
	}
	var worker restartWorker
	restart := func(ctx context.Context) {
		worker.start(ctx, func(ctx context.Context) {
			bounded := api
			bounded.Ctx = ctx
			var diagnostics bytes.Buffer
			_ = doctor.Doctor(bounded, nil, core.Options{Command: "doctor", RestartAgent: true}, &diagnostics, core.ConfiguredSecrets())
		})
	}
	code := waitLoop(opts, t, out, waitServices{clock: waitClock{now: clock, sleep: sleep}, poll: poller.poll, restart: restart})
	worker.join()
	return code
}

type waitTracker struct {
	start                                 time.Time
	downSince, offlineSince               time.Time
	restarted                             bool
	lastState, lastActivity, lastProgress string
	lastPause                             string
	counts                                map[string]FirstCount
	lastReply                             map[string]any
	lastVerdict                           core.Verdict
	lastLine                              string
	boundaryProbe                         string
}

func waitLoop(opts core.Options, t core.Target, out io.Writer, services waitServices) int {
	clock := services.clock.now
	ctx, cancel := context.WithCancel(core.CommandContext)
	defer cancel()
	tracker := waitTracker{start: clock(), counts: map[string]FirstCount{}}
	if !opts.WaitStarted.IsZero() {
		tracker.start = opts.WaitStarted
	}
	deadline := tracker.start.Add(time.Duration(opts.Timeout * float64(time.Second)))
	for clock().Before(deadline) {
		if ctx.Err() != nil {
			return finishWait(out, opts, t, &tracker, clock())
		}
		started := clock()
		budget := tracker.pollBudget(deadline, started)
		if v, done := tracker.graceVerdict(started); done {
			if tracker.boundaryProbe == v.State {
				return core.Output(out, v, &t, core.OutputView{Reply: tracker.lastReply, Now: started.UnixMilli(), JSON: opts.JSON})
			}
			tracker.boundaryProbe = v.State
			budget = core.MinDuration(5*time.Second, deadline.Sub(started))
		}
		v, reply, err := services.poll(budget)
		now := clock()
		if ctx.Err() != nil {
			return finishWait(out, opts, t, &tracker, now)
		}
		if core.RejectedRequest(err) {
			return core.Output(out, core.Verdict{State: "ERROR", Detail: err.Error(), Reason: "auth"}, &t, core.OutputView{Reply: reply, Now: now.UnixMilli(), JSON: opts.JSON})
		}
		if err != nil || core.BoolValue(reply["unavailable"]) || v.State == "ERROR" && v.Reason == "server" {
			if v, done := tracker.failedPoll(started, now); done {
				return core.Output(out, v, &t, core.OutputView{Reply: tracker.lastReply, Now: now.UnixMilli(), JSON: opts.JSON})
			}
		} else {
			tracker.lastReply = reply
			tracker.boundaryProbe = ""
			tracker.recoverAgent(v, now, ctx, services.restart)
			if tracker.observe(v, now, out, opts) {
				return core.Output(out, v, &t, core.OutputView{Reply: reply, Now: now.UnixMilli(), JSON: opts.JSON})
			}
		}
		delay := core.MinDuration(core.PollInterval-clock().Sub(started), tracker.pollBudget(deadline, clock()))
		if delay > 0 {
			services.clock.sleep(delay)
		}
	}
	return finishWait(out, opts, t, &tracker, clock())
}

func finishWait(out io.Writer, opts core.Options, t core.Target, tracker *waitTracker, now time.Time) int {
	if errors.Is(core.CommandContext.Err(), context.Canceled) {
		return interruptedWait(out, opts, t, tracker.lastVerdict.Job, tracker.lastReply)
	}
	if v, done := tracker.graceVerdict(now); done {
		return core.Output(out, v, &t, core.OutputView{Reply: tracker.lastReply, Now: now.UnixMilli(), JSON: opts.JSON})
	}
	return StoppedWait(out, opts, t, tracker.lastVerdict, tracker.lastReply)
}

// failedPoll records a failed read. A failed final probe ends the wait with the window's verdict (never a second probe).
func (w *waitTracker) failedPoll(started, now time.Time) (core.Verdict, bool) {
	if w.boundaryProbe != "" {
		v, _ := w.graceVerdict(now)
		return v, true
	}
	w.noteFailure(started)
	return core.Verdict{}, false
}

func (w *waitTracker) noteFailure(started time.Time) {
	w.offlineSince = time.Time{}
	if w.downSince.IsZero() {
		w.downSince = started
	}
}

func StoppedWait(out io.Writer, opts core.Options, t core.Target, last core.Verdict, reply map[string]any) int {
	if errors.Is(core.CommandContext.Err(), context.Canceled) {
		return interruptedWait(out, opts, t, last.Job, reply)
	}
	return core.Output(out, TimeoutVerdict(last), &t, core.OutputView{Reply: reply, Now: time.Now().UnixMilli(), JSON: opts.JSON})
}

// timeoutVerdict keeps the last state seen (exit 3; NEEDS-OWNER 4; ERROR 2 when nothing was read). AGENT-OFFLINE keeps its own next: line, because
// waiting again cannot help a dead agent; a paused Mac keeps its reason; a job that has not appeared yet is reported as QUEUED.
func TimeoutVerdict(last core.Verdict) core.Verdict {
	v := core.Verdict{State: last.State, Detail: "timed out waiting for the check", Reason: "timeout", Job: last.Job, Code: 3}
	switch {
	case last.State == "AGENT-OFFLINE" || last.Paused != "":
		v.Detail, v.Reason = last.Detail+"; timed out waiting for the check", last.Reason
		v.Paused = last.Paused
	case last.State == "":
		// Nothing was ever read: a server error (exit 2), as the contract maps ERROR.
		return core.Verdict{State: "ERROR", Detail: "timed out before the CI Scope server answered", Reason: "server"}
	case last.State == "NEEDS-OWNER":
		// The exit code follows the state (4); next: says to wait again until the request id is recorded.
		v.Code = 0
	case last.State == "NOT-TRACKED":
		v.State, v.Detail, v.Job = "QUEUED", "timed out waiting for the job to appear", nil
	case last.State != "RUNNING":
		v.State = "QUEUED"
	}
	return v
}

func (w *waitTracker) pollBudget(deadline, now time.Time) time.Duration {
	budget := deadline.Sub(now)
	// A known NOT-TRACKED keeps its 90 s window even while the server fails.
	if w.lastVerdict.State == "NOT-TRACKED" {
		budget = core.MinDuration(budget, pushGrace-now.Sub(w.start))
	}
	if !w.downSince.IsZero() {
		budget = core.MinDuration(budget, serverGrace-now.Sub(w.downSince))
	}
	return budget
}

func (w *waitTracker) graceVerdict(now time.Time) (core.Verdict, bool) {
	if w.lastVerdict.State == "NOT-TRACKED" && now.Sub(w.start) >= pushGrace {
		return w.lastVerdict, true
	}
	if !w.downSince.IsZero() && now.Sub(w.downSince) >= serverGrace {
		return core.Verdict{State: "ERROR", Detail: "the CI Scope server did not answer after 60 seconds", Reason: "server"}, true
	}
	return core.Verdict{}, false
}

func interruptedWait(out io.Writer, opts core.Options, t core.Target, job, reply map[string]any) int {
	return core.Output(out, core.Verdict{State: "ERROR", Detail: "interrupted", Reason: "interrupted", Code: 130, Job: job}, &t, core.OutputView{Reply: reply, Now: time.Now().UnixMilli(), JSON: opts.JSON})
}

func (w *waitTracker) recoverAgent(v core.Verdict, now time.Time, ctx context.Context, restart func(context.Context)) {
	w.downSince = time.Time{}
	if v.State == "AGENT-OFFLINE" {
		if w.offlineSince.IsZero() {
			w.offlineSince = now
		}
		if !w.restarted && now.Sub(w.offlineSince) > 120*time.Second {
			w.restarted = true
			restart(ctx)
		}
	} else {
		w.offlineSince = time.Time{}
	}
}

func (w *waitTracker) observe(v core.Verdict, now time.Time, out io.Writer, opts core.Options) bool {
	w.lastVerdict = v
	w.downSince = time.Time{}
	done := core.FinalStates[v.State] || v.State == "ERROR" || v.State == "NEEDS-OWNER" && v.RequestID > 0 ||
		v.State == "NOT-TRACKED" && (v.Reason == "not-pushed" || now.Sub(w.start) >= pushGrace)
	if !done && !opts.JSON && v.State != "NOT-TRACKED" {
		w.progress(v, now, out)
	}
	return done
}

func (w *waitTracker) progress(v core.Verdict, now time.Time, out io.Writer) {
	activity := core.StringValue(v.Job["activity"])
	raw, err := json.Marshal(v.Job["progress"])
	if err != nil {
		return
	}
	progress := string(raw)
	if v.State != w.lastState || activity != w.lastActivity || progress != w.lastProgress || v.Paused != w.lastPause {
		var line bytes.Buffer
		PrintProgress(&line, v, now.UnixMilli(), now.Sub(w.start), w.counts)
		if line.String() != w.lastLine {
			_, _ = out.Write(line.Bytes())
			w.lastLine = line.String()
		}
		w.lastState, w.lastActivity, w.lastProgress, w.lastPause = v.State, activity, progress, v.Paused
	}
}

func PrintProgress(out io.Writer, v core.Verdict, now int64, elapsed time.Duration, first map[string]FirstCount) {
	parts := []string{"CI Scope: " + v.State + " — " + core.OneLine(core.Redact(v.Detail, core.ConfiguredSecrets()), 400)}
	if v.Job != nil && core.StringValue(v.Job["activity"]) != "" {
		parts = append(parts, core.OneLine(core.StringValue(v.Job["activity"]), 240))
	}
	for index, line := range core.CheckLines(v.Job, now) {
		line = strings.TrimSpace(line)
		items, _ := v.Job["progress"].([]any)
		if index < len(items) {
			if item, ok := items[index].(map[string]any); ok {
				id := core.StringValue(item["id"])
				if current, ok := item["current"].(float64); ok && id != "" {
					seen, exists := first[id]
					if !exists {
						first[id] = FirstCount{int64(current), elapsed}
						seen = first[id]
					}
					line += fmt.Sprintf(" (was %d, %s ago)", seen.value, core.Age(int64((elapsed-seen.elapsed)/time.Millisecond)))
				}
			}
		}
		parts = append(parts, core.Redact(line, core.ConfiguredSecrets()))
	}
	_ = elapsed
	_, _ = io.WriteString(out, strings.Join(parts, " | ")+"\n")
}
