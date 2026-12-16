// Finds git push and gh pr create/ready in a shell command and the directory each one acted on.
package main

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"
)

// pushScan follows the working directory through a command line and collects where each push acted.
type pushScan struct {
	dir                  string
	found, saved, pushed []string
}

// pushDirectories lists the directory each push or PR command in command acted on: git -C <path> (or --work-tree,
// --git-dir), else the last cd before it, else cwd. "" means the directory cannot be known (a variable, or a
// relative path without cwd).
// background is true when part of the command was sent to the background (it may still be pushing).
func pushDirectories(command, cwd string) (found []string, background bool) {
	scan := &pushScan{dir: absoluteDir("", cwd), found: []string{}}
	commands, background := shellCommands(command)
	for _, words := range commands {
		words, chdir := stripWrappers(words)
		scan.visit(words, chdir)
	}
	return scan.found, background
}

// visit follows one simple command; chdir is a directory a wrapper (env -C) runs only this command in.
func (s *pushScan) visit(words []string, chdir string) {
	if len(words) == 0 {
		return
	}
	dir := s.dir
	if chdir != "" {
		dir = absoluteDir(s.dir, chdir)
	}
	switch filepath.Base(words[0]) {
	case "(":
		s.saved = append(s.saved, s.dir)
	case ")":
		s.dir, s.saved = pop(s.saved, s.dir)
	case "cd":
		s.dir = changeDirectory(s.dir, words[1:])
	case "pushd":
		s.pushed = append(s.pushed, s.dir)
		s.dir = changeDirectory(s.dir, words[1:])
	case "popd":
		s.dir, s.pushed = pop(s.pushed, s.dir)
	case "git":
		if pushDir, ok := gitPushDirectory(words[1:], dir); ok {
			s.found = append(s.found, pushDir)
		}
	case "gh":
		if ghPullRequestCommand(words[1:]) {
			s.found = append(s.found, dir)
		}
	}
}

func pop(stack []string, current string) (string, []string) {
	if len(stack) == 0 {
		return current, stack
	}
	return stack[len(stack)-1], stack[:len(stack)-1]
}

// ghPullRequestCommand: gh pr create|ready for this checkout's branch, not a --dry-run or --undo. One that names
// another pull request, branch or repository (a number, URL, --head, -R) is not counted: the git push before it is.
func ghPullRequestCommand(args []string) bool {
	if len(args) < 2 || args[0] != "pr" || args[1] != "create" && args[1] != "ready" {
		return false
	}
	for _, arg := range args[2:] {
		switch {
		case arg == "--dry-run" || arg == "--undo" || arg == "-R" || arg == "--repo" || strings.HasPrefix(arg, "--repo="):
			return false
		case arg == "-H" || arg == "--head" || strings.HasPrefix(arg, "--head="): // another branch's pull request
			return false
		case args[1] == "ready" && !strings.HasPrefix(arg, "-"): // a number, URL or branch: maybe not this checkout's
			return false
		}
	}
	return true
}

// commandWrappers run the command that follows them, with the options of each that take a value; shell keywords
// start a command too.
var commandWrappers = map[string]string{"env": "-u -C -S --chdir --unset --split-string", "sudo": "-u -g -h -p -C -D -r -t -U -T --chdir", "command": "", "exec": "-a",
	"nohup": "", "time": "", "timeout": "-s -k", "nice": "-n", "ionice": "-c -n -p", "caffeinate": "-t -w",
	"!": "", "{": "", "}": "", "if": "", "then": "", "else": "", "elif": "", "do": "", "while": "", "until": ""}

// stripWrappers drops leading NAME=value words, shell keywords and launchers (env, sudo, timeout 60, ...) with
// their options; chdir is the directory of env -C, which runs only this command there.
func stripWrappers(words []string) (rest []string, chdir string) {
	for len(words) > 0 {
		switch {
		case strings.Contains(words[0], "=") && !strings.HasPrefix(words[0], "=") && !strings.HasPrefix(words[0], "-"):
			words = words[1:]
		case isKey(commandWrappers, words[0]):
			var dir string
			words, dir = skipWrapperOptions(words)
			chdir = cmp.Or(dir, chdir)
		default:
			return words, chdir
		}
	}
	return words, chdir
}

// wrapperChdir names the options that run the command in another directory.
var wrapperChdir = map[string]string{"env": "-C --chdir", "sudo": "-D --chdir"}

