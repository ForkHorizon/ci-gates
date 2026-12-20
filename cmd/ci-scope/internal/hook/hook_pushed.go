// ci-scope hook pushed: records a push of this session and, in Claude Code, waits to wake the agent with the verdict.
package hook

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

const waiterLimit = 55 * time.Minute
const waiterPoll = 3 * time.Second
const waiterPause = 5 * time.Second
const waiterServerDown = 5 * time.Minute

// runHookPushed records every push in the command. A command with pushes to several repositories gets a waiter
// for the last one only; the Stop hook covers the others.
func runHookPushed(client string, recordOnly bool, input hookInput, env hookEnv, errOut io.Writer) (code int) {
	defer func() { // a crash exits 2, which would wake the session with a stack trace
		if recover() != nil {
			code = 0
		}
	}()
	if !sessionIDPattern.MatchString(input.sessionID) || input.toolName != "" && input.toolName != "Bash" {
		return 0
	}
	var last *sessionTarget
	since := commandStart(input.sessionID, time.Now()) // real time: the HEAD reflog's clock
	dirs, branches, background := pushesIn(input.command, input.cwd)
	named := map[string][]string{} // the branches the pushes in each directory named
	for i, dir := range dirs {
		named[dir] = append(named[dir], branches[i]...)
	}
	dirs = lastDistinct(dirs, maxPushDirectories)
	background = background || input.background
	for _, dir := range dirs {
		if st, ok := pushTarget(dir, named[dir], since); ok {
			st.PushedAt, st.Background, st.BackgroundOutput = env.now().UnixMilli(), background, input.backgroundOutput
			if updateSession(input.sessionID, func(current []sessionTarget) []sessionTarget { return recordTarget(current, st) }) == nil {
				last = &st
			}
		}
	}
	if last == nil || recordOnly || !hookWakes(client) {
		return 0
	}
	return waitForVerdict(input.sessionID, *last, env, errOut, background)
}

// maxPushDirectories bounds the git work of one command; the waiter is for the last one anyway.
const maxPushDirectories = 16

// lastDistinct keeps each directory once, at its last push, and at most limit of them (the last ones).
func lastDistinct(dirs []string, limit int) []string {
	seen, kept := map[string]bool{}, []string{}
	for i := len(dirs) - 1; i >= 0 && len(kept) < limit; i-- {
		if !seen[dirs[i]] {
			seen[dirs[i]] = true
			kept = append(kept, dirs[i])
		}
	}
	slices.Reverse(kept)
	return kept
}

// pushTarget reads the repository root, origin and HEAD of dir, or a local branch the pushes named when HEAD's was
// not among them (the checkout may have moved off it since). Not a git repository, or no origin: no target.
func pushTarget(dir string, named []string, since time.Time) (sessionTarget, bool) {
	if dir == "" {
		return sessionTarget{}, false
	}
	root := core.CheckoutRoot(dir)
	if root == "" {
		return sessionTarget{}, false
	}
	origin, err := core.Git(root, "remote", "get-url", "origin")
	repository := core.RepositoryFromRemote(strings.TrimSpace(origin))
	head, headErr := core.Git(root, "rev-parse", "HEAD")
	head = strings.TrimSpace(head)
	if err != nil || repository == "" || headErr != nil || !core.HeadPattern.MatchString(head) {
		return sessionTarget{}, false
	}
	branch, _ := core.Git(root, "symbolic-ref", "--quiet", "HEAD")        // detached: "", one target for all detached pushes
	branch = strings.TrimPrefix(strings.TrimSpace(branch), "refs/heads/") // not --short: heads/x when a tag is x too
	if name, pushed := namedTarget(root, branch, named, since); pushed != "" {
		head, branch = pushed, name
	}
	return sessionTarget{RepositoryRoot: root, Repository: repository, Head: head, Branch: branch}, true
}

// recordTarget: a newer head replaces the branch's target (kept as Previous until the new head is known to be
// on the remote); the same head only moves pushedAt.
func recordTarget(current []sessionTarget, st sessionTarget) []sessionTarget {
	result := []sessionTarget{}
	for _, t := range current {
		if !sameTarget(t, st) {
			result = append(result, t)
			continue
		}
		if t.Head == st.Head {
			// BackgroundOutput stays the new push's own: another command's end says nothing of this push.
			st.Blocks, st.Shown, st.Background, st.Previous = t.Blocks, t.Shown, st.Background || t.Background, t.Previous
		} else {
			old := t // with its own previous ones: two failed pushes in a row must not lose the check before them
			st.Previous = &old
			trimPrevious(&st)
		}
	}
	return append(result, st)
}

