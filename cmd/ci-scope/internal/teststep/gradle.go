// Gradle's tests: its lines per test, and the JUnit reports it writes while it runs, one file per test class.
package teststep

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
)

const (
	gradleEvery = 5 * time.Second // between two looks at the reports
	gradleDepth = 4               // build/, app/build/, libs/x/build/, android/libs/x/build/
	reportHead  = 4096            // bytes of a report that are read
)

var (
	gradleSuite = regexp.MustCompile(`<testsuite\b[^>]*>`)
	gradleCount = regexp.MustCompile(`\b(tests|skipped)="([0-9]+)"`)
)

// Tick looks at the reports of a gradle step, at most every five seconds. The last look, after the command has ended, is
// always made.
func (c *StepCounter) Tick(last bool) *command.Event {
	if c.typed != gradle || !last && time.Since(c.looked) < gradleEvery {
		return nil
	}
	c.looked = time.Now()
	return c.gradle(gradleReports(c.root, c.started))
}

func (c *StepCounter) gradleLine(line string) (bool, *command.Event) {
	found := gradleLine.FindStringSubmatch(line)
	if found == nil {
		return false, nil
	}
	c.lines.done++
	if found[1] == "SKIPPED" {
		c.lines.skipped++
	}
	return true, c.gradle(c.lines)
}

// gradle: lines and reports count the same tests; whichever has seen more is the count.
func (c *StepCounter) gradle(seen tally) *command.Event {
	if seen.done <= c.done {
		return nil
	}
	c.tally, c.runner = seen, gradle
	return c.tests("", c.done)
}

// gradleReports counts the tests in the reports written under root since a time.
func gradleReports(root string, since time.Time) (found tally) {
	folders := []string{root}
	for depth := range gradleDepth {
		if depth > 0 {
			folders = subfolders(folders)
		}
		for _, folder := range folders {
			for _, results := range subfolders([]string{filepath.Join(folder, "build", "test-results")}) {
				entries, _ := os.ReadDir(results) // allow-no-ignored-error: gradle may be making it anew
				for _, entry := range entries {
					if name := entry.Name(); entry.Type().IsRegular() && strings.HasPrefix(name, "TEST-") && strings.HasSuffix(name, ".xml") {
						one := gradleReport(filepath.Join(results, name), since)
						found.done, found.skipped = found.done+one.done, found.skipped+one.skipped
					}
				}
			}
		}
	}
	return found
}

// subfolders are the folders directly in others, also behind a link.
func subfolders(parents []string) (found []string) {
	for _, parent := range parents {
		entries, _ := os.ReadDir(parent) // allow-no-ignored-error: one that is not there has none
		for _, entry := range entries {
			path := filepath.Join(parent, entry.Name())
			if entry.IsDir() {
				found = append(found, path)
			} else if entry.Type()&os.ModeSymlink != 0 {
				if info, err := os.Stat(path); err == nil && info.IsDir() {
					found = append(found, path)
				}
			}
		}
	}
	return found
}

func gradleReport(path string, since time.Time) (found tally) {
	info, err := os.Lstat(path)
	if err != nil || info.ModTime().Before(since) { // of an earlier run
		return found
	}
	file, err := os.Open(path)
	if err != nil {
		return found
	}
	defer func() { _ = file.Close() }()
	head, err := io.ReadAll(io.LimitReader(file, reportHead))
	if err != nil {
		return found
	}
	for _, count := range gradleCount.FindAllSubmatch(gradleSuite.Find(head), -1) {
		if string(count[1]) == "tests" {
			found.done = number(string(count[2]))
		} else {
			found.skipped = number(string(count[2]))
		}
	}
	return found
}
