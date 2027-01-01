// Package swiftquality is the swift-quality gate: it builds a Swift project. A port of swift-quality-gate.py and its
// swift_quality_support.py that keeps their texts, exit codes and order of lines.
package swiftquality

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
)

// gate is one run. Its fields stand for what a process has once, so that tests can run beside each other.
type gate struct {
	ctx            context.Context
	folder         string // the working directory
	root           string // the project, without links
	config         *object
	env            []string // of the commands it starts, see developerDir
	applications   string   // where Xcode is installed
	stdin          *os.File
	stdout, errOut *os.File
}

// exit ends the gate with this code; what there is to say has been printed.
type exit int

func (e exit) Error() string { return fmt.Sprintf("exit code %d", int(e)) }

// Main is `ci-scope gate swift-quality`: 0 when the stage passes, the code of a command that fails, 2 when the gate
// could not look, and 1 where Python ended with a traceback.
func Main(ctx context.Context, args []string, stdin, stdout, stderr *os.File) int {
	folder, err := os.Getwd()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "swift-quality: %v\n", err)
		return 1
	}
	g := gate{ctx: ctx, folder: realPath("/", folder), env: os.Environ(), applications: "/Applications",
		stdin: stdin, stdout: stdout, errOut: stderr}
	return g.main(args)
}

func (g *gate) main(args []string) int {
	opts, err := g.parse(args)
	if err == nil {
		err = g.stage(opts)
	}
	var code exit
	if err == nil || errors.As(err, &code) {
		return int(code)
	}
	_, _ = fmt.Fprintf(g.errOut, "swift-quality: %v\n", err)
	return 1
}

func (g *gate) stage(opts options) error {
	if opts.stage != "build" {
		g.print("CI Scope: FAILED — swift-quality stage " + opts.stage + " is not ported yet")
		return exit(2)
	}
	g.root = realPath(g.folder, opts.root)
	g.env = utf8Locale(g.env)
	if err := g.loadConfig(joinPath(g.root, opts.config)); err != nil {
		return err
	}
	g.print("::group::Build")
	defer g.print("::endgroup::")
	return g.build()
}

func (g *gate) build() error {
	project, err := g.detectProject()
	if err != nil {
		return err
	}
	if project.kind == swiftPackage {
		return g.run([]string{"swift", "build"}, g.root)
	}
	return g.run(append(xcodebuildCommand(project, g.root), "build"), g.root)
}

func (g *gate) print(line string) { _, _ = fmt.Fprintln(g.stdout, line) }

// fail reports why the gate cannot go on.
func (g *gate) fail(message string) error {
	_, _ = fmt.Fprintln(g.errOut, "::error::"+escapeBytes(escapeMessage(message), `\udc%02x`))
	return exit(2)
}

// orElse is the message without the space around it, or the fallback when nothing is left.
func orElse(message, fallback string) string { return cmp.Or(strip(message), fallback) }