// waitForVerdict waits like ci-scope wait, up to 55 minutes, and wakes the session (exit 2) with a verdict no one
// has shown yet. It exits 0 quietly when a newer push takes over, the commit is not pushed, no job appears in
// 90 s, or the server is unreachable for 5 minutes (the Stop hook still covers the target). A push sent to the
// background may still be running, so its "not on the remote" is left to the 90 s window.
func waitForVerdict(session string, st sessionTarget, env hookEnv, errOut io.Writer, background bool) int {
	lock := takeWaiterLock(session, st, env)
	if lock == nil {
		return 0
	}
	defer func() { _ = lock.Close() }()
	start := env.now()
	var downSince time.Time
	last := "" // the latest state the server gave
	for env.now().Sub(start) < waiterLimit {
		// Interrupted (the client cancelled the hook): stop instead of spinning on a cancelled context.
		next, ok := followTarget(session, st)
		// Its own time up too: sleeps and requests would then return at once, and the loop would spin.
		if core.CommandContext.Err() != nil || env.ended != nil && env.ended() || !ok {
			return 0
		}
		if next.Head != st.Head { // the Stop hook put back the check this head had replaced
			st, background = next, false
		}
		v, err := env.state(hookTarget(st), 5*time.Second)
		now := env.now()
		if err == nil {
			downSince, last = time.Time{}, v.State
		}
		switch {
		case err != nil:
			if downSince.IsZero() {
				downSince = now
			}
			if now.Sub(downSince) >= waiterServerDown {
				return 0
			}
		case v.State == "NOT-TRACKED":
			next, ok := afterNotTracked(session, st, env, now, background)
			if !ok {
				return 0
			}
			if next.Head != st.Head { // the head was not pushed: wait for the check it had replaced
				st, background = next, false
			}
		case isVerdict(v) && !waitForNewJob(session, st, v, now):
			return deliverVerdict(session, st, v, env, errOut)
		}
		env.sleep(waiterPoll)
	}
	if superseded(session, st) || last == "NOT-TRACKED" { // never a job: nothing is running
		return 0
	}
	return writeWake(errOut, "The CI Scope check for "+st.Head[:7]+" is still running; run "+hookWaitCommand(st))
}

// waitForNewJob: a job older than the latest push of the head (a gh pr create meanwhile moves it), shown or not,
// waits out the push's 90 s window: the waiter wakes once, so it must not spend that wake on an earlier pull
// request's verdict while a new job may still come (the Stop hook shows an unseen one at once).
func waitForNewJob(session string, st sessionTarget, v core.Verdict, now time.Time) bool {
	current, ok := currentTarget(session, st)
	return ok && olderThanPush(v, current, now)
}

// afterNotTracked is the target to keep waiting for after a NOT-TRACKED reply, or false to exit. A head not on the
// remote gives way to the target it replaced. Otherwise the target goes once no job appeared within 90 s of the
// latest push of its head (read after the poll, so a gh pr create meanwhile gives the job a new window). A
// background push may still be landing, and git without an answer in time is no answer: within the window both
// keep waiting.
func afterNotTracked(session string, st sessionTarget, env hookEnv, now time.Time, background bool) (sessionTarget, bool) {
	current, ok := currentTarget(session, st)
	if !ok { // gone during the poll: the Stop hook may have put back the check this head replaced
		return followTarget(session, st)
	}
	running, ended := backgroundPush(current, now)
	if running { // the client's background command is still pushing: the remote refs say nothing yet
		return st, true
	}
	expired := now.Sub(pushWindowStart(current, ended)) >= notTrackedGrace
	if !expired && background && ended.IsZero() {
		return st, true
	}
	pushed, known := env.pushed(current.RepositoryRoot, current.Head)
	switch {
	case known && !pushed:
		removed, prev, err := replaceTarget(session, current, true)
		if err == nil && !removed { // changed meanwhile: a stop may have put back the check it replaced
			return followTarget(session, st)
		}
		return prev, err == nil && prev.Head != ""
	case !expired || !known && current.Previous != nil:
		return st, true
	}
	removed, err := dropTarget(session, current)
	return st, !removed && err == nil
}

// deliverVerdict pauses 5 s (an agent running ci-scope wait writes its marker first), then shows the verdict
// unless a newer push took over or someone already showed it. Without a writable marker a final verdict is shown
// only by whoever removes the target, so the Stop hook cannot show it again; an owner request is left to wait.
func deliverVerdict(session string, st sessionTarget, v core.Verdict, env hookEnv, errOut io.Writer) int {
	env.sleep(waiterPause)
	if core.CommandContext.Err() != nil || superseded(session, st) {
		return 0
	}
	owner := v.State == "NEEDS-OWNER" || v.Reason == "owner-approved"
	if current, ok := currentTarget(session, st); owner && ok && shownOnTarget(v, current) {
		return 0
	}
	switch claimVerdict(v) {
	case alreadyShown:
		return 0
	case claimFailed:
		// An owner verdict keeps its target for the rerun: the Stop hook shows it once (target's shown).
		current, ok := currentTarget(session, st)
		if owner || !ok {
			return 0
		}
		if removed, err := dropTarget(session, current); !removed || err != nil {
			return 0
		}
	}
	if owner { // the rerun after the owner's decision gets a fresh block count, as when the Stop hook shows it
		resetBlocks(session, st)
	}
	return writeWake(errOut, statusText(v, st, env.now()))
}

func resetBlocks(session string, st sessionTarget) {
	if err := updateSession(session, func(current []sessionTarget) []sessionTarget {
		for i := range current {
			if sameTarget(current[i], st) && current[i].Head == st.Head {
				current[i].Blocks = 0
			}
		}
		return current
	}); err != nil {
		return // the target keeps its count; the bound still holds
	}
}

// takeWaiterLock allows one waiter per (session, repository, branch). A waiter for an older head sees the newer
// target and exits; one for the same head may be about to exit (its 90 s window ended), so the lock is retried for up to 30 s
// either way, and given up when a still-running waiter keeps it.
func takeWaiterLock(session string, st sessionTarget, env hookEnv) *os.File {
	path := filepath.Join(sessionsDir(), session+"-"+targetKey(st)+".wait")
	for try := 0; try < 30; try++ {
		f, err := lockFile(path, 0)
		if err == nil {
			if f.Truncate(0) == nil {
				if _, err := f.WriteAt([]byte(st.Head), 0); err == nil {
					return f
				}
			}
			_ = f.Close()
			return nil
		}
		if err != syscall.EWOULDBLOCK {
			return nil
		}
		if _, ok := followTarget(session, st); !ok {
			return nil
		}
		env.sleep(time.Second)
	}
	return nil
}
