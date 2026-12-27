// The rules by file ending.
package textforbidden

import (
	"regexp"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

type rule struct {
	id      string
	pattern *regexp.Regexp
	message string
}

const (
	emptyCatch = "no-empty-catch"
	emptyPass  = "no-broad-except-pass"
)

var script = []rule{
	{"no-any", result.Pattern(`:{s}*any{>}|{<}as{s}+any{>}|<any>`), "avoid explicit any"},
	{"no-ts-ignore", result.Pattern(`@ts-(?:ignore|nocheck)`), "avoid TypeScript checking suppression"},
	{"no-eslint-disable", result.Pattern(`eslint-disable{>}`), "eslint-disable needs a reason"},
	{emptyCatch, result.Pattern(`catch(?:{s}*\([^)]*\))?{s}*\{{s}*\}`), "catch block must handle or explain the error"},
}

var yaml = []rule{
	{
		"no-hosted-runner", result.Pattern(`^(?:[^#]*[^#{W}])?(?:ubuntu|macos|windows)-(?:latest{>}|{d})`),
		"GitHub Actions is not used: CI Scope is the only check; remove this workflow",
	},
	{
		"no-pull-request-target", result.Pattern(`^(?:[^#]*[^#{W}])?pull_request_target{>}`),
		"pull_request_target runs pull-request code with secrets",
	},
}

var rules = map[string][]rule{
	".ts": script, ".tsx": script, ".js": script, ".jsx": script, ".mjs": script,
	".yml": yaml, ".yaml": yaml,
	".swift": {
		{"no-try-bang", result.Pattern(`{<}try!`), "avoid forced try"},
		{"no-force-cast", result.Pattern(`{<}as!`), "avoid forced casts"},
		{"no-swiftlint-disable", result.Pattern(`swiftlint:disable{>}`), "swiftlint:disable needs a reason"},
		{emptyCatch, result.Pattern(`catch{s}*\{{s}*\}`), "catch block must handle or explain the error"},
	},
	".rs": {
		{
			"no-lint-suppression", result.Pattern(`#!?\[(?:[^\]]*[^\]{W}])?(?:allow|expect){s}*\(`),
			"lint suppression attributes need an allow marker and reason",
		},
		{
			"no-rustfmt-skip", result.Pattern(`{<}rustfmt::skip{>}|#!?\[rustfmt::skip`),
			"rustfmt::skip needs an allow marker and reason",
		},
	},
	".go": {
		{
			"no-ignored-error",
			result.Pattern(`_{s}*={s}*err{>}|_{s}*={s}*(?:os\.(?:Chdir|Mkdir|MkdirAll|Remove|RemoveAll|WriteFile)|json\.Unmarshal){s}*\(`),
			"do not discard a known error result",
		},
		{"no-nolint", result.Pattern(`//{s}*nolint{>}`), "nolint needs an allow marker and reason"},
	},
	".py": {
		{"no-type-ignore", result.Pattern(`#{s}*type:{s}*ignore{>}`), "type: ignore needs an allow marker and reason"},
		{"no-noqa", result.Pattern(`#{s}*noqa{>}`), "noqa needs an allow marker and reason"},
		{"bare-except", result.Pattern(`^{s}*except{s}*:`), "catch a specific exception"},
		{
			emptyPass, result.Pattern(`^{s}*except{s}+(?:Exception|BaseException|[^:]+){s}*:{s}*pass{s}*(?:#.*)?$`),
			"do not silently ignore an exception",
		},
	},
}

var (
	marker      = result.Pattern(`allow-([a-z][a-z0-9-]*):{s}*(.*)`)
	openCatch   = result.Pattern(`{<}catch(?:{s}*\([^)]*\))?{s}*\{{s}*$`)
	exceptAlone = result.Pattern(`^except(?:{s}+(?:Exception|BaseException|[^:]+))?{s}*:{s}*$`)
	passAlone   = result.Pattern(`^pass(?:{s}+#.*)?$`)
)
