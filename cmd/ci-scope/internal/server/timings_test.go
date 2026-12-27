// The three reads of a run are measured, each with its retries.
package server

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/timings"
)

func TestEachReadIsOneEntryWithItsRetries(t *testing.T) {
	t.Parallel()
	f := newFake()
	config, baseline := f.routes[configRoute][0], f.routes[baselineRoute][0]
	baseline.delay = 300 * time.Millisecond
	f.on(configRoute, answer{status: 503}, answer{status: 502}, config).on(baselineRoute, baseline).on(approvedRoute, answer{status: 500})
	f.on(statusRoute, ok(`{"requests":[]}`))
	inBubble(t, f, func(t *testing.T, c *Client) {
		c.Timings = timings.New(time.Now)
		time.Sleep(40 * time.Millisecond)
		if _, err := c.FetchRun(context.Background(), repo, 0); err != nil { // no approved tests is no error
			t.Fatal(err)
		}
		synctest.Wait()
		if _, err := c.RequestStatus(context.Background(), repo, ""); err != nil { // no read of a run
			t.Fatal(err)
		}
		got, err := timings.JSON(c.Timings.Finish())
		const want = `{"v":1,"entries":[{"series":"run","name":"total","status":"ok","startMs":0,"durationMs":7040},` +
			`{"series":"request","name":"baseline","status":"ok","startMs":40,"durationMs":300},` +
			`{"series":"request","name":"config","status":"ok","startMs":40,"durationMs":7000},` +
			`{"series":"request","name":"test-approved","status":"error","startMs":40,"durationMs":0}]}`
		if err != nil || got != want {
			t.Errorf("error %v, got\n%s\nwant\n%s", err, got, want)
		}
	})
}
