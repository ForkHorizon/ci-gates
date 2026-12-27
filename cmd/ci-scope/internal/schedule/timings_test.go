// What the checks of a run leave in its timings.
package schedule

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/timings"
)

// sleeps is a gate that takes a time of the fake clock.
func sleeps(id string, long time.Duration, status string) fakeGate {
	return fakeGate{id, func(context.Context, gate.Input) result.Result {
		time.Sleep(long)
		return result.Result{ID: id, Status: status, Detail: "/a/path"}
	}}
}

func TestTheTimingsOfChecksThatOverlap(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := Runner{Timings: timings.New(time.Now), Gates: gate.Registry{
			sleeps("slow", 700*time.Millisecond, result.Passed), sleeps("quick", 200*time.Millisecond, result.Failed),
			sleeps("waits", 50*time.Millisecond, result.Skipped),
			fakeGate{"panics", func(context.Context, gate.Input) result.Result { time.Sleep(time.Second); panic("/a/path") }},
		}}
		time.Sleep(100 * time.Millisecond)
		waits := check("waits")
		waits.After = []string{"quick"}
		r.Start(t.Context(), []Check{check("slow"), check("quick"), waits, check("panics")})
		got, err := timings.JSON(r.Timings.Finish())
		const want = `{"v":1,"entries":[{"series":"run","name":"total","status":"ok","startMs":0,"durationMs":1100},` +
			`{"series":"run","name":"first-check","status":"ok","startMs":0,"durationMs":100},` +
			`{"series":"check","name":"panics","status":"failed","startMs":100,"durationMs":1000},` +
			`{"series":"check","name":"quick","status":"failed","startMs":100,"durationMs":200},` +
			`{"series":"check","name":"slow","status":"passed","startMs":100,"durationMs":700},` +
			`{"series":"check","name":"waits","status":"skipped","startMs":300,"durationMs":50}]}`
		if err != nil || got != want {
			t.Errorf("error %v, got\n%s\nwant\n%s", err, got, want)
		}
	})
}

// commandsOf runs one check and gives "name status" of its commands, by their start.
func commandsOf(ctx context.Context, t *testing.T, one Check) (names []string, entries []timings.Entry) {
	t.Helper()
	r := runner(t)
	r.Timings = timings.New(time.Now)
	r.Start(ctx, []Check{one})
	for _, entry := range r.Timings.Finish() {
		if entry.Series == timings.Command {
			names, entries = append(names, entry.Name+" "+entry.Status), append(entries, entry)
		}
	}
	return names, entries
}

func TestEveryCommandThatRanIsAnEntry(t *testing.T) {
	t.Parallel()
	names, entries := commandsOf(t.Context(), t, check("build", sh("sleep 0.2"), sh("sleep 0.1; exit 3"), sh("true")))
	if want := []string{"build:1 ok", "build:2 failed"}; !slices.Equal(names, want) {
		t.Fatalf("commands %q, want %q", names, want)
	}
	if entries[0].DurationMs < 200 || entries[1].DurationMs < 100 || entries[1].StartMs < entries[0].StartMs+entries[0].DurationMs {
		t.Errorf("entries %+v", entries)
	}
}

func TestAKilledCommandSaysSo(t *testing.T) {
	t.Parallel()
	if names, _ := commandsOf(t.Context(), t, check("size", sh("head -c 70000000 /dev/zero; sleep 60"))); !slices.Equal(names, []string{"size:1 killed"}) {
		t.Errorf("too much output: %q", names)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if names, _ := commandsOf(ctx, t, check("time", sh("sleep 60"))); !slices.Equal(names, []string{"time:1 killed"}) {
		t.Errorf("too long: %q", names)
	}
}

func TestTheStateOfACommand(t *testing.T) {
	t.Parallel()
	for ended, want := range map[string]string{
		command.OK: "ok", command.Failed: "failed", command.NotStarted: "failed",
		command.KilledSize: "killed", command.KilledTime: "killed",
	} {
		if got := commandStatus(ended); got != want {
			t.Error(fmt.Sprint(ended, ": ", got, ", want ", want))
		}
	}
}
