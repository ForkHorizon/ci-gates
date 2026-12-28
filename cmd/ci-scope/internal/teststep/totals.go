// The test count a run had last time on this machine: the total of the live count for runners that announce none. A
// check's step is remembered by repository, lane and name (so editing its command keeps the count), a bare command by
// its text and folder. The file and its keys are Python's: both find what the other saved.
package teststep

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/timings"
)

// Totals are the remembered counts, in ${XDG_CACHE_HOME:-~/.cache}/ci-scope/test-totals.json. A nil one knows nothing and
// keeps nothing. Checks that run at the same time share one.
type Totals struct {
	mu  sync.Mutex
	err error
}

// Err is why a count was not saved, nil when all were. It only costs the "/total" part of the next live count.
func (t *Totals) Err() error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.err
}

func totalsFile() (string, error) {
	cache, err := timings.CacheFolder()
	return filepath.Join(cache, "test-totals.json"), err
}

// StepKey is the key of a check's step.
func StepKey(repository, lane, name string) string {
	return "step\x00" + pythonList(strings.ToLower(repository), lane, name)
}

// CommandKey is the key of a bare command in a folder.
func CommandKey(argv []string, folder string) (string, error) {
	resolved, err := filepath.Abs(folder)
	if err == nil {
		resolved, err = filepath.EvalSymlinks(resolved)
	}
	return resolved + "\x00" + pythonList(argv...), err
}

// Count is the remembered count of a key, 0 included; nil when there is none.
func (t *Totals) Count(key string) *int {
	if t == nil {
		return nil
	}
	path, err := totalsFile()
	if err != nil {
		return nil
	}
	totals, _ := readTotals(path) // allow-no-ignored-error: a file that cannot be read knows no total
	return countOf(totals[key])
}

func countOf(value json.RawMessage) *int {
	count, err := strconv.Atoi(string(value))
	if err != nil || count < 0 {
		return nil
	}
	return &count
}

// Remember saves the count of a key.
func (t *Totals) Remember(key string, count int) {
	if t == nil {
		return
	}
	if err := remember(key, count); err != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.err = err
	}
}

func remember(key string, count int) error {
	path, err := totalsFile()
	if err != nil {
		return err
	}
	if totals, err := readTotals(path); err == nil { // the usual case needs no lock
		if known := countOf(totals[key]); known != nil && *known == count {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	lock, err := timings.Lock(path)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	totals, err := readTotals(path)
	if err != nil { // its totals are still there: do not replace them
		return err
	}
	totals[key] = json.RawMessage(strconv.Itoa(count))
	text, err := json.Marshal(totals)
	if err != nil {
		return err
	}
	return timings.Replace(path, text)
}

// readTotals starts anew when the file is not there or is no JSON object.
func readTotals(path string) (map[string]json.RawMessage, error) {
	text, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var totals map[string]json.RawMessage
	if json.Unmarshal(text, &totals) != nil || totals == nil {
		totals = map[string]json.RawMessage{}
	}
	return totals, nil
}

// pythonList is Python's json.dumps of a list of texts: ", " between them, and only ASCII.
func pythonList(texts ...string) string {
	quoted := make([]string, 0, len(texts))
	for _, text := range texts {
		quoted = append(quoted, pythonQuote(text))
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func pythonQuote(text string) string {
	const named = "\"\"\\\\\nn\rr\tt\ff\bb" // a character, then what stands for it behind a backslash
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range text {
		at := strings.IndexRune(named, r)
		switch {
		case at >= 0 && at%2 == 0:
			out.WriteByte('\\')
			out.WriteByte(named[at+1])
		case ' ' <= r && r <= '~':
			out.WriteRune(r)
		case r > 0xffff:
			r -= 0x10000
			_, _ = fmt.Fprintf(&out, `\u%04x\u%04x`, 0xd800+r>>10, 0xdc00+r&0x3ff)
		default:
			_, _ = fmt.Fprintf(&out, `\u%04x`, r)
		}
	}
	out.WriteByte('"')
	return out.String()
}
