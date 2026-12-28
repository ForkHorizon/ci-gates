// The entries of one run: what was measured, when it started and how long it took.
package timings

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	version = 1
	maxName = 64 // characters the server accepts
)

// The series of a run. An entry of request, command and listing has its own states, one of check has the result's.
const (
	Request = "request"
	Check   = "check"
	Command = "command"
	Listing = "listing" // of the tests of a command, before it runs
	run     = "run"
)

// The states of a request and of the run itself.
const (
	OK    = "ok"
	Error = "error"
)

// Entry is one measured thing. Its name may hold a check id, never a path, a test name, a command or its output.
type Entry struct {
	Series     string   `json:"series"`
	Name       string   `json:"name"`
	Status     string   `json:"status,omitempty"`
	StartMs    int64    `json:"startMs"` // from the start of the run
	DurationMs int64    `json:"durationMs"`
	Value      *float64 `json:"value,omitempty"`
}

// Recorder collects the entries of a run from many goroutines. A nil one records nothing.
type Recorder struct {
	clock   func() time.Time // monotonic, as time.Now is
	started time.Time
	mu      sync.Mutex
	entries []Entry
}

// New starts the clock of a run.
func New(clock func() time.Time) *Recorder { return &Recorder{clock: clock, started: clock()} }

// Started is when the run started.
func (r *Recorder) Started() time.Time { return r.started }

// Now is the time to give to Add.
func (r *Recorder) Now() time.Time {
	if r == nil {
		return time.Time{}
	}
	return r.clock()
}

// Add records what ran from started to ended.
func (r *Recorder) Add(series, name, status string, started, ended time.Time) {
	if r == nil {
		return
	}
	entry := Entry{Series: series, Name: validName(name), Status: status,
		StartMs: max(0, started.Sub(r.started).Milliseconds()), DurationMs: max(0, ended.Sub(started).Milliseconds())}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, entry)
}

// Finish gives the entries of the run up to now: the run itself, then the others by their start.
func (r *Recorder) Finish() []Entry {
	entries := []Entry{{Series: run, Name: "total", Status: OK, DurationMs: r.Now().Sub(r.started).Milliseconds()}}
	r.mu.Lock()
	others := slices.Clone(r.entries)
	r.mu.Unlock()
	slices.SortFunc(others, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(a.StartMs, b.StartMs), cmp.Compare(a.Series, b.Series), cmp.Compare(a.Name, b.Name))
	})
	if first := slices.IndexFunc(others, func(e Entry) bool { return e.Series == Check }); first >= 0 {
		entries = append(entries, Entry{Series: run, Name: "first-check", Status: OK, DurationMs: others[first].StartMs})
	}
	return append(entries, others...)
}

// JSON is the value of "timings" in the JSON line of a run.
func JSON(entries []Entry) (string, error) {
	text, err := json.Marshal(struct {
		V       int     `json:"v"`
		Entries []Entry `json:"entries"`
	}{version, entries})
	return string(text), err
}

// validName makes a name the server accepts, ^[a-z0-9][a-z0-9._:-]{0,63}$: it drops all timings of a run for one bad name.
func validName(name string) string {
	const signs = "._:-"
	name = strings.TrimLeft(strings.Map(func(r rune) rune {
		if 'a' <= r && r <= 'z' || '0' <= r && r <= '9' || strings.ContainsRune(signs, r) {
			return r
		}
		return '-'
	}, strings.ToLower(name)), signs)
	return cmp.Or(name[:min(len(name), maxName)], "unnamed")
}
