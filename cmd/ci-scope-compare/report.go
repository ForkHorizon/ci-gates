// The report: summary.md, differences.jsonl and the exit code. It has no times, so the same run gives the same files.
package main

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
)

const (
	summaryFile     = "summary.md"
	differencesFile = "differences.jsonl"
)

type report struct {
	options  options
	self     []string // the command that starts this tool
	work     []planned
	units    []unit
	outcomes []outcome // of the units, in their order; not all are done when the tool was stopped
	entries  []entry
	injected bool // a rule of the stubs, which a run may never reach
}

// record is one line of differences.jsonl.
type record struct {
	Repository string `json:"repository"`
	Pull       int    `json:"pullRequest"`
	Commit     string `json:"commit"`
	Base       string `json:"base"`
	Mode       string `json:"mode"`
	difference
	Waiting   []string `json:"waitingForApproval,omitempty"` // entries that would explain it
	OldStderr string   `json:"oldStderr,omitempty"`          // when a side has no result
	NewStderr string   `json:"newStderr,omitempty"`
	Reproduce string   `json:"reproduce"`
}

// itself is the command that starts this program. `go run` deletes the program it built, so then it is `go run` again.
func itself(program string) []string {
	folder, err := os.Getwd()
	info, known := debug.ReadBuildInfo()
	if err != nil || !known || !strings.Contains(program, string(filepath.Separator)+"go-build") || strings.HasSuffix(program, ".test") {
		return []string{program}
	}
	return []string{"go", "-C", folder, "run", info.Path}
}

func (r report) file(name string) string { return filepath.Join(r.options.out, name) }

// begin takes away the report of an earlier run.
func (r report) begin() error {
	return errors.Join(removeAll(r.file(summaryFile)), os.WriteFile(r.file(differencesFile), nil, 0o600))
}

