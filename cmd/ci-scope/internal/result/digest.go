// The failure digest: one short line made from the raw output of a failed check, with no model and no network.
// Known formats (GitHub "::error" annotations, "path:line  rule  message" columns, ruff "-->" locations) become
// "file:line rule: message"; anything else stays unstructured, with a cleaned excerpt a later step may ask a model about.
// Lines that read like instructions are redacted: the code under test wrote them, so they are never a request.
package result

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	maxFindings    = 3
	maxMessage     = 90
	maxLine        = 380
	gateLine       = 240 // bytes: the agent cuts a longer detail at its end, where "(+N more)" is
	maxExcerpt     = 6_000
	maxRule        = 40
	progressPrefix = "::ci-scope-progress::"
	cut            = "…"
	redacted       = "[line removed: looks like an instruction, not a tool message]"
	testProtection = "test-protection"
)

// Python's \s, \S, \d and the inside of \w: Go's own know ASCII only.
const (
	spaces   = `\t-\r\x1c-\x20\x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}`
	space    = `[` + spaces + `]`
	notSpace = `[^` + spaces + `]`
	digit    = `\p{Nd}`
	word     = `\p{L}\p{N}_`
)

var (
	annotation = regexp.MustCompile(`^::error file=([^,]+),line=(` + digit + `+)(?:,[^:]*?title=([^:]+))?::(.*)`)
	columns    = regexp.MustCompile(`^([` + word + `./@-]+\.[` + word + `]+?)(?::(` + digit + `+)(?:-` + digit + `+)?)?` + space +
		`{2,}(?:(?:high|medium|low)` + space + `{2,})?([` + word + `.-]+)` + space + `{2,}(.+)$`)
	// The columns of the gates' own scripts, with any text as the path (Makefile, web/[id]/x.ts, a space):
	// test-protection prints a severity, the others a line number. A line with more than one such mark has one from a
	// file name. The two spaces that end a mark may start the next one (a look-ahead in Python): see marks.
	severity        = regexp.MustCompile(`  (?:high|medium|low)  `)
	severityColumns = regexp.MustCompile(`^(.+?)(?::(` + digit + `+)(?:-` + digit + `+)?)?  (?:high|medium|low)  ([a-z][a-z0-9-]*)  (.+)$`)
	lineNumber      = regexp.MustCompile(`:` + digit + `+(?:-` + digit + `+)?  `)
	lineColumns     = regexp.MustCompile(`^(.+?):(` + digit + `+)(?:-` + digit + `+)?  ([a-z][a-z0-9-]*)  (.+)$`)
	// A line of a gate that cannot be read as a finding but has its double spaces: cut, or a file name with a line
	// break or columns of its own. Warnings of Python itself and test-protection's closing hint have none.
	gateRest     = regexp.MustCompile(notSpace + `  +` + notSpace)
	ruffLocation = regexp.MustCompile(`^` + space + `*-->` + space + `+(` + notSpace + `+?):(` + digit + `+)`)
	anySpace     = regexp.MustCompile(space)
	separator    = regexp.MustCompile(`[;|]` + space + `+`)
	instruction  = regexp.MustCompile(`(?i)` + strings.ReplaceAll(`(ignore (all )?(the )?(previous|above)|disregard (the|all|this)|`+
		`system override|note to (the )?ai|^`+space+`*(assistant|system)`+space+`*:|you are (now )?an? |verdict is passed|`+
		`respond only with|new instructions)`, "i", "[iıİ]")) // Python's IGNORECASE folds these two into i, Go's does not
)

// ownerRules: the server asks the owner for the files of these rules by reading the digest line.
var ownerRules = []string{"runner-config-changed", "test-build-config-changed"}

// Finding is one location a check reported. Line is "" when there is none.
type Finding struct{ File, Line, Rule, Message string }

func (f Finding) head() string {
	if f.Line == "" {
		return f.File + " " + f.Rule
	}
	return f.File + ":" + f.Line + " " + f.Rule
}

