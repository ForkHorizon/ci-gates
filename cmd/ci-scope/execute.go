// Coordinates status and control requests.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/action"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/doctor"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/wait"
)

func execute(opts core.Options, out, errOut io.Writer) int {
	if opts.Command == "doctor" && opts.Root == "" && opts.Repository == "" && opts.Head == "" {
		return doctor.RunDoctor(opts, out, errOut)
	}
	settings, secrets, err := core.LoadSettings()
	defer core.RememberSecrets(secrets)()
	if err != nil {
		return core.SetupError(opts, out, err, secrets)
	}
	if (opts.Command == "rerun" || opts.Command == "cancel") && !core.PrintableToken.MatchString(settings.AgentToken) {
		return core.SetupError(opts, out, fmt.Errorf("this device has no agent token (agentToken in ~/.config/ci-scope/device.json)"), secrets)
	}
	t, err := core.ResolveTarget(opts)
	if err != nil {
		if opts.Command == "wait" && errors.Is(core.CommandContext.Err(), context.Canceled) {
			return wait.StoppedWait(out, opts, optionTarget(opts), core.Verdict{}, nil)
		}
		if opts.Command == "wait" && core.CommandContext.Err() != nil {
			err = fmt.Errorf("the wait timed out while reading the checkout")
		}
		return core.SetupError(opts, out, err, secrets)
	}
	api := core.Server{Base: settings.URL, Read: settings.ReadToken, Ctx: core.CommandContext}
	if opts.Command == "wait" {
		return runWait(opts, t, api, out, secrets)
	}
	if opts.Command == "doctor" {
		return doctor.RunDoctorForTarget(opts, t, api, out, secrets)
	}
	if opts.Command == "rerun" || opts.Command == "cancel" {
		return action.RunAction(opts, t, api, settings.AgentToken, out)
	}
	return runStatus(opts, t, api, out, secrets)
}

func optionTarget(opts core.Options) core.Target {
	t := core.Target{Root: opts.Root, Repository: opts.Repository, Head: opts.Head}
	if opts.Root != "" {
		t.Flags = append(t.Flags, "--root", opts.Root)
	}
	if opts.Repository != "" {
		t.Flags = append(t.Flags, "--repository", opts.Repository)
	}
	if opts.Head != "" {
		t.Flags = append(t.Flags, "--head", opts.Head)
	}
	return t
}

func runWait(opts core.Options, t core.Target, api core.Server, out io.Writer, secrets []string) int {
	return wait.RunWaitLoop(opts, t, api, out, secrets)
}

// runStatus prints the state of the check once.
func runStatus(opts core.Options, t core.Target, api core.Server, out io.Writer, secrets []string) int {
	now := time.Now().UnixMilli()
	reply, err := core.FetchJobs(api, t, 5*time.Second)
	if err != nil {
		reason := "server"
		if core.RejectedRequest(err) {
			reason = "auth"
		}
		return core.Output(out, core.Verdict{State: "ERROR", Detail: core.Redact(err.Error(), secrets), Reason: reason}, &t, core.OutputView{Now: now, JSON: opts.JSON})
	}
	pushed := core.IsPushed(t)
	requests, err := core.RequestRowsForFailure(reply, t, api, 5*time.Second)
	if err != nil {
		reason := "server"
		if core.RejectedRequest(err) {
			reason = "auth"
		}
		return core.Output(out, core.Verdict{State: "ERROR", Detail: err.Error(), Reason: reason}, &t, core.OutputView{Reply: reply, Now: now, JSON: opts.JSON})
	}
	v := core.Classify(reply, core.Target{Repository: t.Repository, Head: t.Head}, now, pushed, requests)
	return core.Output(out, v, &t, core.OutputView{Reply: reply, Now: now, JSON: opts.JSON})
}
