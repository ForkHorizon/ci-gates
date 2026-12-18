// Coordinates the jobs and owner-request reads for a wait poll.
package main

import (
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

type waitPoller struct {
	clock    func() time.Time
	target   core.Target
	pushed   *bool
	jobs     func(time.Duration) (map[string]any, error)
	requests func(map[string]any, time.Duration) ([]any, error)
}

func (p waitPoller) poll(budget time.Duration) (core.Verdict, map[string]any, error) {
	started := p.clock()
	reply, err := p.jobs(core.MinDuration(5*time.Second, budget))
	if err != nil {
		return core.Verdict{}, nil, err
	}
	now := p.clock().UnixMilli()
	requests, err := p.requests(reply, core.MinDuration(5*time.Second, budget-p.clock().Sub(started)))
	if err != nil {
		return core.Verdict{}, reply, err
	}
	return core.Classify(reply, p.target, now, p.pushed, requests), reply, nil
}
