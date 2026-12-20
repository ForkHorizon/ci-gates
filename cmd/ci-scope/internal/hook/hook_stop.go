// ci-scope hook stop: keeps an agent from ending its turn while a check it started is unfinished or unread.
package hook

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

// The Stop hook's 3 s: 2.5 s to judge the targets (server and git), then at most stopLockWait for the file.
const stopBudget = 2500 * time.Millisecond
const stopLockWait = 200 * time.Millisecond

// Claude Code lets 8 Stop blocks in a row through and overrides the 9th (CLAUDE_CODE_STOP_HOOK_BLOCK_CAP, reset by
// a tool call): after 7, the 8th stop is still free to show a verdict, or the hook's note with the wait command.
const maxStopBlocks = 7
const notTrackedGrace = 90 * time.Second

// stopResult is what one target asks of this stop. A message with needsApply is shown only when this stop's
// update of the session file did what the result asks: counted a block, removed the target, or recorded shown.
type stopResult struct {
	message, note       string
	counted, drop, keep bool
	restore             bool        // with drop: the head is not on the remote, so the target it replaced comes back
	previous            *stopResult // with restore: the replaced target judged in this stop
	resetBlocks         bool
	needsApply          bool
	shown               string // a verdict shown without a marker (none could be written): recorded on the target
}

// runHookStop never traps an agent: any error, timeout or unknown state lets the turn end without output.
func runHookStop(input hookInput, env hookEnv, out io.Writer) (code int) {
	defer func() { // a crash exits 2, which the client reads as "block": end the turn instead
		if recover() != nil {
			code = 0
		}
	}()
	targets := readSession(input.sessionID)
	if len(targets) == 0 {
		return 0
	}
	deadline := env.now().Add(stopBudget)
	results := make([]stopResult, len(targets))
	var group sync.WaitGroup
	for i, st := range targets {
		group.Add(1)
		go func() {
			defer group.Done()
			defer func() {
				if recover() != nil {
					results[i] = stopResult{keep: true}
				}
			}()
			results[i] = judgeStopTarget(st, env, deadline)
		}()
	}
	group.Wait()
	applied := make([]bool, len(results))
	if updateSessionWithin(input.sessionID, stopLockWait, func(current []sessionTarget) []sessionTarget {
		kept, done := applyStopResults(current, targets, results)
		applied = done
		return kept
	}) != nil {
		applied = make([]bool, len(results))
	}
	return writeStopOutput(out, results, applied)
}

func judgeStopTarget(st sessionTarget, env hookEnv, deadline time.Time) stopResult {
	v, err := env.state(hookTarget(st), deadline.Sub(env.now()))
	if err != nil || env.now().After(deadline) {
		return stopResult{keep: true}
	}
	switch {
	case v.State == "NOT-TRACKED":
		return notTrackedStop(st, env, deadline)
	case v.State == "QUEUED" || v.State == "RUNNING" || v.State == "AGENT-OFFLINE" || v.State == "NEEDS-OWNER" && v.RequestID == 0:
		return boundedBlock(st, stillRunningMessage(st))
	case v.State == "NEEDS-OWNER" || v.Reason == "owner-approved":
		// Kept: the check reruns after the approval, and the next stop must see that run with a fresh block count,
		// whoever showed this verdict (the agent's own wait, the waiter or this hook).
		if shownOnTarget(v, st) {
			return stopResult{keep: true, resetBlocks: true}
		}
		switch claimVerdict(v) {
		case claimed:
			return stopResult{message: statusText(v, st, env.now()), keep: true, resetBlocks: true}
		case claimFailed:
			// No marker: the target remembers it, so a kept target does not show it at every stop.
			if name, ok := core.ShownMarkerName(v, hookReviewKey); ok {
				return stopResult{message: statusText(v, st, env.now()), keep: true, resetBlocks: true, needsApply: true, shown: name}
			}
		}
		return stopResult{keep: true, resetBlocks: true}
	case core.FinalStates[v.State]:
		switch claimVerdict(v) {
		case claimed: // shown now; a job older than the push keeps the target for a second pull request's job
			older := olderThanPush(v, st, env.now())
			return stopResult{message: statusText(v, st, env.now()), drop: !older, keep: older}
		case claimFailed:
			// No marker can be written: whoever removes the target shows it (this stop or the waiter).
			return stopResult{message: statusText(v, st, env.now()), drop: true, needsApply: true}
		}
		older := olderThanPush(v, st, env.now()) // shown before (by the waiter or a stop): kept quietly for the window
		return stopResult{drop: !older, keep: older}
	}
	return stopResult{keep: true}
}

