// The rules of testdata/stubs.json: which call of a tool gets which answer.
package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
)

//go:embed testdata/stubs.json
var builtInStubs []byte

// rule answers the calls whose tool and arguments (joined with spaces) match; the first that does counts.
type rule struct {
	Tool   string `json:"tool"`          // a pattern of the whole name
	Args   string `json:"args"`          // a pattern in the arguments; {gates} is the gates copy
	Except string `json:"not,omitempty"` // a pattern that must not be in them
	Real   bool   `json:"real,omitempty"`
	Stdout string `json:"stdout,omitempty"`
	Exit   int    `json:"exit,omitempty"`
	MiB    int    `json:"floodMiB,omitempty"`
	Hang   int    `json:"hangSeconds,omitempty"` // after the output

	Injected bool `json:"injected,omitempty"` // set for the rules of --inject

	// Write is a file the tool leaves: its path is the first group of the pattern in the arguments.
	Write *struct {
		Path string `json:"path"`
		Text string `json:"text"`
	} `json:"write,omitempty"`
}

// stubRules is stubs.json. Rules marked real come before the injected ones: a gate is no heavy tool.
type stubRules struct {
	Tools      []string          `json:"tools"`
	Real       []rule            `json:"real"`
	Rules      []rule            `json:"rules"`
	Injections map[string][]rule `json:"injections"`
}

func loadStubs(path string) (stubRules, error) {
	raw := builtInStubs
	if path != "" {
		var err error
		if raw, err = os.ReadFile(path); err != nil {
			return stubRules{}, err
		}
	}
	var found stubRules
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&found); err != nil {
		return found, fmt.Errorf("stub rules: %w", err)
	}
	for _, tool := range found.Tools {
		if tool == "" || tool != filepath.Base(tool) || quote(tool) != tool {
			return found, fmt.Errorf("stub rules: %q is no program name", tool)
		}
	}
	all := slices.Concat(found.Real, found.Rules)
	for _, name := range slices.Sorted(maps.Keys(found.Injections)) {
		all = append(all, found.Injections[name]...)
	}
	for _, one := range all {
		if err := one.valid(); err != nil {
			return found, fmt.Errorf("stub rules: %w", err)
		}
	}
	return found, nil
}

func (r rule) valid() error {
	patterns := []string{r.Tool, r.Args, r.Except}
	if r.Write != nil {
		patterns = append(patterns, r.Write.Path)
	}
	for _, pattern := range patterns {
		if _, err := regexp.Compile(pattern); err != nil {
			return err
		}
	}
	return nil
}
