// The order of a run: the server and the project are asked at once, then the fixed items, then the checks as order.go has them.
package run

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/checkspec"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/machine"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/schedule"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/server"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/timings"
)

const (
	protectedFiles    = "protected-files"
	protectedPatterns = "protectedFiles" // in the server config
)

// report is what a run found.
type report struct {
	results       []result.Result
	configVersion int // of the server config they were produced with
	repository    string
	outputs       *outputs // of every command
	mac           *machine.Log
}

func (p program) run(ctx context.Context, client *server.Client, opts Options) (report, error) {
	known, project, err := p.ask(ctx, client, opts)
	if err != nil {
		return report{}, err
	}
	version, err := configVersion(known.Config)
	if err != nil {
		return report{}, err
	}
	ended := &outputs{}
	input := inputOf(ctx, opts, known, project)
	input.OpenRequest = func(ctx context.Context, edits []gate.TestEdit, reason string) (int64, error) {
		return client.OpenTestRequest(ctx, project.repository, edits, reason)
	}
	found := report{configVersion: version, repository: project.repository, outputs: ended}
	if p.reading != nil {
		found.mac = p.reading(ctx)
	}
	found.results, err = p.check(ctx, opts, input, project, found)
	return found, err
}

// ask puts the requests to the server and the questions to git at the same time. The server's error is the one
// reported: in a git hook it decides whether the commit goes through.
func (p program) ask(ctx context.Context, client *server.Client, opts Options) (known server.Run, project checkout, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var knownErr error
	var repository string
	var asking sync.WaitGroup
	asking.Go(func() {
		if repository, knownErr = repositoryOf(ctx, opts); knownErr == nil {
			known, knownErr = client.FetchRun(ctx, repository, opts.ConfigVersion)
		}
		if knownErr != nil {
			cancel() // the answers of git are not needed any more
		}
	})
	if opts.StartOnStdin && !goAhead(p.stdin) { // before it the checkout may be half done: nothing may read it
		cancel()
		asking.Wait()
		return known, project, errors.New("stopped before the checkout was ready")
	}
	project, err = look(ctx, opts)
	asking.Wait()
	project.repository = repository
	if knownErr != nil {
		err = knownErr
	}
	return known, project, err
}

// goAhead waits, with no limit, for the line "go". The end of the input or any other line is a no.
func goAhead(stdin io.Reader) bool {
	line, err := bufio.NewReader(stdin).ReadSlice('\n')
	return err == nil && string(line) == "go\n"
}

func configVersion(config map[string]any) (int, error) {
	for _, field := range []string{protectedPatterns, "version"} { // a config without them is no config
		if _, sent := config[field]; !sent {
			return 0, errors.New("'" + field + "'")
		}
	}
	number, _ := config["version"].(json.Number)
	version, err := strconv.Atoi(number.String())
	if err != nil {
		return 0, errors.New("the project config has a wrong value for version")
	}
	return version, nil
}

// inputOf is what every gate of the run is told.
func inputOf(ctx context.Context, opts Options, known server.Run, project checkout) gate.Input {
	input := gate.Input{
		Root: project.root, Files: project.files,
		Base: project.base, Head: project.head, Mode: gate.Worktree, Event: opts.Event, Hook: opts.Hook,
		Config: known.Config, Baseline: known.Baseline, Approved: known.Approved, ApprovedTests: known.ApprovedTests,
	}
	if opts.Event == gate.PullRequest {
		input.Mode = gate.Committed
	}
	input.Project = gitfiles.NewProject(ctx, project.root, project.files,
		gitfiles.Changes{Committed: input.Mode == gate.Committed, Base: project.base, Head: project.head})
	return input
}

// check runs the fixed items, then every check of the tier, whose commands and readings it adds to found.
func (p program) check(ctx context.Context, opts Options, input gate.Input, project checkout, found report) ([]result.Result, error) {
	runner := schedule.Runner{
		Gates: p.gates, Input: input, Hold: p.hold, Timings: p.timings,
		Totals: p.totals, Repository: project.repository, Ended: found.outputs.add, Machine: found.mac,
	}
	// Before any command starts: the project's tests could put a protected file back while it is read.
	started := p.timings.Now()
	protected, err := p.protected(ctx, input)
	if err != nil {
		return nil, err
	}
	p.timings.Add(timings.Check, protected.ID, protected.Status, started, p.timings.Now())
	started = p.timings.Now()
	legacy, err := legacyGates(project.root)
	if err != nil {
		return nil, err
	}
	for _, item := range legacy {
		p.timings.Add(timings.Check, item.ID, item.Status, started, p.timings.Now())
	}
	fixed := append([]result.Result{protected}, legacy...)
	for _, item := range fixed {
		if item.Status == result.Failed {
			found.mac.Failed(ctx, item.ID)
		}
	}

	folder, remove, err := command.TempFolder("ci-scope-config-")
	if err != nil {
		return nil, err
	}
	defer remove()
	checks, err := p.prepare(ctx, opts, input.Config, project, folder)
	if err != nil {
		return nil, err
	}
	runner.Clean = cleaner(ctx, opts, project)
	runner.Plan = func(ctx context.Context) ([]schedule.Check, error) {
		return p.prepare(ctx, opts, input.Config, project, folder)
	}
	p.announce(fixed, checks)
	runner.Scripts, runner.Activity = filepath.Join(p.copy, "scripts"), p.activity
	return append(fixed, runner.Start(ctx, checks)...), nil
}

// protected runs the gate of the protected files. When it panics there is no run: as a failed check it would not stop a
// commit, because a hook leaves protected files to the owner.
func (p program) protected(ctx context.Context, input gate.Input) (found result.Result, err error) {
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("the gate %s crashed: %v", protectedFiles, failure)
		}
	}()
	input.Activity = func(map[string]any) {} // the plan, which names the checks, is not sent yet
	return p.gates.Run(ctx, protectedFiles, input, nil), nil
}

// prepare makes the commands of every check of the tier before the first one starts: they depend on what is on the disk,
// which the project's tests may change.
func (p program) prepare(ctx context.Context, opts Options, config map[string]any, project checkout, folder string) ([]schedule.Check, error) {
	if _, err := os.Stat(filepath.Join(p.copy, "scripts")); err != nil || !filepath.IsAbs(p.copy) {
		return nil, fmt.Errorf("the gates copy is missing: %s", p.copy)
	}
	specs, err := checkspec.Build(config, folder)
	if err != nil {
		return nil, err
	}
	target := checkspec.Target{Root: project.root, Gates: p.copy, Base: project.base, Head: project.head, Event: opts.Event, Files: project.files}
	var checks []schedule.Check
	for _, spec := range specs {
		if spec.Full && opts.Tier != "push" {
			continue
		}
		check := schedule.Check{Spec: spec}
		if !p.gates.Has(spec.ID) {
			if check.Commands, err = checkspec.Commands(ctx, spec, target); err != nil {
				return nil, err
			}
		}
		checks = append(checks, check)
	}
	inOrder(checks)
	return checks, nil
}

// announce tells a listener every check of the run, in the order of the results, and how the fixed items ended.
func (p program) announce(fixed []result.Result, checks []schedule.Check) {
	plan := make([]string, 0, len(fixed)+len(checks))
	for _, item := range fixed {
		plan = append(plan, item.ID)
	}
	for _, check := range checks {
		plan = append(plan, check.Spec.ID)
	}
	command.Emit(p.activity, map[string][]string{"plan": plan})
	for _, item := range fixed {
		command.Emit(p.activity, command.Event{Check: item.ID, State: item.Status})
	}
}
