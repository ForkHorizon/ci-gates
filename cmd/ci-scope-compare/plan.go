// What is compared: the repositories, their pull requests and commits, and the modes of a run.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/comparekit"
)

// planned is the work of one repository, or why there is none.
type planned struct {
	name           string
	reason         string // not compared at all
	pulls, commits int
	left           []uncompared
	units          []unit
}

// uncompared is a commit that was asked for and cannot be compared; "" when the history does not even name it.
type uncompared struct {
	pull         int
	head, reason string
	more         int // commits that the history does not name
}

func plan(ctx context.Context, o options) ([]planned, error) {
	files, err := filepath.Glob(filepath.Join(o.history, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, file := range files {
		names = append(names, strings.TrimSuffix(filepath.Base(file), ".jsonl"))
	}
	for _, name := range o.repos {
		if !slices.Contains(names, name) {
			return nil, fmt.Errorf("no history of %s in %s", name, o.history)
		}
	}
	slices.Sort(names)
	var all []planned
	for _, name := range names {
		if len(o.repos) > 0 && !slices.Contains(o.repos, name) {
			continue
		}
		found, err := planRepository(ctx, o, name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		all = append(all, found)
	}
	return all, ctx.Err()
}

func planRepository(ctx context.Context, o options, name string) (planned, error) {
	work := planned{name: name}
	pulls, err := readHistory(filepath.Join(o.history, name+".jsonl"))
	if err != nil {
		return work, err
	}
	folder := filepath.Join(o.fixtures, name)
	if _, err := os.Stat(folder); errors.Is(err, fs.ErrNotExist) {
		work.none(o, pulls, "no fixtures: not connected or not recorded")
		return work, nil
	}
	known, err := loadFixture(folder)
	if err != nil {
		return work, err
	}
	repo := &repository{name: name, clone: &clone{path: filepath.Join(o.clones, name)}, known: known}
	if _, err := os.Stat(repo.clone.path); errors.Is(err, fs.ErrNotExist) {
		work.none(o, pulls, "no clone")
		return work, nil
	}
	top, err := repo.clone.ask(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return work, err
	}
	if real, err := filepath.EvalSymlinks(repo.clone.path); err != nil || !strings.HasPrefix(top, real) {
		return work, errors.New("the clone is not a repository of its own") // git would use one above it
	}
	remote, err := repo.clone.ask(ctx, "remote", "get-url", "origin")
	if err != nil {
		return work, err
	}
	if repo.slug = comparekit.Repository(remote); repo.slug == "" {
		return work, errors.New("the clone's origin names no owner/name, which a hook needs")
	}
	return work, work.fill(ctx, o, repo, pulls)
}

// unnamed is how many of the commits that are asked for the history only counts.
func unnamed(one pull, o options) int {
	if o.commits != "all" || o.commit != "" {
		return 0
	}
	return max(0, one.Commits.Total-len(one.Commits.Nodes))
}

// none leaves out the whole repository.
func (p *planned) none(o options, pulls []pull, reason string) {
	p.reason = reason
	for _, one := range pulls {
		if o.pull != 0 && one.Number != o.pull {
			continue
		}
		if cut := unnamed(one, o); cut > 0 && (o.limit == 0 || len(p.left) < o.limit) {
			p.left = append(p.left, uncompared{pull: one.Number, reason: reason, more: cut - 1})
		}
		for _, head := range heads(one, o) {
			if o.limit == 0 || len(p.left) < o.limit {
				p.left = append(p.left, uncompared{pull: one.Number, head: head, reason: reason})
			}
		}
	}
}

// fill adds the commits of the pull requests, in the order of the history, up to the limit.
func (p *planned) fill(ctx context.Context, o options, repo *repository, pulls []pull) error {
	for _, one := range pulls {
		if o.pull != 0 && one.Number != o.pull {
			continue
		}
		if len(one.Commits.Nodes) == 0 {
			p.left = append(p.left, uncompared{pull: one.Number, reason: "the history names no commit"})
			continue
		}
		if cut := unnamed(one, o); cut > 0 && (o.limit == 0 || p.commits < o.limit) {
			p.left = append(p.left, uncompared{pull: one.Number, reason: "the history does not name the commit", more: cut - 1})
		}
		tip, unknown := "", ""
		before := p.commits
		for _, head := range heads(one, o) {
			if o.limit > 0 && p.commits == o.limit {
				break
			}
			if tip == "" && unknown == "" {
				tip, unknown = tipOf(ctx, repo.clone, one)
			}
			known, base, reason, err := prepare(ctx, o, repo, tip, head)
			if reason == "" && tip == "" {
				reason = unknown
			}
			if err != nil {
				return err
			}
			if reason != "" {
				p.left = append(p.left, uncompared{pull: one.Number, head: head, reason: reason})
				continue
			}
			p.commits++
			for _, m := range modes {
				if len(o.modes) == 0 || slices.Contains(o.modes, m.name) {
					p.units = append(p.units, unit{repo: repo, pull: one.Number, head: head, base: base, mode: m, known: known})
				}
			}
		}
		if p.commits > before {
			p.pulls++
		}
	}
	return ctx.Err()
}

// prepare finds the base of a head and the fixture for it, or the reason why it cannot be compared.
func prepare(ctx context.Context, o options, repo *repository, tip, head string) (known fixture, base, reason string, err error) {
	if !fullCommit.MatchString(head) || repo.clone.commit(ctx, head) == "" {
		return known, "", "the clone does not have this commit", ctx.Err()
	}
	if tip == "" {
		return known, "", "", ctx.Err()
	}
	if base, err = repo.clone.ask(ctx, "merge-base", head, tip); err != nil || base == head {
		return known, "", "the base branch has this commit", ctx.Err()
	}
	known = repo.known
	if change := variants[o.inject]; change != nil {
		applies, err := false, error(nil)
		if known, applies, err = change(ctx, repo, base, head); err != nil {
			return known, "", "", err
		}
		if !applies {
			return known, "", "nothing in it for --inject " + o.inject, nil
		}
	}
	return known, base, "", nil
}
