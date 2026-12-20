// The one place the hooks read a target's state, and the services and wording they share.
package hook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

// hookEnv holds what the hooks touch outside the process, so tests can replace the clock and the server.
type hookEnv struct {
	now    func() time.Time
	sleep  func(time.Duration)
	state  func(t core.Target, budget time.Duration) (core.Verdict, error)
	pushed func(root, head string) (pushed, known bool)
	ended  func() bool // the hook's own time is up (nil: never)
}

// hookReviewKey is the review part of the shown marker: "0" until the review exists (task 16 replaces it).
const hookReviewKey = "0"

// hookState maps the server's reply for t, as status does; task 16 replaces it with "job state plus review".
// One attempt per request (never a retrying fetch), within budget; a second request only for a failed job.
func hookState(api core.Server, t core.Target, budget time.Duration) (core.Verdict, error) {
	started := time.Now()
	reply, err := core.FetchJobs(api, t, budget)
	if err != nil {
		return core.Verdict{}, err
	}
	if core.BoolValue(reply["unavailable"]) {
		return core.Verdict{}, errors.New("the CI Scope server cannot read its job queue")
	}
	requests, err := core.RequestRowsForFailure(reply, t, api, budget-time.Since(started))
	if err != nil {
		return core.Verdict{}, err
	}
	v := core.Classify(reply, core.Target{Repository: t.Repository, Head: t.Head}, time.Now().UnixMilli(), nil, requests)
	if v.State == "ERROR" {
		return v, errors.New(v.Detail)
	}
	return v, nil
}

// liveHookEnv reads the device settings only when a state is first needed, so a session without targets
// never touches the settings or the network.
func liveHookEnv(ctx context.Context) hookEnv {
	var once sync.Once
	var api core.Server
	var setupErr error
	return hookEnv{
		now:   time.Now,
		sleep: func(d time.Duration) { sleepContext(ctx, d) },
		state: func(t core.Target, budget time.Duration) (core.Verdict, error) {
			once.Do(func() {
				var s core.Settings
				s, _, setupErr = core.LoadSettings()
				api = core.Server{Base: s.URL, Read: s.ReadToken, Ctx: ctx}
			})
			if setupErr != nil {
				return core.Verdict{}, setupErr
			}
			return hookState(api, t, budget)
		},
		pushed: func(root, head string) (bool, bool) { return headOnRemote(ctx, root, head) },
		ended:  func() bool { return ctx.Err() != nil },
	}
}

func sleepContext(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

// headOnRemote: git branch -r --contains, if every remote fetches every branch. A single-branch or shallow clone keeps
// no tracking ref for a pushed new branch, so there it says "pushed": the 90 s window decides instead. known is
// false when git ran out of time: that is no answer, not "not pushed".
func headOnRemote(ctx context.Context, root, head string) (pushed, known bool) {
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := core.GitContext(bounded, root, "branch", "-r", "--contains", head)
	if bounded.Err() != nil {
		return false, false
	}
	if err != nil || strings.TrimSpace(out) != "" { // git fails: the checkout or the commit is gone
		return err == nil, true
	}
	every, known := core.FetchesEveryBranch(bounded, root)
	return !every, known
}

// hookTarget is the command target of a session target: every command named in a hook message repeats
// --root, --repository and --head, because the session's directory is often not the repository.
func hookTarget(st sessionTarget) core.Target {
	return core.Target{Root: st.RepositoryRoot, Repository: st.Repository, Head: st.Head,
		Flags: []string{"--root", st.RepositoryRoot, "--repository", st.Repository, "--head", st.Head}}
}

func hookWaitCommand(st sessionTarget) string {
	return hookTarget(st).Command("wait") + " " + core.BashWaitNote
}

func stillRunningMessage(st sessionTarget) string {
	return fmt.Sprintf("The CI Scope check for %s is still running. Run %s and act on its result. Do not ask the user to watch it.", st.Head[:7], hookWaitCommand(st))
}

func notRegisteredMessage(st sessionTarget) string {
	return fmt.Sprintf("The CI Scope check for %s is not registered yet. Run %s.", st.Head[:7], hookWaitCommand(st))
}

// statusText is what ci-scope status would print for v, with every command naming the target's flags.
func statusText(v core.Verdict, st sessionTarget, now time.Time) string {
	var text bytes.Buffer
	t := hookTarget(st)
	core.Output(&text, v, &t, core.OutputView{Now: now.UnixMilli()})
	return text.String()
}

// claimResult says whether this hook may show a verdict.
type claimResult int

const (
	claimed      claimResult = iota // this hook created the marker: show it
	alreadyShown                    // the marker exists: the agent read it (wait, status) or another hook showed it
	claimFailed                     // the marker could not be written (no space, permissions): nobody can have it
)

// claimVerdict decides which hook shows a verdict: the exclusive create of its marker.
func claimVerdict(v core.Verdict) claimResult {
	name, ok := core.ShownMarkerName(v, hookReviewKey)
	if !ok {
		return claimFailed
	}
	dir := core.ShownDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return claimFailed
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if os.IsExist(err) {
		return alreadyShown
	}
	if err != nil || f.Close() != nil {
		return claimFailed
	}
	return claimed
}

// olderThanPush: the job was created before the push was recorded, which is within its 90 s window. It may be the
// push's own (the hook records the push when the whole command ends) or an earlier push's: a second pull request
// from the same commit then brings a new job, so a shown verdict of such a job keeps the target for the window.
// The window counts from the hook, also for a background push: its own job may predate the hook ("git push &&
// make test" moved to the background after the push landed), and that verdict must not wait for the command.
func olderThanPush(v core.Verdict, st sessionTarget, now time.Time) bool {
	created := core.IntValue(v.Job["createdAt"])
	return created > 0 && created < st.PushedAt && now.Sub(time.UnixMilli(st.PushedAt)) < notTrackedGrace
}

// shownOnTarget: the target recorded this verdict as shown while no marker could be written.
func shownOnTarget(v core.Verdict, st sessionTarget) bool {
	name, ok := core.ShownMarkerName(v, hookReviewKey)
	return ok && st.Shown == name
}

// isVerdict tells the states a hook shows once: final states, and NEEDS-OWNER once the request id is known.
func isVerdict(v core.Verdict) bool {
	return core.FinalStates[v.State] || v.State == "NEEDS-OWNER" && v.RequestID > 0
}