// append saves the differences of one comparison at once, so that nothing that ends this tool loses them.
func (r report) append(at int) error {
	file, err := os.OpenFile(r.file(differencesFile), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(r.lines(at))
	return errors.Join(err, file.Close())
}

// lines are the unexplained differences of one comparison.
func (r report) lines(at int) string {
	var lines strings.Builder
	u, got := r.units[at], r.outcomes[at]
	for _, one := range got.found {
		if one.explained {
			continue
		}
		line := record{
			Repository: u.repo.slug, Pull: u.pull, Commit: u.head, Base: u.base, Mode: u.mode.name,
			difference: one.difference, Waiting: one.by, Reproduce: r.options.reproduce(r.self, u),
		}
		if one.Field == fieldExit || one.Field == fieldResult {
			line.OldStderr, line.NewStderr = got.stderr[0], got.stderr[1]
		}
		lines.WriteString(compact(line) + "\n")
	}
	return lines.String()
}

// write writes both files, the differences now in the order of the units.
func (r report) write(stdout io.Writer) (int, error) {
	unexplained, failed, done, missed := 0, 0, 0, 0
	var lines strings.Builder
	for at, got := range r.outcomes {
		if got.done {
			done++
		}
		if got.err != "" {
			failed++
		}
		if r.missed(at) {
			missed++
		}
		found := r.lines(at)
		unexplained += strings.Count(found, "\n")
		lines.WriteString(found)
	}
	verdict := fmt.Sprintf("%d runs compared, %d unexplained differences, %d errors", done-failed-missed, unexplained, failed)
	if done < len(r.units) {
		verdict = fmt.Sprintf("PARTIAL, only %d of %d runs finished: %s", done, len(r.units), verdict)
	}
	if hits := r.hits(); hits != "" {
		verdict += "; " + hits
	}
	if missing := r.missing(); missing != "" {
		verdict += "; " + missing
	}
	if err := errors.Join(replace(r.file(differencesFile), lines.String()), replace(r.file(summaryFile), r.summary(verdict))); err != nil {
		return 2, err
	}
	_, _ = fmt.Fprintf(stdout, "%s: %s\n", verdict, r.file(summaryFile))
	switch {
	case len(r.units) == 0:
		return 2, errors.New("nothing was compared")
	case done > 0 && missed == done:
		return 2, errors.New("no run reached the injected rule")
	case unexplained+failed > 0:
		return 1, nil
	}
	return 0, nil
}

// missing says how much of what was asked for is not compared, and why.
func (r report) missing() string {
	commits, pulls := 0, map[string]bool{}
	reasons := map[string]int{}
	for _, one := range r.work {
		for _, left := range one.left {
			commits += 1 + left.more
			pulls[fmt.Sprint(one.name, left.pull)] = true
			reasons[left.reason] += 1 + left.more
		}
	}
	if commits == 0 {
		return ""
	}
	texts := make([]string, 0, len(reasons))
	for _, reason := range slices.Sorted(maps.Keys(reasons)) {
		texts = append(texts, fmt.Sprintf("%s: %d", reason, reasons[reason]))
	}
	return fmt.Sprintf("%d commits of %d pull requests NOT compared (%s)", commits, len(pulls), strings.Join(texts, "; "))
}

func (r report) summary(verdict string) string {
	var text strings.Builder
	put := func(format string, args ...any) { _, _ = fmt.Fprintf(&text, format+"\n", args...) }
	put("# Old and new run path side by side\n")
	put("%s.", verdict)
	if r.options.inject != "" {
		put("\nInjected: `%s`.", r.options.inject)
	}
	put("\n## Repositories\n")
	put("| Repository | Pull requests | Commits | Runs | Not compared |")
	put("|---|---|---|---|---|")
	for _, one := range r.work {
		reason := one.reason
		if reason == "" && len(one.left) > 0 {
			reason = fmt.Sprintf("%d commits, listed below", one.missing())
		} else if reason != "" {
			reason = fmt.Sprintf("all %d commits: %s", one.missing(), reason)
		}
		put("| %s | %d | %d | %d | %s |", one.name, one.pulls, one.commits, len(one.units), reason)
	}
	put("\n## Checks\n")
	put("Every cell counts runs: same / explained / unexplained / errors. `%s` is what belongs to no single check.\n", wholeRun)
	r.checks(put)
	r.explanations(put)
	r.details(put)
	return text.String()
}

func (r report) checks(put func(string, ...any)) {
	cells, order := r.tally()
	var shown []string
	for _, name := range modeNames() {
		if slices.ContainsFunc(r.units, func(u unit) bool { return u.mode.name == name }) {
			shown = append(shown, name)
		}
	}
	put("| Check | %s |", strings.Join(shown, " | "))
	put("|---|%s", strings.Repeat("---|", len(shown)))
	slices.Sort(order)
	for _, check := range order {
		row := make([]string, 0, len(shown))
		for _, name := range shown {
			if got := cells[cell{check, name}]; got != nil {
				row = append(row, fmt.Sprintf("%d / %d / %d / %d", got.same, got.explained, got.unexplained, got.errors))
			} else {
				row = append(row, "–")
			}
		}
		put("| %s | %s |", inTable(check), strings.Join(row, " | "))
	}
}

// explanations lists the entries that matched, and what each still waits for.
func (r report) explanations(put func(string, ...any)) {
	used := map[string]int{}
	for _, got := range r.outcomes {
		for _, one := range got.found {
			for _, id := range one.by {
				used[id]++
			}
		}
	}
	put("\n## Explained differences that were met\n")
	if len(used) == 0 {
		put("None.")
		return
	}
	put("| Entry | Task | Differences | Approved by the owner |")
	put("|---|---|---|---|")
	for _, one := range r.entries {
		if used[one.ID] == 0 {
			continue
		}
		approved := "no: counted as unexplained"
		if one.Approved != nil {
			approved = *one.Approved
		}
		put("| %s | %s | %d | %s |", inTable(one.ID), inTable(one.Task), used[one.ID], approved)
	}
}

func (r report) unexplained(put func(string, ...any)) {
	fieldsOf := map[string]int{}
	for _, got := range r.outcomes {
		for _, one := range got.found {
			if !one.explained {
				fieldsOf[fmt.Sprintf("| %s | %s |", inTable(one.Check), one.Field)]++
			}
		}
	}
	if len(fieldsOf) > 0 {
		put("\n## Unexplained differences\n")
		put("Each one is a line of `differences.jsonl`, with the command that reproduces it.\n")
		put("| Check | Field | Differences |\n|---|---|---|")
		for _, row := range slices.Sorted(maps.Keys(fieldsOf)) {
			put("%s %d |", row, fieldsOf[row])
		}
	}
}

func (r report) details(put func(string, ...any)) {
	r.unexplained(put)
	var failed, behind []string
	for at, got := range r.outcomes {
		if got.err != "" {
			failed = append(failed, fmt.Sprintf("- %s: %s", r.units[at], got.err))
		}
		if got.behind != "" {
			behind = append(behind, fmt.Sprintf("- %s: %s", r.units[at], got.behind))
		}
	}
	var missed []string
	for at, u := range r.units {
		if r.missed(at) {
			missed = append(missed, "- "+u.String())
		}
	}
	if len(missed) > 0 {
		put("\n## Runs that did not reach the injected rule\n\n%s", strings.Join(missed, "\n"))
	}
	if len(failed) > 0 {
		put("\n## Errors\n\n%s", strings.Join(failed, "\n"))
	}
	if len(behind) > 0 {
		put("\n## Left behind by the stop\n\n%s", strings.Join(behind, "\n"))
	}
	var left []string
	for _, one := range r.work {
		for _, commit := range one.left {
			if one.reason == "" { // else the table says it of them all
				left = append(left, commit.line(one.name))
			}
		}
	}
	if len(left) > 0 {
		put("\n## Commits not compared\n\n%s", strings.Join(left, "\n"))
	}
}

func inTable(text string) string {
	return strings.NewReplacer("|", `\|`, "\n", " ").Replace(text)
}