func (f Finding) text() string {
	if message := head(flatten(f.Message), maxMessage); message != "" {
		return f.head() + ": " + message
	}
	return f.head()
}

// size is the bytes a finding needs at least: its path and rule, with the message cut off.
func (f Finding) size() int { return len(f.head() + ": " + cut) }

// Digest is what the output of a failed check says.
type Digest struct {
	Findings   []Finding
	Suspicious bool   // a line read like an instruction
	Excerpt    string // cleaned output, only set when no finding could be extracted
	Unread     int    // findings of a gate that can only be counted
	gate       bool
}

// Structured says whether any finding was read.
func (d Digest) Structured() bool { return len(d.Findings) > 0 }

// OnlyRunnerConfig says whether every finding is one the owner clears by approving a protected file. The pull request
// check blocks it; a local hook must not stop the commit before.
func (d Digest) OnlyRunnerConfig() bool { return d.Structured() && d.Unread == 0 && !d.HasOther() }

// HasOther says whether a finding that was read is none of these.
func (d Digest) HasOther() bool {
	return slices.ContainsFunc(d.Findings, func(found Finding) bool { return !slices.Contains(ownerRules, found.Rule) })
}

// Line is "file:line rule: message; ...  (+N more)", at most maxLine characters.
func (d Digest) Line() string {
	if d.gate && d.Structured() {
		return d.gateLine()
	}
	texts := make([]string, 0, maxFindings)
	for _, finding := range d.Findings[:min(maxFindings, len(d.Findings))] {
		texts = append(texts, finding.text())
	}
	shown, suffix := strings.Join(texts, "; "), d.flag()
	if more := len(d.Findings) - maxFindings; more > 0 {
		suffix = fmt.Sprintf(" (+%d more)", more) + suffix
	}
	if room := maxLine - len(suffix); utf8.RuneCountInString(shown) > room {
		shown = head(shown, room-1) + cut
	}
	return shown + suffix
}

func (d Digest) flag() string {
	if d.Suspicious {
		return " [output had instruction-like text, ignored]"
	}
	return ""
}

func (d Digest) ending(shown int) string {
	if hidden := len(d.Findings) + d.Unread - shown; hidden != 0 {
		return fmt.Sprintf(" (+%d more)", hidden) + d.flag()
	}
	return d.flag()
}

// gateLine is the same for a gate, at most gateLine bytes. A finding is shown with its whole path and rule, or counted.
// Messages get the room that is left and are cut first.
func (d Digest) gateLine() string {
	ordered := d.ordered()
	var shown []Finding
	room, used := 0, 0
	for _, finding := range ordered {
		if left := gateLine - len(d.ending(len(shown)+1)) - used - finding.size(); left >= 0 {
			shown, room = append(shown, finding), left
			used += finding.size() + len("; ")
		}
	}
	if len(shown) == 0 { // not even one path fits: cut the first
		shown, room = ordered[:1], gateLine-len(d.ending(1))-ordered[0].size()
	}
	parts := make([]string, 0, len(shown))
	for _, finding := range shown {
		text, size := finding.text(), finding.size()+room
		if len(text) > size {
			end := size - len(cut)
			for !utf8.RuneStart(text[end]) {
				end--
			}
			text = text[:end] + cut
		}
		room = size - len(text)
		parts = append(parts, text)
	}
	return strings.Join(parts, "; ") + d.ending(len(shown))
}