// skipWrapperOptions drops one wrapper with its options (and the duration of timeout); dir is the directory
// env -C / --chdir or sudo -D / --chdir runs the command in.
func skipWrapperOptions(words []string) (rest []string, dir string) {
	valued, chdir, wrapper := strings.Fields(commandWrappers[words[0]]), strings.Fields(wrapperChdir[words[0]]), words[0]
	words = words[1:]
	for len(words) > 0 && strings.HasPrefix(words[0], "-") && words[0] != "-" {
		name, value, inline := strings.Cut(words[0], "=")
		switch {
		case inline && slices.Contains(chdir, name):
			dir = value
		case slices.Contains(valued, words[0]) && len(words) > 1:
			if slices.Contains(chdir, words[0]) {
				dir = words[1]
			}
			words = words[1:]
		}
		words = words[1:]
	}
	if wrapper == "timeout" && len(words) > 0 {
		words = words[1:] // the duration
	}
	return words, dir
}

func isKey(m map[string]string, key string) bool { _, ok := m[key]; return ok }

func changeDirectory(dir string, args []string) string {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") && args[0] != "-" {
		done := args[0] == "--"
		args = args[1:]
		if done {
			break
		}
	}
	if len(args) == 0 {
		return homeDir()
	}
	return absoluteDir(dir, args[0])
}

// gitPushDirectory reads git's global options and reports a push that sends commits, with the directory it used.
func gitPushDirectory(args []string, dir string) (string, bool) {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		name, value, inline := strings.Cut(args[0], "=")
		takesValue := name == "-C" || name == "-c" || name == "--git-dir" || name == "--work-tree" || name == "--namespace" || name == "--config-env"
		if takesValue && !inline {
			if len(args) < 2 {
				return "", false
			}
			value, args = args[1], args[1:]
		}
		args = args[1:]
		switch name {
		case "-C", "--work-tree":
			dir = absoluteDir(dir, value)
		case "--git-dir":
			if value = strings.TrimSuffix(value, "/"); filepath.Base(value) == ".git" {
				value = filepath.Dir(value)
			}
			dir = absoluteDir(dir, value)
		}
	}
	if len(args) == 0 || args[0] != "push" || !pushesCommits(args[1:]) {
		return "", false
	}
	return dir, true
}

// pushesCommits is false for a dry run and for pushes that send no commit: --delete, a bare --tags, or only :ref
// deletions.
func pushesCommits(args []string) bool {
	positional, tags := []string{}, false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			positional = append(positional, args[i+1:]...)
			i = len(args)
		case arg == "--dry-run" || arg == "--delete":
			return false
		case arg == "--tags":
			tags = true
		case arg == "-o" || arg == "--push-option" || arg == "--repo" || arg == "--receive-pack" || arg == "--exec":
			i++
		case strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--"):
			flags, value, option := strings.Cut(arg[1:], "o") // -o<value>: the rest of the word is its value
			if option && value == "" {
				i++
			}
			if strings.ContainsAny(flags, "nd") {
				return false
			}
		case !strings.HasPrefix(arg, "-"):
			positional = append(positional, arg)
		}
	}
	if len(positional) < 2 {
		return !tags
	}
	for i := 1; i < len(positional); i++ {
		refspec := strings.TrimPrefix(positional[i], "+")
		_, dst, _ := strings.Cut(refspec, ":")
		switch {
		case positional[i] == "tag": // "tag <name>" pushes a tag, not a branch ("+tag" is a branch named tag)
			i++
			continue
		case strings.HasPrefix(dst, "refs/tags/"), strings.HasPrefix(refspec, "refs/tags/") && dst == "":
			continue // a tag to a tag; to a bare name it may update the remote's branch of that name
		}
		if refspec == ":" || !strings.HasPrefix(refspec, ":") { // ":" pushes the matching branches
			return true
		}
	}
	return false
}

// maxPathLength caps a followed directory: longer is no checkout, and the cap keeps long cd chains linear.
const maxPathLength = 4096

// absoluteDir resolves path against base; ~ is the home directory. Unknown values give "".
func absoluteDir(base, path string) string {
	var dir string
	switch {
	case path == "" || path == "-" || len(path) > maxPathLength:
		return ""
	case path == "~" || strings.HasPrefix(path, "~/"):
		dir = filepath.Join(homeDir(), strings.TrimPrefix(path, "~"))
	case filepath.IsAbs(path):
		dir = filepath.Clean(path)
	case base == "":
		return ""
	default:
		dir = filepath.Join(base, path)
	}
	if len(dir) > maxPathLength {
		return ""
	}
	return dir
}
