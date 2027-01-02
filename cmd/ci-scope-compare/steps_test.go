// The entries about the step of a gate that is part of the Go program.
package main

import (
	"fmt"
	"testing"
)

func TestOnlyTheOwnStepOfAGateInTheRunItselfIsExplained(t *testing.T) {
	entries, err := loadExplained("")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		check, step, now string
		mode, by         string
	}{
		{"agent-docs-stable", "agent_docs_stable", "", "pull_request", "gates-in-the-run-itself-have-no-step"},
		{"duplicate-blocks", "duplicate_blocks", "", "pull_request", "gates-in-the-run-itself-have-no-step"},
		{"file-roles", "file_roles", "", "pull_request", "gates-in-the-run-itself-have-no-step"},
		{"forbidden-constructs", "forbidden_constructs", "", "pull_request", "gates-in-the-run-itself-have-no-step"},
		{"test-protection", "env", "", "pull_request", "test-protection-in-the-run-itself-has-no-step"},
		{"file-roles", "duplicate_blocks", "", "pull_request", ""},
		{"file-roles", "env", "", "pull_request", ""},
		{"code-linter", "env", "", "pull_request", ""},
		{"code-linter", "file_roles", "", "pull_request", ""},
		{"file-roles", "file_roles", "", "manual-push", ""}, // nobody listens there
		{"file-roles", "file_roles", `,"step":"other"`, "pull_request", ""},
		{"test-protection", "env", `,"detail":"x"`, "pull_request", ""},
	} {
		got := judge(difference{
			Check: row.check, Field: fieldActivity,
			Old: []string{fmt.Sprintf(`{"check":%q,"state":"running","step":%q}`, row.check, row.step)},
			New: []string{fmt.Sprintf(`{"check":%q,"state":"running"%s}`, row.check, row.now)},
		}, row.mode, entries)
		if by := fmt.Sprint(got.by); by != "["+row.by+"]" {
			t.Errorf("%+v: explained by %s", row, by)
		}
	}
}
