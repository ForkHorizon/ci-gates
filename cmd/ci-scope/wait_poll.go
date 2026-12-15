// Coordinates the jobs and owner-request reads for a wait poll.
package main

import "time"

type waitPoller struct {
	clock    func() time.Time
	target   target
	pushed   *bool
	jobs     func(time.Duration) (map[string]any, error)
	requests func(map[string]any, time.Duration) ([]any, error)
}

func (p waitPoller) poll(budget time.Duration) (verdict, map[string]any, error) {
	started := p.clock()
	reply, err := p.jobs(minDuration(5*time.Second, budget))
	if err != nil {
		return verdict{}, nil, err
	}
	now := p.clock().UnixMilli()
	requests, err := p.requests(reply, minDuration(5*time.Second, budget-p.clock().Sub(started)))
	if err != nil {
		return verdict{}, reply, err
	}
	return classify(reply, p.target, now, p.pushed, requests), reply, nil
}
