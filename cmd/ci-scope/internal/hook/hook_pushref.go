// Reads the local branch a git push names, so the target is what was pushed even if the checkout moved after it.
package hook

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

// pushedBranches are the local branches the refspecs of git push arguments (after "push") name, in order; "HEAD"
// stands for the checked-out branch (no refspec, or HEAD as the source). Tags and deletions name none.
func pushedBranches(args []string) []string {
	positional := []string{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			positional = append(positional, args[i+1:]...)
			i = len(args)
		case arg == "-o" || arg == "--push-option" || arg == "--repo" || arg == "--receive-pack" || arg == "--exec":
			i++
		case strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--"):
			if _, value, option := strings.Cut(arg[1:], "o"); option && value == "" {
				i++ // -o <value>
			}
		case !strings.HasPrefix(arg, "-"):
			positional = append(positional, arg)
		}
	}
	if len(positional) < 2 {
		return []string{"HEAD"}
	}
	branches := []string{}
	for i := 1; i < len(positional); i++ { // positional[0] is the remote
		if positional[i] == "tag" { // "tag <name>"
			i++
			continue
		}
		source, _, _ := strings.Cut(strings.TrimPrefix(positional[i], "+"), ":")
		switch {
		case source == "@":
			branches = append(branches, "HEAD")
		case source != "" && !strings.HasPrefix(source, "refs/tags/"):
			branches = append(branches, strings.TrimPrefix(source, "refs/heads/"))
		}
	}
	return branches
}

// namedTarget picks the branch a directory's pushes sent, from the names they gave ("HEAD" with the moves after
// it: the branch checked out then): HEAD's own branch when it was named or nothing was (as before), else the last
// name that is a local branch, with its commit; "" for HEAD.
func namedTarget(root, current string, names []string, since time.Time) (branch, head string) {
	heads := lazyHeads(root)
	kept := []string{}
	for _, name := range names {
		if moved, ok := strings.CutPrefix(name, "HEAD\x00"); ok {
			parts := strings.Split(moved, "\x00")
			before, err := strconv.Atoi(parts[0])
			if name, ok = headAtPush(root, parts[1:], before, heads, since); err != nil || !ok {
				continue
			}
		}
		kept = append(kept, name)
	}
	if len(kept) == 0 || slices.Contains(kept, "HEAD") || slices.Contains(kept, current) {
		return "", ""
	}
	for i := len(kept) - 1; i >= 0; i-- {
		if head := heads()[kept[i]]; head != "" {
			return kept[i], head
		}
	}
	return "", ""
}

func lazyHeads(root string) func() map[string]string {
	var heads map[string]string
	return func() map[string]string {
		if heads == nil {
			heads = branchHeads(root)
		}
		return heads
	}
}

// headAtPush is the branch a push of HEAD sent, given the command's checkout moves in its directory (">name" a move
// to name, "" unknown; "+name" a new branch at HEAD; "?name" a branch or files; "!" no checkout entry), before
// of them ahead of the push: "HEAD" when none came after it, else the branch the move after it left from, read from
// the HEAD reflog when the entries this command wrote are exactly the moves; refused when they are not, unless only
// new branches at HEAD's commit came after it ("HEAD").
func headAtPush(root string, moves []string, before int, heads func() map[string]string, since time.Time) (string, bool) {
	kept, at, created, after := []string{}, 0, true, false
	for i, move := range moves {
		switch {
		case move[0] == '!' && i >= before && !after:
			return "", false // HEAD moved after the push without an entry: the next entry's A is not what was pushed
		case move[0] == '!' || move[0] == '?' && heads()[move[1:]] == "": // "?": a checkout of files
			continue
		case move[0] == '?':
			move = ">" + move[1:]
		}
		if i < before {
			at++
		} else {
			created, after = created && move[0] == '+', true
		}
		kept = append(kept, move)
	}
	if at == len(kept) {
		return "HEAD", true
	}
	if from, ok := reflogFrom(root, kept, at, since); ok {
		return from, true
	}
	return "HEAD", created // new branches only: HEAD's commit is the one pushed unless a commit followed them
}

// reflogFrom matches moves to the "checkout: moving from A to B" entries root's HEAD reflog got after since (the
// command's start): as many as the moves, each B the name its move gave. It returns the A of moves[at]. Refused
// when the count differs: a switch that failed or was skipped writes none, an alias or another session writes one
// the scan did not see.
func reflogFrom(root string, moves []string, at int, since time.Time) (string, bool) {
	if since.IsZero() {
		return "", false
	}
	out, err := core.Git(root, "reflog", "show", "-n", "200", "--date=unix", "--format=%gd%x00%gs", "HEAD")
	if err != nil {
		return "", false
	}
	type step struct{ from, to string }
	steps := []step{} // newest first
	for _, line := range strings.Split(out, "\n") {
		selector, subject, _ := strings.Cut(line, "\x00")
		_, when, _ := strings.Cut(strings.TrimSuffix(selector, "}"), "@{")
		if seconds, err := strconv.ParseInt(when, 10, 64); err != nil || seconds <= since.Unix() {
			break // written before the command (same second: unknown, so not counted, and the count fails)
		}
		if rest, ok := strings.CutPrefix(subject, "checkout: moving from "); ok {
			from, to, _ := strings.Cut(rest, " to ")
			steps = append(steps, step{from, to})
		}
	}
	if len(steps) != len(moves) {
		return "", false
	}
	for i, move := range moves { // oldest first
		if steps[len(moves)-1-i].to != move[1:] { // ">" (unknown) never matches: if it wrote nothing, an unseen entry would fill in
			return "", false
		}
	}
	return steps[len(moves)-1-at].from, true
}

