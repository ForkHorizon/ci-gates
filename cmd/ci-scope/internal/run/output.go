// The output of every command of a pull request run, kept in a file on this Mac: a check that passed says nothing of the
// tests it ran. It is raw output of the project's code and may hold a secret, so it goes nowhere else: not into the
// result, not to stderr, not into an "@@activity" event.
package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/timings"
)

const maxKept = 20 // files of a repository

var (
	keptName = regexp.MustCompile(`^[0-9]{13}-[0-9A-Za-z-]{1,12}\.log$`)
	notInRef = regexp.MustCompile(`[^0-9A-Za-z]`)
)

// outputs collects the commands of checks that run at the same time.
type outputs struct {
	mu    sync.Mutex
	ended map[string][]command.Outcome // of a check, in their order
}

func (o *outputs) add(check string, ended command.Outcome) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.ended == nil {
		o.ended = map[string][]command.Outcome{}
	}
	o.ended[check] = append(o.ended[check], ended)
}

// text has the commands in the order of the results, whichever ended first.
func (o *outputs) text(results []result.Result) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	var text strings.Builder
	for _, item := range results {
		at := 0
		for _, ended := range o.ended[item.ID] {
			place, again := ended.Again, " rerun"
			if place == 0 {
				at++
				place, again = at, ""
			}
			_, _ = fmt.Fprintf(&text, "== %s:%d%s exit %d\n%s", item.ID, place, again, ended.Code, ended.Output)
			if ended.Output != "" && !strings.HasSuffix(ended.Output, "\n") {
				text.WriteByte('\n')
			}
		}
	}
	return text.String()
}

// kept is the file of one run.
type kept struct {
	repository, head string
	started          time.Time
	text             string
}

// write writes ${XDG_CACHE_HOME:-~/.cache}/ci-scope/output/<repoKey>/<start, epoch ms>-<first 12 of head>.log and deletes
// the oldest files of the repository.
func (k kept) write() error {
	cache, err := timings.CacheFolder()
	if err != nil {
		return err
	}
	folder := filepath.Join(cache, "output", timings.RepoKey(k.repository))
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	head := notInRef.ReplaceAllString(result.Head(k.head, 12), "-") // it may be a branch: no path comes from it
	name := fmt.Sprintf("%013d-%s.log", k.started.UnixMilli(), head)
	if err := timings.Replace(filepath.Join(folder, name), []byte(k.text)); err != nil {
		return err
	}
	return forget(folder)
}

// forget deletes all but the newest files. Only a file whose name is one of ours goes.
func forget(folder string) error {
	entries, err := os.ReadDir(folder) // sorted by name, so by time
	if err != nil {
		return err
	}
	var ours []string
	for _, entry := range entries {
		if entry.Type().IsRegular() && keptName.MatchString(entry.Name()) {
			ours = append(ours, entry.Name())
		}
	}
	for _, name := range ours[:max(0, len(ours)-maxKept)] {
		if err := os.Remove(filepath.Join(folder, name)); err != nil && !errors.Is(err, os.ErrNotExist) { // another run was faster
			return err
		}
	}
	return nil
}
