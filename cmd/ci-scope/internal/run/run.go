// Package run owns `ci-scope check`: its flags and settings, the order of a run and its exit code.
package run

import (
	"fmt"
	"io"
)

// Main runs `ci-scope check` and returns its exit code: 0 passed, 1 a blocking result or none, 2 an error.
func Main(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	opts, err := parse(args)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%sci-scope check: error: %s\n", usage, err)
		return 2
	}
	if opts.Help {
		_, _ = fmt.Fprint(stdout, usage+help)
		return 0
	}
	problem := "the Go run path is not complete yet" // until task 255 wires the run
	if !opts.Requests && opts.Event == "pull_request" && (opts.Base == "" || opts.Head == "") {
		problem = "--event pull_request needs --base and --head"
	}
	_, _ = fmt.Fprintln(stdout, "CI Scope: FAILED — "+problem)
	return 2
}
