// Tests how a job's progress and failure are formatted.
package main

import (
	"strings"
	"testing"
)

func TestFailedJobWithoutReportChecksShowsProgress(t *testing.T) {
	job := map[string]any{"status": "failed", "report": map[string]any{"checks": []any{}}, "progress": []any{map[string]any{"id": "unit", "state": "failed", "detail": "boom"}}}
	if got := strings.Join(checkLines(job, 0), "\n"); !strings.Contains(got, "unit") || !strings.Contains(got, "boom") {
		t.Fatalf("lines=%q", got)
	}
}
