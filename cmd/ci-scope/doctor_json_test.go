// Tests the JSON shape of the doctor command and its local diagnostics.
package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDoctorJSONIncludesContractFields(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var out bytes.Buffer
	reportDoctor(&out, doctorReport{opts: options{json: true}, verdict: verdict{state: "PASSED"}})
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
	code := doctor(server{base: ts.URL}, nil, options{}, &out, nil)
	if code != 2 || !strings.Contains(out.String(), "running") || !strings.Contains(out.String(), "agent.err.log") {
		t.Fatalf("exit=%d output=%q", code, out.String())
	}
}