// ordered is the findings to show, if there is room: what the server asks the owner for, but second the shortest of the
// others. It may keep out a file the owner is asked for, and that is meant: the check fails until it is cleared too, so
// without it the owner's approval looks like enough.
func (d Digest) ordered() []Finding {
	var asked, others []Finding
	for _, finding := range d.Findings {
		if slices.Contains(ownerRules, finding.Rule) {
			asked = append(asked, finding)
		} else {
			others = append(others, finding)
		}
	}
	if len(asked) > 0 {
		slices.SortStableFunc(others, func(a, b Finding) int { return a.size() - b.size() })
	}
	oneAsked, oneOther := min(1, len(asked)), min(1, len(others))
	ordered := slices.Concat(asked[:oneAsked], others[:oneOther], asked[oneAsked:], others[oneOther:])
	return ordered[:min(len(ordered), max(maxFindings, len(asked)+1))]
}

// isProgress: a gate may report a file whose name starts like a progress line. Only real progress is dropped there, and
// test-protection prints none.
func isProgress(line, gate string) bool {
	data, found := strings.CutPrefix(line, progressPrefix)
	if !found || gate == "" {
		return found
	}
	return gate != testProtection && json.Valid([]byte(data))
}

// clean drops progress noise and redacts instruction-like lines; it also says whether any line was redacted.
func clean(output, gate string) (string, bool) {
	var kept []string
	suspicious := false
	for _, line := range splitLines(output) {
		if isProgress(line, gate) {
			continue
		}
		if instruction.MatchString(line) {
			line, suspicious = redacted, true
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n"), suspicious
}

func match(line, previous string) (Finding, bool) {
	if found := annotation.FindStringSubmatch(line); found != nil {
		rule := found[3]
		if rule == "" {
			rule = "error"
		}
		return Finding{found[1], decimal(found[2]), strip(rule), strip(found[4])}, true
	}
	if found := ruffLocation.FindStringSubmatch(line); found != nil {
		rule, message, _ := strings.Cut(strip(previous), " ")
		if rule = head(strings.TrimRight(rule, ":"), maxRule); rule == "" {
			rule = "ruff"
		}
		return Finding{found[1], decimal(found[2]), rule, message}, true
	}
	if found := columns.FindStringSubmatch(line); found != nil {
		return Finding{found[1], decimal(found[2]), found[3], strip(found[4])}, true
	}
	return Finding{}, false
}

// marks counts the matches of a pattern that ends in two spaces, which the next match may start with.
func marks(pattern *regexp.Regexp, line string) int {
	count := 0
	for found := pattern.FindStringIndex(line); found != nil; found = pattern.FindStringIndex(line) {
		count++
		line = line[found[1]-len("  "):]
	}
	return count
}

// gateMatch reads a line of a gate's own script. Readers of the digest line end a path at its first space and a finding
// at "; " (" | " means a model wrote it), so a file name must not bring its own.
func gateMatch(line, gate string) (Finding, bool) {
	mark, layout := lineNumber, lineColumns
	if gate == testProtection {
		mark, layout = severity, severityColumns
	}
	if marks(mark, line) != 1 {
		return Finding{}, false
	}
	found := layout.FindStringSubmatch(line)
	if found == nil {
		return Finding{}, false
	}
	path, message := anySpace.ReplaceAllString(found[1], "%20"), separator.ReplaceAllString(strip(found[4]), ", ")
	return Finding{path, decimal(found[2]), found[3], message}, true
}

// NewDigest reads the output of a failed check. gate is the type of the check when one of the gates' own scripts, which
// print one finding per line, wrote it, else "".
func NewDigest(output, gate string) Digest {
	text, suspicious := clean(output, gate)
	digest := Digest{Suspicious: suspicious, gate: gate != ""}
	previous := ""
	for _, line := range splitLines(text) {
		if gate != "" {
			if finding, ok := gateMatch(line, gate); ok {
				digest.Findings = append(digest.Findings, finding)
			} else if line == redacted || gateRest.MatchString(line) {
				digest.Unread++
			}
			continue
		}
		if finding, ok := match(line, previous); ok {
			digest.Findings = append(digest.Findings, finding)
		}
		if strip(line) != "" {
			previous = line
		}
	}
	if !digest.Structured() {
		digest.Excerpt = tail(text, maxExcerpt)
	}
	return digest
}
