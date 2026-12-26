// The config files of code-linter and duplicate-blocks, written as Python's json.dumps writes them.
package checkspec

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf16"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

var linterExtensions = []string{
	".cs", ".go", ".java", ".js", ".jsx", ".kt", ".kts", ".php", ".py", ".rb", ".rs", ".swift", ".ts", ".tsx",
}

var linterIgnore = []string{
	".ci-gates", ".git", ".svn", ".hg", ".build", ".dart_tool", ".gradle", ".next", ".nuxt", ".pytest_cache", ".tox",
	".venv", "DerivedData", "Pods", "bin", "build", "coverage", "dist", "node_modules", "obj", "out", "target", "vendor",
	"*.designer.cs", "*.generated.*", "*.g.cs", "*.g.swift", "*.gen.*", "*.min.js", "*.pb.*", "*.snap", "*.snapshot",
}

type linterConfig struct {
	MaxFileLines      json.Number `json:"max_file_lines"`
	MaxFunctionLines  json.Number `json:"max_function_lines"`
	MaxNestingDepth   json.Number `json:"max_nesting_depth"`
	MaxParameters     json.Number `json:"max_parameters"`
	MaxCommentLines   int         `json:"max_comment_lines"`
	MaxTypesPerFile   int         `json:"max_types_per_file"`
	IncludeExtensions []string    `json:"include_extensions"`
	Ignore            []string    `json:"ignore"`
	LanguageOverrides struct{}    `json:"language_overrides"`
}

func (c linterConfig) text() (string, error) {
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	err := encoder.Encode(c)
	return ascii(out.String()), err
}

func duplicatesConfig(ignored []string) string {
	quoted := make([]string, 0, len(ignored))
	for _, pattern := range ignored {
		quoted = append(quoted, result.Quote(pattern))
	}
	return ascii(`{"exclude": [` + strings.Join(quoted, ", ") + "]}\n")
}

// ascii escapes the rest of a JSON text as Python's ensure_ascii does.
func ascii(text string) string {
	var out strings.Builder
	for _, r := range text {
		if r < 0x7f {
			out.WriteRune(r)
			continue
		}
		for _, unit := range utf16.Encode([]rune{r}) {
			_, _ = fmt.Fprintf(&out, `\u%04x`, unit)
		}
	}
	return out.String()
}
