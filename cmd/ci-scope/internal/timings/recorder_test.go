// Tests what a run records, on a clock that only the test moves.
package timings

import (
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClock stands still until a test moves it.
type fakeClock struct{ now time.Time }

func (c *fakeClock) read() time.Time { return c.now }

func TestNamesTheServerAccepts(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 70)
	for name, want := range map[string]string{
		"rust-quality:2":        "rust-quality:2",
		"a._:-9":                "a._:-9",
		"Src/My Tests.py":       "src-my-tests.py",
		"é\u2028K\xff":          "k-", // the signs at the start go, and the Kelvin sign has a plain k
		"/etc/x":                "etc-x",
		"":                      "unnamed",
		"/ ":                    "unnamed",
		long[:63]:               long[:63],
		long[:64]:               long[:64],
		long[:65]:               long[:64],
		long:                    long[:64],
		"/" + long[:63] + "b/c": long[:63] + "b",
	} {
		got := validName(name)
		if got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
		if !regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,63}$`).MatchString(got) {
			t.Errorf("%q: the server refuses %q", name, got)
		}
	}
}

func TestTheEntriesOfARun(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{now: time.Unix(1000, 0)}
	at := func(ms int) time.Time { return time.Unix(1000, 0).Add(time.Duration(ms) * time.Millisecond) }
	r := New(clock.read)
	r.Add(Check, "Late", "passed", at(50), at(90))
	r.Add(Command, "early:1", OK, at(30), at(40).Add(999*time.Microsecond))
	r.Add(Check, "early", "failed", at(30), at(70)) // overlaps the other one
	r.Add(Request, "config", Error, at(0), at(20))
	r.Add(Request, "baseline", OK, at(-5), at(-7)) // a clock that went back gives no negative number
	clock.now = at(120)
	got, err := JSON(r.Finish())
	const want = `{"v":1,"entries":[` +
		`{"series":"run","name":"total","status":"ok","startMs":0,"durationMs":120},` +
		`{"series":"run","name":"first-check","status":"ok","startMs":0,"durationMs":30},` +
		`{"series":"request","name":"baseline","status":"ok","startMs":0,"durationMs":0},` +
		`{"series":"request","name":"config","status":"error","startMs":0,"durationMs":20},` +
		`{"series":"check","name":"early","status":"failed","startMs":30,"durationMs":40},` +
		`{"series":"command","name":"early:1","status":"ok","startMs":30,"durationMs":10},` +
		`{"series":"check","name":"late","status":"passed","startMs":50,"durationMs":40}]}`
	if err != nil || got != want {
		t.Errorf("error %v, got\n%s\nwant\n%s", err, got, want)
	}
}

func TestManyGoroutinesRecordAtOnce(t *testing.T) {
	t.Parallel()
	r := New(time.Now)
	var all sync.WaitGroup
	for range 50 {
		all.Go(func() {
			for range 20 {
				r.Add(Command, "x:1", OK, r.Now(), r.Now())
			}
		})
	}
	all.Wait()
	if got := len(r.Finish()); got != 1001 { // and the run; there was no check
		t.Errorf("%d entries", got)
	}
}

func TestNoRecorderRecordsNothing(t *testing.T) {
	t.Parallel()
	var r *Recorder
	r.Add(Check, "x", "passed", r.Now(), r.Now())
}
