// The commands of the language checks. What a project has installed or configured decides which tools run.
package checkspec

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
)

func isFile(parts ...string) bool {
	info, err := os.Stat(filepath.Join(parts...))
	return err == nil && info.Mode().IsRegular()
}

func swiftQuality(run Target) [][]string {
	stage := func(name, mode string, more ...string) []string {
		return append(append(script(run, "swift-quality-gate.py"), "--stage", name, "--mode", mode), more...)
	}
	return [][]string{
		stage("build", "all"),
		stage("format", lintMode(run.Event), "--base", run.Base, "--head", run.Head),
		stage("dead-code", "all"),
	}
}

func pythonQuality(run Target) ([][]string, error) {
	configured := isFile(run.Root, "ruff.toml") || isFile(run.Root, ".ruff.toml")
	if project := filepath.Join(run.Root, "pyproject.toml"); !configured && isFile(project) {
		text, err := os.ReadFile(project)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(text) {
			return nil, fmt.Errorf("%s is not UTF-8", project)
		}
		configured = bytes.Contains(text, []byte("[tool.ruff"))
	}
	check, format := []string{"ruff", "check"}, []string{"ruff", "format", "--check"}
	if !configured {
		strict := []string{"--config", filepath.Join(run.Gates, "configs/ruff-strict.toml")}
		check, format = append(check, strict...), append(format, strict...)
	}
	return [][]string{append(check, "."), append(format, ".")}, nil
}

const (
	inFolder = `cd "$0" && exec "$@"`
	// gofmt -l exits 0 when it lists files that are not formatted.
	inFolderSilent = `cd "$0" && files=$("$@") || exit 1; [ -z "$files" ] || { printf '%s\n' "$files"; exit 1; }`
)

// goQuality checks every module in its own folder: `./...` stops at nested modules, and a repository with go.mod only
// below the root (agent/, agent/watchdog/) fails at the root with "no modules specified".
func goQuality(ctx context.Context, run Target) ([][]string, error) {
	modules, err := goModules(ctx, run)
	if err != nil {
		return nil, err
	}
	if len(modules) == 0 {
		return skipped("go-quality skipped: no go.mod in the project"), nil
	}
	var argvs [][]string
	for _, module := range modules {
		argvs = append(argvs,
			[]string{"sh", "-c", inFolder, module, "go", "mod", "download"},
			[]string{"sh", "-c", inFolder, module, "go", "vet", "./..."},
			[]string{"sh", "-c", inFolderSilent, module, "gofmt", "-l", "."},
			[]string{"sh", "-c", inFolder, module, "golangci-lint", "run", "./..."},
		)
	}
	return argvs, nil
}

var goSkipped = []string{"vendor", "node_modules", "DerivedData", "build", "dist", "target"}

// goModules are the folders with a listed go.mod, without hidden and dependency folders.
func goModules(ctx context.Context, run Target) ([]string, error) {
	listed, err := gitfiles.Listed(ctx, run.Root, run.Files)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, name := range listed {
		if strings.ToLower(path.Base(name)) == "go.mod" {
			names = append(names, name)
		}
	}
	spelled := gitfiles.DiskSpelling(run.Root)
	var modules []string
	for _, name := range gitfiles.OnePerFile(names, spelled) {
		name = spelled(name)
		folder := path.Dir(name)
		skip := folder != "." && slices.ContainsFunc(strings.Split(folder, "/"), func(part string) bool {
			return strings.HasPrefix(part, ".") || slices.Contains(goSkipped, part)
		})
		if !skip && isFile(run.Root, name) {
			modules = append(modules, folder)
		}
	}
	return modules, nil
}

func rustQuality(root string) [][]string {
	argvs := [][]string{
		{"cargo", "fmt", "--all", "--", "--check"},
		{"cargo", "clippy", "--workspace", "--all-targets", "--", "-D", "warnings"},
	}
	if isFile(root, "deny.toml") {
		argvs = append(argvs, []string{"cargo", "deny", "check"})
	}
	return argvs
}

// webInstall: the agent checks every job out clean, without node_modules, so the compiler must be installed first.
// Frozen lockfile, no lifecycle scripts: the install reads the pull request's package.json but never runs its scripts.
func webInstall(root string) []string {
	switch {
	case isFile(root, "pnpm-lock.yaml"):
		return []string{"pnpm", "install", "--frozen-lockfile", "--ignore-scripts"}
	case isFile(root, "package-lock.json"):
		return []string{"npm", "ci", "--ignore-scripts"}
	case isFile(root, "yarn.lock"):
		return []string{"yarn", "install", "--frozen-lockfile", "--ignore-scripts"}
	}
	return nil
}

func webQuality(root string) ([][]string, error) {
	compiler := filepath.Join(root, "node_modules/typescript/bin/tsc")
	var argvs [][]string
	var declared map[string]bool
	if install := webInstall(root); install != nil && !isFile(compiler) {
		var err error
		if declared, err = declaredPackages(root); err != nil {
			return nil, err
		}
		argvs = append(argvs, install)
	}
	argvs = append(argvs, []string{"node", compiler, "--noEmit"})
	for _, tool := range [][]string{{"eslint", "."}, {"knip"}, {"jscpd", "."}} {
		if program := filepath.Join(root, "node_modules/.bin", tool[0]); isFile(program) || declared[tool[0]] {
			argvs = append(argvs, append([]string{program}, tool[1:]...))
		}
	}
	return argvs, nil
}

// declaredPackages is empty when package.json is no JSON: the install then says what is wrong with it. JSON that only
// Go refuses is an error, or the tools it declares would silently not run.
func declaredPackages(root string) (map[string]bool, error) {
	raw, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil || !utf8.Valid(raw) {
		return nil, nil
	}
	names := map[string]bool{}
	manifest, err := jsonObject(raw)
	for _, section := range []string{"dependencies", "devDependencies"} {
		packages, _ := jsonObject(manifest[section]) // allow-no-ignored-error: a section that is no object declares nothing
		for name := range packages {
			names[name] = true
		}
	}
	return names, err
}

// jsonObject leaves the values as they are written: a number too big for Go must not hide the rest. It is nil for any
// other JSON and for no JSON. A struct would match its field names in any letter case.
func jsonObject(raw []byte) (map[string]json.RawMessage, error) {
	var object map[string]json.RawMessage
	err := json.Unmarshal(raw, &object)
	if err != nil && strings.Contains(err.Error(), "exceeded max depth") {
		return nil, fmt.Errorf("package.json is nested too deep: %w", err)
	}
	return object, nil
}
