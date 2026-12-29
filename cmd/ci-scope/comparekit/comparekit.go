// Package comparekit lends cmd/ci-scope-compare the parts of the run path that it must not write a second time: Go lets
// no other program import cmd/ci-scope/internal.
package comparekit

import (
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/command"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/core"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/protectedfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/server"
)

// Label is the name the Go run path gives a command in its texts.
func Label(argv []string) string { return command.Label(argv) }

// Settings are the server's address, the read token and every secret of this device.
func Settings() (address, token string, secrets []string, err error) {
	settings, secrets, err := core.LoadSettings()
	return settings.URL, settings.ReadToken, append(secrets, settings.ReadToken, settings.AgentToken), err
}

// Canonical is the text a config's digest is made of. The value must come from a decoder with UseNumber.
func Canonical(value any) (string, error) { return server.Canonical(value) }

// Repository is owner/name of a remote's address, "" when it has none.
func Repository(remote string) string { return core.RepositoryFromRemote(remote) }

// Fingerprint is what the server keeps of an approved content.
func Fingerprint(path, content string) string {
	if !utf8.ValidString(content) {
		return protectedfiles.Sum(content)
	}
	return protectedfiles.Fingerprint(path, protectedfiles.NormalizeNewlines(content))
}