// commandStart is when the session's previous Bash command ended (this hook ran then), and records now for the
// next one: zero for the session's first command.
func commandStart(session string, now time.Time) time.Time {
	path := filepath.Join(sessionsDir(), session+".ended")
	start := time.Time{}
	if data, err := os.ReadFile(path); err == nil {
		if ms, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err == nil {
			start = time.UnixMilli(ms)
		}
	}
	if err := os.MkdirAll(sessionsDir(), 0o700); err != nil {
		return start
	}
	if err := os.WriteFile(path, []byte(strconv.FormatInt(now.UnixMilli(), 10)), 0o600); err != nil {
		return start // the next command reads an older start: more entries than moves, so it refuses
	}
	return start
}

// branchHeads maps each local branch of root to its commit, in one git call. Names are compared exactly afterwards:
// feature~1 or feature@{u} are no branch, nor Feature on a case-insensitive disk.
func branchHeads(root string) map[string]string {
	heads := map[string]string{}
	out, err := core.Git(root, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/")
	if err != nil {
		return heads
	}
	for _, line := range strings.Split(out, "\n") {
		if head, ref, _ := strings.Cut(line, " "); core.HeadPattern.MatchString(head) {
			heads[strings.TrimPrefix(ref, "refs/heads/")] = head
		}
	}
	return heads
}

// branchMove describes how git switch/checkout args move HEAD: ">name" to name ("" when the command does not say:
// "-", @{-N}), "+name" a new branch at HEAD, "?name" a checkout of a branch or of files; "" when HEAD's branch stays
// (files) or the move is not counted (--detach alone: its entry goes to "HEAD", the count differs and it refuses).
func branchMove(args []string) string {
	if args[0] != "switch" && args[0] != "checkout" {
		return ""
	}
	creates, definite, track, positional := false, false, false, []string{}
	for _, arg := range args[1:] {
		switch {
		case arg == "--" || arg == "-p" || arg == "--patch" || strings.HasPrefix(arg, "--pathspec-from-file"):
			return "" // files
		case slices.Contains([]string{"-c", "-C", "-b", "-B", "--create", "--force-create"}, arg):
			creates = true
		case len(arg) > 2 && slices.Contains([]string{"-c", "-C", "-b", "-B"}, arg[:2]): // -bname
			creates, positional = true, append(positional, arg[2:])
		case arg == "-t" || strings.HasPrefix(arg, "--track"):
			definite, track = true, true
		case arg == "--detach":
			definite = true
		case arg == "-" || !strings.HasPrefix(arg, "-"):
			positional = append(positional, arg)
		}
	}
	switch {
	case len(positional) == 0 || !creates && args[0] == "checkout" && !definite && len(positional) > 1:
		return "" // several names: files of a branch
	case creates && len(positional) == 1:
		return "+" + positional[0]
	case creates: // a start point after the new name
		return ">" + positional[0]
	case positional[0] == "-" || strings.HasPrefix(positional[0], "@{-"):
		return ">"
	case track: // -t origin/x makes and checks out x
		_, name, _ := strings.Cut(positional[0], "/")
		return ">" + name
	case args[0] == "switch" || definite:
		return ">" + positional[0]
	}
	return "?" + positional[0]
}

// movesUnseen: git moves HEAD without a checkout entry (rebase onto a named branch, branch -m of the current one).
func movesUnseen(args []string) bool {
	switch args[0] {
	case "branch":
		return slices.ContainsFunc(args[1:], func(a string) bool { return a == "--move" || a == "-m" || a == "-M" })
	case "rebase":
		positional, root := 0, false
		for i := 1; i < len(args); i++ {
			switch {
			case slices.Contains([]string{"--onto", "-s", "--strategy", "-X", "--strategy-option", "-x", "--exec"}, args[i]):
				i++
			case args[i] == "--root":
				root = true
			case !strings.HasPrefix(args[i], "-"):
				positional++
			}
		}
		return positional >= 2 || root && positional >= 1
	}
	return false
}

// definesFunction: "f()", "f ( )" (a "(" command right before a ")" one) or "function f".
func definesFunction(commands [][]string) bool {
	for i, words := range commands {
		if len(words) > 0 && (words[0] == "function" || words[0] == "(" && i+1 < len(commands) &&
			len(commands[i+1]) > 0 && commands[i+1][0] == ")") {
			return true
		}
	}
	return false
}
