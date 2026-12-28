// Live progress for the CI Scope agent: what each command is doing, as one JSON event per stderr line. The gates' own
// `::ci-scope-progress:: {json}` markers and the progress of compilers are read from the output while it runs.
package command

import (
	"cmp"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

const (
	marker    = "::ci-scope-progress::"
	maxMarker = 4096          // bytes: a longer line is no progress line
	maxCount  = 1_000_000_000 // anything may print a marker; the server takes safe integers only
)

// Event is one "@@activity" line. Current and Total are nil when the command reports none.
type Event struct {
	Check   string `json:"check"`
	State   string `json:"state"`
	Step    string `json:"step,omitempty"`
	Current *int   `json:"current,omitempty"`
	Total   *int   `json:"total,omitempty"`
	Approx  bool   `json:"approx,omitempty"` // part of Total is remembered from an earlier run
	Detail  string `json:"detail,omitempty"`
}

// Listener is where the events of this process go: stderr while the agent listens (CI_SCOPE_ACTIVITY=1), else nil, so
// people and git hooks never see them.
func Listener() io.Writer {
	if os.Getenv("CI_SCOPE_ACTIVITY") != "1" {
		return nil
	}
	return listener()
}

// listener is stderr under another number: Go ends a process that writes to a closed stderr, and its commands would
// run on with nobody to stop them.
var listener = sync.OnceValue(func() io.Writer {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	copied, err := syscall.Dup(syscall.Stderr)
	if err != nil {
		return nil
	}
	syscall.CloseOnExec(copied)
	return os.NewFile(uintptr(copied), "stderr")
})

// GateEvent is what a gate inside this process reports. Like a marker it counts only with a step, and only its step, detail
// and valid counts are used; both texts are redacted, as anybody who watches the check can read them.
func GateEvent(check string, reported map[string]any) *Event {
	step, reports := reported["step"].(string)
	if !reports {
		return nil
	}
	detail, _ := reported["detail"].(string)
	number := func(name string) *int {
		value, _ := json.Marshal(reported[name]) // allow-no-ignored-error: what JSON does not have is no count
		return count(value)
	}
	return &Event{
		Check: check, State: "running", Step: redact(step), Detail: redact(detail),
		Current: number("current"), Total: number("total"),
	}
}

// Emit sends an event, an Event or another JSON object, in one write, so events of parallel checks never mix. A nil writer
// gets nothing.
func Emit(to io.Writer, event any) {
	if to == nil {
		return
	}
	text, err := json.Marshal(event)
	if err != nil {
		return
	}
	_, _ = to.Write([]byte("@@activity " + string(text) + "\n"))
}

// relay sends the events of one command, all with the id of its check.
type relay struct {
	spec  Spec
	label string
	place string // "cargo clippy 2/3" when the check has several commands: that stays the step

	newest *Event // not sent yet
}

func newRelay(spec Spec, label string) *relay {
	r := &relay{spec: spec, label: label}
	if spec.Total > 1 {
		r.place = label + " " + strconv.Itoa(spec.Index) + "/" + strconv.Itoa(spec.Total)
	}
	return r
}

// Announce tells which command starts now, as Run does for a spec that is not Announced.
func Announce(spec Spec) {
	spec.Announced = false
	newRelay(spec, Label(spec.Argv)).start()
}

// Send sends an event of a command's check as Run sends that of its line hook.
func Send(spec Spec, event Event) { newRelay(spec, "").emit(event) }

// start tells which command starts now. Its place is part of the text, so the bar counts only what the command reports.
func (r *relay) start() {
	if !r.spec.Announced {
		r.emit(Event{Step: cmp.Or(r.place, r.label)})
	}
}

func (r *relay) emit(event Event) {
	event.Check, event.State = r.spec.Check, "running"
	event.Step, event.Detail = redact(event.Step), redact(event.Detail)
	Emit(r.spec.Activity, event)
}

func (r *relay) line(text string) {
	var event *Event
	if r.spec.Line != nil {
		event = r.spec.Line(text)
	}
	if r.spec.Activity == nil {
		return
	}
	if event == nil {
		if event = progress(text); event == nil {
			return
		}
		if r.place != "" {
			event.Step, event.Detail = r.place, joined(event.Step, event.Detail)
		}
	}
	newest := *event // the hook may use its event again
	r.newest = &newest
}

// wanted says whether anybody wants the lines.
func (r *relay) wanted() bool { return r.spec.Line != nil || r.spec.Activity != nil }

// send sends the newest event since the last look: the screen cannot show more of a burst.
func (r *relay) send() {
	if r.newest != nil {
		r.emit(*r.newest)
	}
	r.newest = nil
}

// tick sends what the hook found outside the output.
func (r *relay) tick() {
	if r.spec.Tick == nil || r.spec.Activity == nil {
		return
	}
	if event := r.spec.Tick(); event != nil {
		r.emit(*event)
	}
}

func joined(step, detail string) string {
	if step == "" || detail == "" {
		return step + detail
	}
	return step + " · " + detail
}

// progress is the event of a line that reports progress, else nil.
func progress(line string) *Event {
	if event := Marker(line); event != nil {
		return event
	}
	return Compiling(line)
}

// Marker is the event of a gate's own marker line, else nil.
func Marker(line string) *Event {
	if len(line) > maxMarker {
		return nil
	}
	return parseMarker(line)
}

// Compiling is the event of a line in which a compiler reports progress, else nil.
func Compiling(line string) *Event {
	if len(line) > maxMarker {
		return nil
	}
	return building(line)
}

// parseMarker reads a gate's own marker. Only its step, detail and counts are used, and only when they are valid.
func parseMarker(line string) *Event {
	data, found := strings.CutPrefix(result.Strip(line), marker)
	if !found {
		return nil
	}
	data = strings.NewReplacer("%0A", "\n", "%0D", "\r", "%25", "%").Replace(data)
	var payload map[string]json.RawMessage
	var step *string
	if json.Unmarshal([]byte(data), &payload) != nil || json.Unmarshal(payload["step"], &step) != nil || step == nil {
		return nil
	}
	event := &Event{Step: *step, Current: count(payload["current"]), Total: count(payload["total"])}
	if json.Unmarshal(payload["detail"], &event.Detail) != nil { // none, or not a text
		event.Detail = ""
	}
	return event
}

func count(value json.RawMessage) *int {
	number, err := strconv.Atoi(string(value)) // JSON's 1.0, 1e3, "1" and true are not counts
	if err != nil || number < 0 || number > maxCount {
		return nil
	}
	return &number
}

// python gives a pattern Python's \s, and Python's \b behind a word: Go's know only ASCII.
func python(pattern string) *regexp.Regexp {
	return regexp.MustCompile(strings.NewReplacer(`[^\s`, `[^`+result.Spaces, `\s`, `[`+result.Spaces+`]`, `\S`, `[^`+result.Spaces+`]`,
		`\b`, `(?:[^`+result.Word+`]|$)`).Replace(pattern))
}

// compilers is how compilers report progress, so a build is not a blank row: the last group is the detail, two groups
// before it are current and total.
var compilers = []struct {
	step    string
	pattern *regexp.Regexp
}{
	{"cargo build", python(`^\s*Building \[[^\]]*\] (\d+)/(\d+): (.*?)\s*$`)},
	// SwiftPM finds more work as it builds, so its [n/N] total grows: only the file is shown. Its verbs keep yarn's
	// "[1/4] Resolving packages" and ninja's "[12/40] Building CXX object" out.
	{"swift build", python(`^\[\d+/\d+\] ((?:Compiling|Linking|Emitting|Write|Planning|Applying|Copying)(?:[^` + result.Word + `].*)?)$`)},
	{"xcodebuild", python(`^(?:CompileSwift|SwiftCompile) \S+ \S+ .*?([^\s/]+\.swift)\b`)},
	{"xcodebuild", python(`^CompileC \S+ (\S+\.(?:mm?|c|cpp))\b`)}, // the object file comes first, then the source
}

// building is the compile step a line reports, with file paths cut to their names.
func building(line string) *Event {
	for _, compiler := range compilers {
		found := compiler.pattern.FindStringSubmatch(line)
		if found == nil {
			continue
		}
		words := strings.FieldsFunc(found[len(found)-1], result.IsSpace)
		for i, word := range words {
			words[i] = baseName(word)
		}
		event := &Event{Step: compiler.step, Detail: strings.Join(words, " ")}
		if len(found) == 4 {
			if current, total := count([]byte(found[1])), count([]byte(found[2])); current != nil && total != nil && *current <= *total {
				event.Current, event.Total = current, total
			}
		}
		return event
	}
	return nil
}
