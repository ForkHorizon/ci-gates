// Holds everything that differs between Claude Code and Codex hooks: input fields and output shapes.
package hook

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
)

// hookInput is what both hooks read from the client's JSON on stdin.
type hookInput struct {
	sessionID, cwd, toolName, command string
	background                        bool // Claude Code's run_in_background: the command may still be running
	// backgroundOutput is the output file of a command Claude Code moved to the background after its timeout.
	backgroundOutput string
}

var hookClients = map[string]bool{"claude": true, "codex": true}

// parseHookInput reads the fields both clients send (session_id, cwd, tool_name, tool_input.command).
// stop_hook_active is ignored on purpose: the per-target block counter is the only loop bound.
func parseHookInput(raw []byte) (hookInput, bool) {
	var data map[string]any
	if json.Unmarshal(raw, &data) != nil || data == nil {
		return hookInput{}, false
	}
	input := hookInput{sessionID: core.StringValue(data["session_id"]), cwd: core.StringValue(data["cwd"]), toolName: core.StringValue(data["tool_name"])}
	tool, _ := data["tool_input"].(map[string]any)
	input.background = core.BoolValue(tool["run_in_background"])
	// A Bash command Claude Code runs in the background (its timeout, run_in_background, Ctrl+B): the result names
	// the task and its output file.
	if response, _ := data["tool_response"].(map[string]any); core.StringValue(response["backgroundTaskId"]) != "" {
		input.background = true
		if path := core.StringValue(response["backgroundOutputPath"]); filepath.IsAbs(path) {
			input.backgroundOutput = path
		}
	}
	switch command := tool["command"].(type) {
	case string:
		input.command = command
	case []any:
		input.command = argvCommand(command)
	}
	return input, true
}

// argvCommand reads a command sent as argv: ["bash", "-lc", "<script>"] gives the script, other lists their words.
func argvCommand(argv []any) string {
	words := []string{}
	for _, word := range argv {
		text, ok := word.(string)
		if !ok {
			return ""
		}
		words = append(words, text)
	}
	if len(words) == 3 && (words[1] == "-c" || words[1] == "-lc") {
		return words[2]
	}
	for i, word := range words {
		words[i] = core.ShellQuote(word)
	}
	return strings.Join(words, " ")
}

// hookWakes tells whether the client can wake an idle session from a background hook (Claude Code's asyncRewake).
func hookWakes(client string) bool { return client == "claude" }

// writeStopBlock keeps the agent working: both clients read {"decision":"block","reason":...} from a Stop hook.
func writeStopBlock(out io.Writer, reason string) {
	_, _ = fmt.Fprintln(out, core.MustJSON(map[string]any{"decision": "block", "reason": reason}))
}

// writeStopNote lets the turn end with a line for the transcript (Codex needs JSON, not plain text, on stdout).
func writeStopNote(out io.Writer, note string) {
	_, _ = fmt.Fprintln(out, core.MustJSON(map[string]any{"systemMessage": note}))
}

// writeWake hands the verdict to an asyncRewake hook: exit code 2 with the text on stderr wakes the session.
func writeWake(errOut io.Writer, text string) int {
	_, _ = io.WriteString(errOut, strings.TrimRight(text, "\n")+"\n")
	return 2
}