// notTrackedStop: no job yet. Within 90 s of a push that is on the remote (or may still be landing) it blocks;
// a head not on the remote goes, and the target it replaced comes back and is judged in this same stop.
func notTrackedStop(st sessionTarget, env hookEnv, deadline time.Time) stopResult {
	running, ended := backgroundPush(st, env.now())
	if running { // the client starts a new turn when its background push ends, and the waiter wakes the session
		return stopResult{keep: true}
	}
	expired := env.now().Sub(pushWindowStart(st, ended)) >= notTrackedGrace
	if expired && st.Previous == nil {
		return stopResult{drop: true}
	}
	// The push may still be running: the 90 s window decides, not the remote refs. A client background command
	// that has ended has finished its push, so the remote refs decide.
	if !expired && st.Background && ended.IsZero() {
		return boundedBlock(st, notRegisteredMessage(st))
	}
	pushed, known := env.pushed(st.RepositoryRoot, st.Head)
	switch {
	case !known || env.now().After(deadline):
		return stopResult{keep: true}
	case pushed && expired:
		return stopResult{drop: true}
	case pushed:
		return boundedBlock(st, notRegisteredMessage(st))
	}
	r := stopResult{drop: true, restore: true}
	if st.Previous != nil {
		p := judgeStopTarget(*st.Previous, env, deadline)
		r.previous, r.message, r.note, r.needsApply = &p, p.message, p.note, p.needsApply
	}
	return r
}

// boundedBlock blocks for an unfinished target at most maxStopBlocks times; then only a note, and the target
// is kept so its final verdict is still claimed at a later stop.
func boundedBlock(st sessionTarget, message string) stopResult {
	if st.Blocks >= maxStopBlocks {
		return stopResult{keep: true, note: fmt.Sprintf("CI Scope: the check for %s is still unfinished after %d reminders; check it later with %s", st.Head[:7], maxStopBlocks, hookWaitCommand(st))}
	}
	return stopResult{message: message, counted: true, keep: true, needsApply: true}
}

// applyStopResults updates the targets read at the start in the current file, keeping targets added meanwhile,
// and reports for each result whether its effect was applied.
func applyStopResults(current, judged []sessionTarget, results []stopResult) ([]sessionTarget, []bool) {
	kept, applied, found := []sessionTarget{}, make([]bool, len(results)), make([]bool, len(results))
	for _, t := range current {
		for i, j := range judged {
			if !sameTarget(t, j) || t.Head != j.Head {
				continue
			}
			r := results[i]
			found[i] = true
			if r.drop && t.PushedAt == j.PushedAt {
				// With restore the message is the replaced target's: applied only if its effect was saved.
				back, effect := restoredTarget(t.Previous, r)
				applied[i] = back == nil || effect == nil || applyEffects(back, *effect)
				if back != nil {
					kept = append(kept, *back)
				}
				t.Head = ""
				break
			}
			applied[i] = applyEffects(&t, r) || applied[i]
		}
		if t.Head != "" {
			kept = append(kept, t)
		}
	}
	applyToRestoredMeanwhile(kept, judged, results, found, applied)
	return kept, applied
}

// applyToRestoredMeanwhile: a judged target the waiter removed meanwhile, putting back the one it replaced, still
// gets this stop's result for that one (the same head and push time), so its block is counted and shown.
func applyToRestoredMeanwhile(kept, judged []sessionTarget, results []stopResult, found, applied []bool) {
	for i, r := range results {
		if found[i] || !r.drop || !r.restore {
			continue
		}
		back, effect := restoredTarget(judged[i].Previous, r)
		for k := range kept {
			if back != nil && effect != nil && sameTarget(kept[k], *back) && kept[k].Head == back.Head && kept[k].PushedAt == back.PushedAt {
				applied[i] = applyEffects(&kept[k], *effect)
			}
		}
	}
}

// restoredTarget, for a dropped target whose result restores, walks the replaced targets this stop judged: one
// not on the remote either gives way to the one before it, one shown and done goes. It returns the target to put
// back (nil: none) and this stop's result for it (nil: not judged).
func restoredTarget(prev *sessionTarget, dropped stopResult) (*sessionTarget, *stopResult) {
	if !dropped.restore {
		return nil, nil
	}
	judged := dropped.previous
	for prev != nil && judged != nil && judged.drop {
		if !judged.restore {
			return nil, nil
		}
		prev, judged = prev.Previous, judged.previous
	}
	if prev == nil {
		return nil, nil
	}
	return prev, judged
}

// applyEffects saves what a kept target's result asks for and says whether it changed anything.
func applyEffects(t *sessionTarget, r stopResult) bool {
	changed := false
	if r.resetBlocks {
		t.Blocks = 0
	}
	if r.shown != "" && t.Shown != r.shown {
		t.Shown, changed = r.shown, true
	}
	if r.counted {
		t.Blocks, changed = t.Blocks+1, true
	}
	return changed
}

// writeStopOutput blocks with every message; one that needs its effect saved is shown only when it was, or the
// block bound and the one-time showing would not hold.
func writeStopOutput(out io.Writer, results []stopResult, applied []bool) int {
	messages, notes := []string{}, []string{}
	for i, r := range results {
		if r.message != "" && (applied[i] || !r.needsApply) && !slices.Contains(messages, strings.TrimRight(r.message, "\n")) {
			messages = append(messages, strings.TrimRight(r.message, "\n"))
		}
		if r.note != "" {
			notes = append(notes, r.note)
		}
	}
	if len(messages) > 0 {
		writeStopBlock(out, strings.Join(messages, "\n\n"))
	} else if len(notes) > 0 {
		writeStopNote(out, strings.Join(notes, "\n"))
	}
	return 0
}
