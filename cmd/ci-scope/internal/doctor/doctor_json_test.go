// Tests the JSON shape of the doctor command and its local diagnostics.
package doctor

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

func TestDoctorJSONIncludesContractFields(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var out bytes.Buffer
	ReportDoctor(&out, DoctorReport{opts: core.Options{JSON: true}, Verdict: core.Verdict{State: "PASSED"}})
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"job", "sinceProgressMs", "stallMs", "ownerRequests"} {
		if _, ok := payload[field]; !ok {
			t.Fatalf("missing %s in %s", field, out.String())
		}
	}
}

func TestDoctorStillReportsLocalDiagnosticsWhenServerDown(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	old := launchAgentCall
	launchAgentCall = func(string, time.Duration) (bool, string, string) { return true, "running", "" }
	defer func() { launchAgentCall = old }()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer ts.Close()
	var out bytes.Buffer
	code := Doctor(core.Server{Base: ts.URL}, nil, core.Options{}, &out, nil)
	if code != 2 || !strings.Contains(out.String(), "running") || !strings.Contains(out.String(), "agent.err.log") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}
