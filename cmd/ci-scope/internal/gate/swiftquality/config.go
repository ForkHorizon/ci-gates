// The settings of the gate: the defaults, and what the project's file says instead.
package swiftquality

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"
)

var defaultIgnore = []any{
	".git", ".svn", ".hg", ".build", ".dart_tool", ".gradle", ".next", ".nuxt", ".pytest_cache", ".tox", ".venv",
	"DerivedData", "Pods", "bin", "build", "coverage", "dist", "node_modules", "obj", "out", "target", "vendor",
	"*.designer.swift", "*.generated.*", "*.g.swift", "*.gen.*", "*.snap", "*.snapshot",
}

func defaultConfig() *object {
	config := &object{}
	for _, entry := range []struct {
		name  string
		value any
	}{
		{"ignore", defaultIgnore},
		{"xcode_workspace", ""},
		{"xcode_project", ""},
		{"xcode_scheme", ""},
		{"xcode_destination", "generic/platform=macOS"},
		{"xcode_configuration", "Debug"},
		{"swift_format_config", ".swift-format"},
		{"fallback_swift_format_config", ".ci-scope-swift-format.json"},
		{"dead_code_enabled", true},
		{"dead_code_install_periphery", true},
		{"periphery_arguments", []any{}},
	} {
		config.set(entry.name, entry.value)
	}
	return config
}

// loadConfig reads the file; one that is not there changes nothing. A file it cannot use ends the gate.
func (g *gate) loadConfig(path string) error {
	g.config = defaultConfig()
	if exists(path) {
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !utf8.Valid(raw) {
			return fmt.Errorf("%s is not UTF-8", path)
		}
		value, err := parseJSON(newlines(string(raw)))
		var invalid syntaxError
		if errors.As(err, &invalid) {
			return g.configError(path, "Invalid JSON config: "+err.Error())
		}
		if err != nil {
			return err
		}
		loaded, isObject := value.(*object)
		if !isObject {
			return g.configError(path, "Swift quality gate config must be a JSON object.")
		}
		for _, name := range loaded.names {
			g.config.set(name, loaded.values[name])
		}
	}
	for _, name := range []string{"ignore", "periphery_arguments"} {
		items, err := list(g.config.values[name])
		if err != nil {
			return fmt.Errorf("%s in %s: %w", name, path, err)
		}
		g.config.set(name, items)
	}
	return nil
}

func (g *gate) configError(path, message string) error {
	shown := path
	if relative, inside := relativeTo(g.folder, realPath("/", path)); inside {
		shown = relative
	}
	g.print("::error file=" + shown + ",line=1,title=invalid_config::" + escapeMessage(message))
	return exit(2)
}

// setting is the text of a setting, "" when it is empty, null, false or zero.
func (g *gate) setting(name string) string {
	if value := g.config.values[name]; truth(value) {
		return text(value)
	}
	return ""
}

// stripped is setting without the space around it.
func (g *gate) stripped(name string) string { return strip(g.setting(name)) }

// newlines reads a text as Python does, where every kind of line end is "\n".
func newlines(text string) string {
	return strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
}
