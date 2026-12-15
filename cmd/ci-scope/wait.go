// Polls job state with bounded recovery and progress reporting.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const pollInterval = 3 * time.Second
const serverGrace = 60 * time.Second
const pushGrace = 90 * time.Second

type firstCount struct {
	value   int64
	elapsed time.Duration
}

func runWaitLoop(opts options, t target, api server, out io.Writer, secrets []string) int {
	return runWaitWith(opts, t, api, out, waitClock{now: time.Now, sleep: interruptibleSleep})
}

func interruptibleSleep(delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-commandContext.Done():
	}
}

func runWaitWith(opts options, t target, api server, out io.Writer, timing waitClock) int {
	clock, sleep := timing.now, timing.sleep
	pushed := isPushed(t)
	poller := waitPoller{
		clock: clock, target: t, pushed: pushed,
		jobs: func(budget time.Duration) (map[string]any, error) { return fetchJobs(api, t, budget) },
		requests: func(reply map[string]any, budget time.Duration) ([]any, error) {
			return requestRowsForFailure(reply, t, api, budget)
		},
	}
	var worker restartWorker
	restart := func(ctx context.Context) {
		worker.start(ctx, func(ctx context.Context) {
			bounded := api
			bounded.ctx = ctx
			var diagnostics bytes.Buffer
			_ = doctor(bounded, nil, options{command: "doctor", restartAgent: true}, &diagnostics, configuredSecrets())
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
	counts                                map[string]firstCount
	lastReply                             map[string]any
	lastVerdict                           verdict
	lastLine                              string
	boundaryProbe                         string
}

func waitLoop(opts options, t target, out io.Writer, services waitServices) int {
	clock := services.clock.now
	ctx, cancel := context.WithCancel(commandContext)
	defer cancel()
	tracker := waitTracker{start: clock(), counts: map[string]firstCount{}}
	if !opts.waitStarted.IsZero() {
		tracker.start = opts.waitStarted
	}
	deadline := tracker.start.Add(time.Duration(opts.timeout * float64(time.Second)))
	for clock().Before(deadline) {
		if ctx.Err() != nil {
			return finishWait(out, opts, t, &tracker, clock())
		}
		started := clock()
		budget := tracker.pollBudget(deadline, started)
		if v, done := tracker.graceVerdict(started); done {
			if tracker.boundaryProbe == v.state {
				return output(out, v, &t, outputView{reply: tracker.lastReply, now: started.UnixMilli(), json: opts.json})
			}
			tracker.boundaryProbe = v.state
			budget = minDuration(5*time.Second, deadline.Sub(started))
		}
		v, reply, err := services.poll(budget)
		now := clock()
		if ctx.Err() != nil {
			return finishWait(out, opts, t, &tracker, now)
		}
		if rejectedRequest(err) {
			return output(out, verdict{state: "ERROR", detail: err.Error(), reason: "auth"}, &t, outputView{reply: reply, now: now.UnixMilli(), json: opts.json})
		}
		if err != nil || boolValue(reply["unavailable"]) || v.state == "ERROR" && v.reason == "server" {
			if v, done := tracker.failedPoll(started, now); done {
				return output(out, v, &t, outputView{reply: tracker.lastReply, now: now.UnixMilli(), json: opts.json})
			}
		} else {
			tracker.lastReply = reply
			tracker.boundaryProbe = ""
			tracker.recoverAgent(v, now, ctx, services.restart)
			if tracker.observe(v, now, out, opts) {
				return output(out, v, &t, outputView{reply: reply, now: now.UnixMilli(), json: opts.json})
			}
		}
		delay := minDuration(pollInterval-clock().Sub(started), tracker.pollBudget(deadline, clock()))
		if delay > 0 {
			services.clock.sleep(delay)
		}
	}
	return finishWait(out, opts, t, &tracker, clock())
}

func finishWait(out io.Writer, opts options, t target, tracker *waitTracker, now time.Time) int {
	if errors.Is(commandContext.Err(), context.Canceled) {
		return interruptedWait(out, opts, t, tracker.lastVerdict.job, tracker.lastReply)
	}
	if v, done := tracker.graceVerdict(now); done {
		return output(out, v, &t, outputView{reply: tracker.lastReply, now: now.UnixMilli(), json: opts.json})
	}
	return stoppedWait(out, opts, t, tracker.lastVerdict, tracker.lastReply)
}

// failedPoll records a failed read. A failed final probe ends the wait with the window's verdict (never a second probe).
func (w *waitTracker) failedPoll(started, now time.Time) (verdict, bool) {
	if w.boundaryProbe != "" {
		v, _ := w.graceVerdict(now)
		return v, true
	}
	w.noteFailure(started)
	return verdict{}, false
}

func (w *waitTracker) noteFailure(started time.Time) {
	w.offlineSince = time.Time{}
	if w.downSince.IsZero() {
		w.downSince = started
	}
}

func stoppedWait(out io.Writer, opts options, t target, last verdict, reply map[string]any) int {
	if errors.Is(commandContext.Err(), context.Canceled) {
		return interruptedWait(out, opts, t, last.job, reply)
	}
	return output(out, timeoutVerdict(last), &t, outputView{reply: reply, now: time.Now().UnixMilli(), json: opts.json})
}

// timeoutVerdict keeps the last state seen (exit 3; NEEDS-OWNER 4; ERROR 2 when nothing was read). AGENT-OFFLINE keeps its own next: line, because
// waiting again cannot help a dead agent; a job that has not appeared yet is reported as QUEUED.
func timeoutVerdict(last verdict) verdict {
	v := verdict{state: last.state, detail: "timed out waiting for the check", reason: "timeout", job: last.job, code: 3}
	switch {
	case last.state == "AGENT-OFFLINE":
		v.detail, v.reason = last.detail+"; timed out waiting for the check", last.reason
	case last.state == "":
		// Nothing was ever read: a server error (exit 2), as the contract maps ERROR.
		return verdict{state: "ERROR", detail: "timed out before the CI Scope server answered", reason: "server"}
	case last.state == "NEEDS-OWNER":
		// The exit code follows the state (4); next: says to wait again until the request id is recorded.
		v.code = 0
	case last.state == "NOT-TRACKED":
		v.state, v.detail, v.job = "QUEUED", "timed out waiting for the job to appear", nil
	case last.state != "RUNNING":
		v.state = "QUEUED"
	}
	return v
}

func (w *waitTracker) pollBudget(deadline, now time.Time) time.Duration {
	budget := deadline.Sub(now)
	// A known NOT-TRACKED keeps its 90 s window even while the server fails.
	if w.lastVerdict.state == "NOT-TRACKED" {
		budget = minDuration(budget, pushGrace-now.Sub(w.start))
	}
	if !w.downSince.IsZero() {
		budget = minDuration(budget, serverGrace-now.Sub(w.downSince))
	}
	return budget
}

func (w *waitTracker) graceVerdict(now time.Time) (verdict, bool) {
	if w.lastVerdict.state == "NOT-TRACKED" && now.Sub(w.start) >= pushGrace {
		return w.lastVerdict, true
	}
	if !w.downSince.IsZero() && now.Sub(w.downSince) >= serverGrace {
		return verdict{state: "ERROR", detail: "the CI Scope server did not answer after 60 seconds", reason: "server"}, true
	}
	return verdict{}, false
}

func interruptedWait(out io.Writer, opts options, t target, job, reply map[string]any) int {
	return output(out, verdict{state: "ERROR", detail: "interrupted", reason: "interrupted", code: 130, job: job}, &t, outputView{reply: reply, now: time.Now().UnixMilli(), json: opts.json})
}

func (w *waitTracker) recoverAgent(v verdict, now time.Time, ctx context.Context, restart func(context.Context)) {
	w.downSince = time.Time{}
	if v.state == "AGENT-OFFLINE" {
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

func (w *waitTracker) observe(v verdict, now time.Time, out io.Writer, opts options) bool {
	w.lastVerdict = v
	w.downSince = time.Time{}
	done := finalStates[v.state] || v.state == "ERROR" || v.state == "NEEDS-OWNER" && v.requestID > 0 ||
		v.state == "NOT-TRACKED" && (v.reason == "not-pushed" || now.Sub(w.start) >= pushGrace)
	if !done && !opts.json && v.state != "NOT-TRACKED" {
		w.progress(v, now, out)
	}
	return done
}

func (w *waitTracker) progress(v verdict, now time.Time, out io.Writer) {
	activity := stringValue(v.job["activity"])
	raw, err := json.Marshal(v.job["progress"])
	if err != nil {
		return
	}
	progress := string(raw)
	if v.state != w.lastState || activity != w.lastActivity || progress != w.lastProgress {
		var line bytes.Buffer
		printProgress(&line, v, now.UnixMilli(), now.Sub(w.start), w.counts)
		if line.String() != w.lastLine {
			_, _ = out.Write(line.Bytes())
			w.lastLine = line.String()
		}
		w.lastState, w.lastActivity, w.lastProgress = v.state, activity, progress
	}
}

func printProgress(out io.Writer, v verdict, now int64, elapsed time.Duration, first map[string]firstCount) {
	parts := []string{"CI Scope: " + v.state + " — " + oneLine(redact(v.detail, configuredSecrets()), 400)}
	if v.job != nil && stringValue(v.job["activity"]) != "" {
		parts = append(parts, oneLine(stringValue(v.job["activity"]), 240))
	}
	for index, line := range checkLines(v.job, now) {
		line = strings.TrimSpace(line)
		items, _ := v.job["progress"].([]any)
		if index < len(items) {
			if item, ok := items[index].(map[string]any); ok {
				id := stringValue(item["id"])
				if current, ok := item["current"].(float64); ok && id != "" {
					seen, exists := first[id]
					if !exists {
						first[id] = firstCount{int64(current), elapsed}
						seen = first[id]
					}
					line += fmt.Sprintf(" (was %d, %s ago)", seen.value, age(int64((elapsed-seen.elapsed)/time.Millisecond)))
				}
			}
		}
		parts = append(parts, redact(line, configuredSecrets()))
	}
	_ = elapsed
	_, _ = io.WriteString(out, strings.Join(parts, " | ")+"\n")
}
func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
