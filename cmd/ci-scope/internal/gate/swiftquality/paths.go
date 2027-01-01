// The Swift files the format and dead-code stages look at.
package swiftquality

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// swiftFiles are the full paths of the files of this mode that are on the disk and not ignored, sorted. What git prints
// stays as it is, byte for byte.
func (g *gate) swiftFiles(mode, base, head string) ([]string, error) {
	names, err := g.gitNames(mode, base, head)
	if err != nil {
		return nil, err
	}
	ignore, err := list(g.config.values["ignore"])
	if err != nil {
		return nil, err
	}
	var found []string
	for _, name := range names {
		path := joinPath(g.root, name)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || !isSwift(name) {
			continue
		}
		relative, inside := relativeTo(g.root, realPath("/", path))
		if !inside {
			return nil, fmt.Errorf("%s is a link out of %s", path, g.root)
		}
		if !shouldIgnore(relative, ignore) {
			found = append(found, path)
		}
	}
	slices.SortStableFunc(found, func(a, b string) int {
		return slices.CompareFunc(strings.Split(a, "/"), strings.Split(b, "/"), func(a, b string) int {
			return slices.Compare(characters(a), characters(b))
		})
	})
	return found, nil
}

// isSwift says that the name ends in .swift and has more than dots before it.
func isSwift(name string) bool {
	stem, found := strings.CutSuffix(filepath.Base(name), ".swift")
	return found && strings.Trim(stem, ".") != ""
}

// gitNames are the files git names for a mode: all of them, the changed ones, or the changed and the new ones.
func (g *gate) gitNames(mode, base, head string) ([]string, error) {
	diff := []string{"git", "diff", "-z", "--name-only", "--diff-filter=ACMRT"}
	switch mode {
	case "worktree":
		changed, err := g.git("Unable to collect worktree files.", append(diff, "HEAD"))
		if err != nil {
			return nil, err
		}
		added, err := g.git("Unable to collect worktree files.", []string{"git", "ls-files", "-z", "--others", "--exclude-standard"})
		names := append(changed, added...)
		slices.Sort(names)
		return slices.Compact(names), err
	case "changed": // without a common ancestor the commits are compared themselves
		return g.git("Unable to collect changed files.", append(slices.Clone(diff), base+"..."+head), append(slices.Clone(diff), base, head))
	}
	return g.git("Unable to collect repository files.", []string{"git", "ls-files", "-z"})
}

// git is the list the first of these commands that works prints. When none does, the gate fails with the words of the
// last one. It does not use package gitfiles, which asks git with other options and without the variables of a hook.
func (g *gate) git(failure string, commands ...[]string) ([]string, error) {
	var said string
	for _, argv := range commands {
		code, stdout, stderr, err := g.capture(g.root, argv...)
		if err != nil {
			return nil, err
		}
		if code == 0 {
			return slices.DeleteFunc(strings.Split(stdout, "\x00"), func(name string) bool { return name == "" }), nil
		}
		said = escapeBytes(stdout, `\x%02x`) + escapeBytes(stderr, `\x%02x`)
	}
	return nil, g.fail(orElse(said, failure))
}

// shouldIgnore matches a pattern without "/" with every part of the path and, as a glob, with the file name; one with
// "/" with the whole path or the end of it.
func shouldIgnore(path string, patterns []any) bool {
	parts := strings.Split(path, "/")
	for _, pattern := range patterns {
		pattern := strings.ReplaceAll(strip(text(pattern)), `\`, "/")
		switch {
		case pattern == "":
		case strings.Contains(pattern, "/"):
			if fnmatch(path, pattern) || fnmatch(path, "**/"+pattern) {
				return true
			}
		case slices.Contains(parts, pattern) || fnmatch(parts[len(parts)-1], pattern):
			return true
		}
	}
	return false
}

// formatConfig is the swift-format configuration of the project, else the one CI Scope put there, else "".
func (g *gate) formatConfig() string {
	for _, setting := range []string{"swift_format_config", "fallback_swift_format_config"} {
		if name := g.stripped(setting); name != "" && exists(joinPath(g.root, name)) {
			return joinPath(g.root, name)
		}
	}
	return ""
}

// periphery is the path of the program, which Homebrew installs when it is not there.
func (g *gate) periphery() (string, error) {
	found := g.which("periphery", g.folder)
	if found != "" {
		return found, nil
	}
	if !truth(g.config.values["dead_code_install_periphery"]) {
		return "", g.fail("DeadCodeGate requires periphery, but it was not found on PATH.")
	}
	brew := g.which("brew", g.folder)
	if brew == "" {
		return "", g.fail("DeadCodeGate requires periphery. Homebrew is not available, so CI Scope cannot install it automatically.")
	}
	g.print("periphery not found; installing with Homebrew...")
	if err := g.run([]string{brew, "install", "periphery"}, g.folder); err != nil {
		return "", err
	}
	if found = g.which("periphery", g.folder); found == "" {
		return "", g.fail("Homebrew completed, but periphery is still not available on PATH.")
	}
	return found, nil
}
