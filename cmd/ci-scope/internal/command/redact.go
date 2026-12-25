// Hides secrets and absolute paths in a text that leaves this machine: Python's _progress.redact.
package command

import (
	"regexp"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

const (
	maxText = 200 // characters of a step or a detail
	space   = `[` + result.Spaces + `]`
	inWord  = `[^` + result.Spaces + `,;]` // of a value or a path: up to a space, a comma or a semicolon
)

// Python's IGNORECASE folds ı and İ into i, Go's does not. Go's \b knows ASCII only, so a secret that touches a letter
// like é is hidden here and not in Python; ſ is an s to both.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:bearer|bas[iıİ]c)` + space + `+[A-Za-zıİ0-9._~+/=-]{8,}`),
	regexp.MustCompile(`(?i)(?:(?-i:ſ)ecret|\b(?:token|secret|password|passwd|credent[iıİ]al|ap[iıİ][_-]?key|access[_-]?key|pr[iıİ]vate[_-]?key))` +
		space + `*[:=]` + space + `*` + inWord + `+`),
	regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16})\b`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`),
	regexp.MustCompile(`(?i)\bhttps?://[^/:@` + result.Spaces + `]+:[^@` + result.Spaces + `]+@`),
}

// The character before a path is part of the match: Go has no look-behind.
var absolutePath = regexp.MustCompile(`(?i)f[iıİ]le:///` + inWord + `+|(^|[^:/` + result.Word + `])/` + inWord + `+|[A-Za-zıİ]:[\\/]` +
	inWord + `+|\\\\` + inWord + `+`)

func redact(text string) string {
	for _, pattern := range secretPatterns {
		text = pattern.ReplaceAllLiteralString(text, "[REDACTED]")
	}
	return result.Head(absolutePath.ReplaceAllString(text, "${1}[REDACTED_PATH]"), maxText)
}
