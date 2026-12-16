// Coordinates status and control requests.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func execute(opts options, out, errOut io.Writer) int {
	if opts.command == "doctor" && opts.root == "" && opts.repository == "" && opts.head == "" {
		return runDoctor(opts, out, errOut)
	}
	settings, secrets, err := loadSettings()
	defer rememberSecrets(secrets)()
	if err != nil {
		return setupError(opts, out, err, secrets)
	}
	if (opts.command == "rerun" || opts.command == "cancel") && !printableToken.MatchString(settings.agentToken) {
		return setupError(opts, out, fmt.Errorf("this device has no agent token (agentToken in ~/.config/ci-scope/device.json)"), secrets)
	}
	t, err := resolveTarget(opts)
	if err != nil {
		if opts.command == "wait" && errors.Is(commandContext.Err(), context.Canceled) {
			return stoppedWait(out, opts, optionTarget(opts), verdict{}, nil)
		}
		if opts.command == "wait" && commandContext.Err() != nil {
			err = fmt.Errorf("the wait timed out while reading the checkout")
		}
		return setupError(opts, out, err, secrets)
	}
	api := server{base: settings.url, read: settings.readToken, ctx: commandContext}
	if opts.command == "wait" {
		return runWait(opts, t, api, out, secrets)
	}
	if opts.command == "doctor" {
		return runDoctorForTarget(opts, t, api, out, secrets)
	}
	if opts.command == "rerun" || opts.command == "cancel" {
		return runAction(opts, t, api, settings.agentToken, out)
	}
	return runStatus(opts, t, api, out, secrets)
}

func setupError(opts options, out io.Writer, err error, secrets []string) int {
	// Text mode ends with a next: line too, as every ci-scope reply does.
	return output(out, verdict{state: "ERROR", detail: redact(err.Error(), secrets)}, nil, outputView{json: opts.json})
}

func fetchJobs(api server, t target, timeout time.Duration) (map[string]any, error) {
	q := url.Values{"repository": {t.repository}, "head": {t.head}}
	return api.fetch("/api/ci/v2/local-gates/jobs?"+strings.ReplaceAll(q.Encode(), "%2F", "/"), timeout)
}
func fetchRequestStatus(api server, repository, head string, timeout time.Duration) ([]any, error) {
	q := url.Values{"repository": {repository}, "head": {head}}
	reply, err := api.fetch("/api/ci/v2/changes/status?"+strings.ReplaceAll(q.Encode(), "%2F", "/"), timeout)
	if err != nil {
		return nil, err
	}
	requests, ok := reply["requests"].([]any)
	if !ok {
		return nil, fmt.Errorf("the server sent an invalid owner request reply")
	}
	return requests, nil
}
func requestRowsForFailure(reply map[string]any, t target, api server, timeout time.Duration) ([]any, error) {
	job := currentJob(matchingJobs(reply, t))
	if job != nil && job["status"] == "failed" {
		report, _ := job["report"].(map[string]any)
		if !boolValue(report["environment"]) {
			return fetchRequestStatus(api, stringValue(job["repository"]), t.head, timeout)
		}
	}
	return nil, nil
}
func isPushed(t target) *bool {
	if t.root == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(commandContext, 5*time.Second)
	defer cancel()
	out, err := gitContext(ctx, t.root, "branch", "-r", "--contains", t.head)
	if err != nil {
		return nil
	}
	// The hooks' rule too (headOnRemote): in a single-branch clone a push leaves no tracking ref to find.
	pushed := strings.TrimSpace(out) != ""
	if !pushed {
		every, known := fetchesEveryBranch(ctx, t.root)
		if !known {
			return nil
		}
		pushed = !every
	}
	return &pushed
}

func optionTarget(opts options) target {
	t := target{root: opts.root, repository: opts.repository, head: opts.head}
	if opts.root != "" {
		t.flags = append(t.flags, "--root", opts.root)
	}
	if opts.repository != "" {
		t.flags = append(t.flags, "--repository", opts.repository)
	}
	if opts.head != "" {
		t.flags = append(t.flags, "--head", opts.head)
	}
	return t
}

func rejectedRequest(err error) bool { var r rejectedError; return errors.As(err, &r) }
func homeDir() string                { h, _ := os.UserHomeDir(); return filepath.Clean(h) }

func runWait(opts options, t target, api server, out io.Writer, secrets []string) int {
	return runWaitLoop(opts, t, api, out, secrets)
}

// runStatus prints the state of the check once.
func runStatus(opts options, t target, api server, out io.Writer, secrets []string) int {
	now := time.Now().UnixMilli()
	reply, err := fetchJobs(api, t, 5*time.Second)
	if err != nil {
		reason := "server"
		if rejectedRequest(err) {
			reason = "auth"
		}
		return output(out, verdict{state: "ERROR", detail: redact(err.Error(), secrets), reason: reason}, &t, outputView{now: now, json: opts.json})
	}
	pushed := isPushed(t)
	requests, err := requestRowsForFailure(reply, t, api, 5*time.Second)
	if err != nil {
		reason := "server"
		if rejectedRequest(err) {
			reason = "auth"
		}
		return output(out, verdict{state: "ERROR", detail: err.Error(), reason: reason}, &t, outputView{reply: reply, now: now, json: opts.json})
	}
	v := classify(reply, target{repository: t.repository, head: t.head}, now, pushed, requests)
	return output(out, v, &t, outputView{reply: reply, now: now, json: opts.json})
}
