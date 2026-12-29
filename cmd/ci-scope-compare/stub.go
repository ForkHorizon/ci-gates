// The stand-ins for the heavy tools: each call is logged and answered by a rule of testdata/stubs.json.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// orders is what the stand-ins of one slot read: they get it by its path, as a run may clean its environment.
type orders struct {
	Rules  []rule            `json:"rules"`
	Real   map[string]string `json:"real"` // the program behind a tool
	Gates  string            `json:"gates"`
	Log    string            `json:"log"`
	Side   string            `json:"side"`   // see slot.current
	Within string            `json:"within"` // a rule writes nowhere else
}

// call is one logged start of a tool.
type call struct {
	Tool string            `json:"tool"`
	Args []string          `json:"args"`
	Dir  string            `json:"dir"`
	Env  map[string]string `json:"env,omitempty"`

	Injected bool `json:"injected,omitempty"` // by the rule of --inject
}

// injectedCall is in the line of such a call, and in no argument: there the quotes are escaped.
const injectedCall = `,"injected":true}`

// The rest of the environment is the same for both, or like PATH only for this tool. The token is no secret here: it is
// the fake one, and which commands get it is worth a comparison. So is what git told the hook.
var (
	setByRun = regexp.MustCompile(`^(?:CI_SCOPE_\w+|CARGO_TERM_\w+|PYTEST_ADDOPTS|PYTHONPATH|GIT_\w+)$`)
	ownNames = regexp.MustCompile(`^(?:` + strings.Join(namesOf(neutral), "|") + `)$`)
)

// stub is `ci-scope-compare stub <orders> <tool> <arguments>`.
func stub(args []string, stdout, stderr io.Writer) int {
	code, err := play(args, stdout)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ci-scope-compare stub: %s\n", err)
		return 125
	}
	return code
}

func play(args []string, stdout io.Writer) (int, error) {
	if len(args) < 2 {
		return 0, errors.New("needs its orders and a tool")
	}
	raw, err := os.ReadFile(args[0])
	if err != nil {
		return 0, err
	}
	var given orders
	if err := json.Unmarshal(raw, &given); err != nil {
		return 0, err
	}
	tool, rest := args[1], args[2:]
	found := given.rule(tool, strings.Join(rest, " "))
	side, err := os.ReadFile(given.Side)
	if err != nil {
		return 0, errors.New("the side that started this is over")
	}
	if err := given.log(call{Tool: tool, Args: rest, Injected: found.Injected}); err != nil {
		return 0, err
	}
	if found.Real {
		program := given.Real[tool]
		if program == "" {
			return 0, fmt.Errorf("there is no real %s", tool)
		}
		return 0, syscall.Exec(program, append([]string{program}, rest...), os.Environ())
	}
	code, err := found.answer(given.Within, strings.Join(rest, " "), stdout)
	for end := time.Now().Add(time.Duration(found.Hang) * time.Second); err == nil && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if now, gone := os.ReadFile(given.Side); gone != nil || !bytes.Equal(now, side) {
			return 0, errors.New("the side that started this is over")
		}
	}
	return code, err
}

func (o orders) rule(tool, args string) rule {
	for _, one := range o.Rules {
		in := func(pattern, text string) bool {
			return regexp.MustCompile(strings.ReplaceAll(pattern, "{gates}", regexp.QuoteMeta(o.Gates))).MatchString(text)
		}
		if in("^(?:"+one.Tool+")$", tool) && in(one.Args, args) && (one.Except == "" || !in(one.Except, args)) {
			return one
		}
	}
	return rule{}
}

// namesOf are the names of these variables.
func namesOf(entries []string) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name, _, _ := strings.Cut(entry, "=")
		names = append(names, name)
	}
	return names
}

func (o orders) log(made call) error {
	folder, err := os.Getwd()
	if err != nil {
		return err
	}
	made.Dir, made.Env = folder, map[string]string{}
	for _, entry := range os.Environ() {
		name, value, _ := strings.Cut(entry, "=")
		if setByRun.MatchString(name) && !ownNames.MatchString(name) {
			made.Env[name] = value
		}
	}
	file, err := os.OpenFile(o.Log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(compact(made) + "\n") // one write: checks run at the same time
	return errors.Join(err, file.Close())
}

func (r rule) answer(within, args string, stdout io.Writer) (int, error) {
	if r.Write != nil {
		if named := regexp.MustCompile(r.Write.Path).FindStringSubmatch(args); len(named) > 1 {
			path := filepath.Clean(strings.Trim(named[1], `'"`))
			if !strings.HasPrefix(path, within+"/") {
				return 0, fmt.Errorf("%s is outside of this comparison", path)
			}
			if err := os.WriteFile(path, []byte(r.Write.Text), 0o600); err != nil {
				return 0, err
			}
		}
	}
	if _, err := io.WriteString(stdout, r.Stdout); err != nil {
		return 0, err
	}
	line := []byte(strings.Repeat("flood ", 170) + "end\n") // 1 KiB
	for range r.MiB * 1024 {
		if _, err := stdout.Write(line); err != nil {
			return 0, err
		}
	}
	return r.Exit, nil
}
