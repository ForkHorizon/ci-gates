// Tests the JSON shape of the doctor command.
package main

import (
	"bytes"
	"encoding/json"
	"testing"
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
