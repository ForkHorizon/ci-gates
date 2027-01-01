// The hook entries: which ones are ours, and a settings document with ours put in or taken out.
package agenthooks

import (
	"errors"
	"slices"
	"strings"
)

func handler(command string) *object {
	return new(object).set("type", "command").set("command", command)
}

// group is one entry of an event with a single handler; matcher "" leaves the matcher out.
func group(matcher string, hook *object) []any {
	entry := new(object)
	if matcher != "" {
		entry.set("matcher", matcher)
	}
	return []any{entry.set("hooks", []any{hook})}
}

func claudeHooks(cli string) *object {
	// Claude Code accepts asyncRewake on PostToolUseFailure too (checked in a real session).
	pushed := handler(shellQuote(cli)+" hook pushed --agent claude").set("asyncRewake", true).set("timeout", integer("3600"))
	return new(object).
		set("PostToolUse", group("Bash", pushed)).
		set("PostToolUseFailure", group("Bash", pushed)).
		set("Stop", group("", handler(shellQuote(cli)+" hook stop --agent claude")))
}

func codexHooks(cli string) *object {
	return new(object).
		set("PostToolUse", group("Bash", handler(shellQuote(cli)+" hook pushed --agent codex"))).
		set("Stop", group("", handler(shellQuote(cli)+" hook stop --agent codex")))
}

// managed are the events we write; an entry of ours elsewhere was put there by hand and is left alone.
var managed = []string{"PostToolUse", "PostToolUseFailure", "Stop"}

// ours reports whether a handler is exactly `<absolute path>/ci-scope hook {pushed|stop} --agent {claude|codex}
// [--record-only]`, from any hooks folder: an entry of an earlier install with another folder is found too, and a
// longer command is not.
func ours(hook any) bool {
	entry, _ := hook.(*object)
	command, _ := entry.get("command").(string)
	words, _ := splitWords(command) // none when the quoting is broken
	if n := len(words); n > 0 && words[n-1] == "--record-only" {
		words = words[:n-1]
	}
	return len(words) == 5 &&
		strings.HasPrefix(words[0], "/") && baseName(words[0]) == "ci-scope" &&
		words[1] == "hook" && (words[2] == "pushed" || words[2] == "stop") &&
		words[3] == "--agent" && (words[4] == "claude" || words[4] == "codex")
}

// withoutOurs is an event's groups minus our handlers; a group left empty only because ours went is dropped. place is
// how many kept groups come before the first dropped one, all of them when none was dropped.
func withoutOurs(groups []any) (kept []any, place int) {
	place = -1
	for _, entry := range groups {
		fields, _ := entry.(*object)
		handlers, ok := fields.get("hooks").([]any)
		if !ok {
			kept = append(kept, entry)
			continue
		}
		rest := slices.DeleteFunc(slices.Clone(handlers), ours)
		switch {
		case len(rest) == len(handlers):
			kept = append(kept, entry)
		case len(rest) > 0:
			kept = append(kept, fields.clone().set("hooks", rest))
		case place < 0:
			place = len(kept)
		}
	}
	if place < 0 {
		place = len(kept)
	}
	return kept, place
}

// mergeHooks removes every handler of ours, then puts wanted where ours were (else last: Codex keys its trust by
// position). Everything else stays as it is, and so does document.
func mergeHooks(document, wanted *object) (*object, error) {
	hooks, ok := document.get("hooks").(*object)
	if !ok && document.has("hooks") {
		return nil, errors.New("its hooks are not an object of lists")
	}
	merged, places := new(object), map[string]int{}
	for _, event := range hooks.names() {
		groups, ok := hooks.get(event).([]any)
		if !ok {
			return nil, errors.New("its hooks are not an object of lists")
		}
		rest := groups
		if slices.Contains(managed, event) {
			rest, places[event] = withoutOurs(groups)
		}
		if len(rest) > 0 || len(groups) == 0 || wanted.has(event) {
			merged.set(event, rest)
		}
	}
	for _, event := range wanted.names() {
		rest, _ := merged.get(event).([]any)
		added, _ := wanted.get(event).([]any)
		merged.set(event, slices.Insert(slices.Clone(rest), places[event], added...))
	}
	result := document.clone()
	if len(merged.names()) > 0 || (document.has("hooks") && len(hooks.names()) == 0) {
		return result.set("hooks", merged), nil
	}
	return result.remove("hooks"), nil
}
