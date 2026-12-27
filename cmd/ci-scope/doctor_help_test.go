// Tests what the help of the doctor command promises.
package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestDoctorHelpNamesLeftoverProcesses(t *testing.T) {
	var doctor, status bytes.Buffer
	_, _ = parseOptions([]string{"doctor", "--help"}, &doctor)
	_, _ = parseOptions([]string{"status", "--help"}, &status)
	if !strings.Contains(doctor.String(), "never stops one itself") || strings.Contains(status.String(), "never stops") {
		t.Fatalf("doctor=%q status=%q", doctor.String(), status.String())
	}
}
