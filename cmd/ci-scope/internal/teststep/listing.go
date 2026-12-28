// How many tests a step will run, asked from its runner just before the step runs, so an earlier step may install what the
// listing needs. Listing builds what the run builds; the run then uses it again.
package teststep

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// How a listing ended.
const (
	listedTests = "listed"
	noCount     = "none" // it ran and told no number
	failedList  = "failed"
)

const maxListed = 32 << 20 // bytes of the file a runner lists its tests in

// Listing is one listing, for the timings. Its Status is "" when nothing ran.
type Listing struct {
	Status            string
	Started, Finished time.Time
}

// List asks the runner of a step for its total, only while somebody listens: a listing costs time that nobody else sees.
// It comes before Begin. The spec is that of the step's command; the progress of the listing's build is sent like its own.
func (p *Plan) List(ctx context.Context, at int, spec command.Spec) (done Listing) {
	p.at = at
	if spec.Activity == nil {
		return done
	}
	one := &p.steps[at]
	runner := one.runner
	if runner == "other" { // a command as saved before steps had runners: its cargo test is still counted up front
		runner = "cargo"
	} else {
		command.Send(spec, command.Event{Step: "counting tests", Detail: one.name})
	}
	total, listed := one.total, one.listed
	p.listing = true
	count, done := p.list(ctx, runner, spec)
	p.listing = false
	if count != nil {
		one.total, one.listed = count, true
	} else { // a failed listing may have announced a total on its way, as pytest's plugin does: it does not count
		one.total, one.listed = total, listed
	}
	return done
}

// list runs the listing of a command, if there is one, and gives the number of its tests, nil when it does not tell.
func (p *Plan) list(ctx context.Context, runner string, spec command.Spec) (count *int, done Listing) {
	text := shellText(spec.Argv)
	if listingScript(runner, text, "") == "" {
		return nil, done
	}
	folder, remove, err := command.TempFolder("ci-scope-list-")
	if err != nil {
		now := time.Now()
		return nil, Listing{failedList, now, now}
	}
	defer remove()
	output := filepath.Join(folder, "tests.json")
	spec.Announced = true
	if runner == unittest {
		spec.Extra = withPythonPath(spec.Extra, spec.Scripts)
	}
	spec.Line, spec.Tick = newStepCounter(p, spec.Dir).Line, nil
	ended, stdout := command.List(ctx, spec, listingScript(runner, text, output))
	done = Listing{failedList, ended.Started, ended.Finished}
	if ended.Ended == command.OK || ended.Ended == command.Failed {
		count = parseListing(runner, stdout, output)
	}
	// pytest exits with 5 when it collects nothing: a step without tests, not a failed listing.
	if ended.Code != 0 && !(runner == pytest && ended.Code == 5 && count != nil && *count == 0) {
		return nil, done
	}
	if done.Status = noCount; count != nil {
		done.Status = listedTests
	}
	return count, done
}

// withPythonPath puts a folder first on the PYTHONPATH that a command would get.
func withPythonPath(extra []string, folder string) []string {
	const name = "PYTHONPATH="
	path := os.Getenv("PYTHONPATH")
	for _, entry := range extra {
		if value, found := strings.CutPrefix(entry, name); found {
			path = value
		}
	}
	if path != "" {
		folder += ":" + path
	}
	return append(extra[:len(extra):len(extra)], name+folder)
}

var (
	unittestListed  = result.Pattern(`^({d}+) tests? listed$`)
	goTest          = result.Pattern(`^(?:Test|Fuzz|Example){w}*$`) // top-level tests
	swiftTest       = result.Pattern(`^[A-Za-z_]{w}*\.{S}.*$`)      // Module.Class/test, Module.Suite/`raw name`()
	pytestCollected = result.Pattern(`(?:^|[= ])(?:({d}+)(?:/{d}+)? tests?|no tests) collected`)
	pytestFile      = result.Pattern(`^{S}+\.py: ({d}+)$`) // what -qq prints: a count per file
	// go -list prints names, package lines and module downloads; benchmarks are listed but do not run.
	goOther = result.Pattern(`^(?:(?:ok|\?|go:){s}|{s}+(?:{S}+{s}+)?coverage:|(?:Test|Fuzz|Example|Benchmark){w}*$)`)
)

// parseListing is the number of tests a listing reports, nil when it does not say.
func parseListing(runner, text, output string) *int {
	switch runner {
	case vitest, "xcodebuild":
		return listedInFile(runner, output)
	case pytest:
		return listedByPytest(text)
	}
	count, found := 0, false
	for line := range strings.SplitSeq(text, "\n") {
		switch runner {
		case "cargo": // benches too: test mode runs them once
			if counts := cargoListed.FindStringSubmatch(line); counts != nil {
				count, found = count+number(counts[1])+number(counts[2]), true
			}
		case unittest:
			if counts := unittestListed.FindStringSubmatch(line); counts != nil {
				count, found = number(counts[1]), true
			}
		case "go":
			if result.Strip(line) != "" && !goOther.MatchString(line) { // JSON, or a build error with exit 0
				return nil
			}
			if found = true; goTest.MatchString(line) {
				count++
			}
		case "swift":
			if found = true; swiftTest.MatchString(line) {
				count++
			}
		}
	}
	if !found {
		return nil
	}
	return &count
}

// listedByPytest takes the last closing line, else the sum of the files.
func listedByPytest(text string) (count *int) {
	files := 0
	var ofFiles *int
	for line := range strings.SplitSeq(text, "\n") {
		for _, found := range pytestCollected.FindAllStringSubmatch(line, -1) {
			count = new(0)
			if found[1] != "" {
				count = new(number(found[1]))
			}
		}
		if found := pytestFile.FindStringSubmatch(line); found != nil {
			files += number(found[1])
			ofFiles = &files
		}
	}
	if count == nil {
		return ofFiles
	}
	return count
}

func listedInFile(runner, path string) *int {
	text := readListed(path)
	if text == nil {
		return nil
	}
	if runner == vitest { // it leaves skipped tests out of its list
		var tests []json.RawMessage
		if json.Unmarshal(text, &tests) != nil || tests == nil {
			return nil
		}
		return new(len(tests))
	}
	var plan struct {
		Values []struct {
			EnabledTests []json.RawMessage `json:"enabledTests"`
		} `json:"values"`
	}
	if json.Unmarshal(text, &plan) != nil || plan.Values == nil {
		return nil
	}
	count := 0
	for _, value := range plan.Values {
		if value.EnabledTests == nil {
			return nil
		}
		count += len(value.EnabledTests)
	}
	return &count
}

// readListed reads a file that the project's code wrote, nil when it is none, too large or no text.
func readListed(path string) []byte {
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() { // a pipe would be waited for without a limit
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	text, err := io.ReadAll(io.LimitReader(file, maxListed+1))
	if err != nil || len(text) > maxListed || !utf8.Valid(text) {
		return nil
	}
	return text
}
