// Fingerprints of protected files. The server (CI-Scope-Web protected-files-contract.ts) and the Python run path
// (scripts/ci_policy/protected_files.py) compute the same ones.
package protectedfiles

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// Fingerprint covers the part of a file that decides how it is checked: the whole text for most files.
func Fingerprint(name, content string) string { return Sum(scope(name, content)) }

// ContentFingerprint covers the whole text, line endings aside: an approval of a runner config change is tied to it.
// Bytes that are not UTF-8 have no line endings to put aside.
func ContentFingerprint(content string) string {
	if utf8.ValidString(content) {
		content = NormalizeNewlines(content)
	}
	return Sum(content)
}

// Sum is the SHA-256 of the content's bytes, in hex.
func Sum(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// NormalizeNewlines turns "\r\n" and a lone "\r" into "\n", as Python does when it reads text.
func NormalizeNewlines(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

// lastPart is the text after the last slash: "" for "package.json/", which is no package.json in Python either.
func lastPart(name string) string { return name[strings.LastIndexByte(name, '/')+1:] }

func scope(name, content string) string {
	switch lastPart(name) {
	case "Cargo.toml":
		return tomlScope(content, cargoLintPath)
	case "pyproject.toml":
		return tomlScope(content, pythonToolPath)
	case "package.json":
		return packageJSONScope(content)
	case "Cargo.lock":
		return sortedLines(lineSources(content, cargoSource))
	case "uv.lock":
		return sortedLines(lineSources(content, uvSource))
	}
	if isLockFile(name) {
		return sortedLines(urlSources(content))
	}
	return content
}

func isLockFile(name string) bool {
	switch lastPart(name) {
	case "Cargo.lock", "uv.lock", "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock":
		return true
	}
	return false
}

const addressEnd = `[^` + result.Spaces + `"',)}\]]+`

var (
	cargoSource = regexp.MustCompile(`^source = "(.*)"[` + result.Spaces + `]*$`)
	uvSource    = regexp.MustCompile(`^source = (\{.*\})[` + result.Spaces + `]*$`)
	fragment    = regexp.MustCompile(`#[0-9A-Za-z]{7,64}`)
	address     = regexp.MustCompile(`(?:git\+)?(?:https?|ssh|git|file)://` + addressEnd + `|github:` + addressEnd)
	webAddress  = regexp.MustCompile(`^(https?://[^/]+)/(.*)$`)
	tarball     = regexp.MustCompile(`\.(?:tgz|tar\.gz|zip)$`)
)

func sortedLines(found []string) string {
	slices.Sort(found)
	return strings.Join(slices.Compact(found), "\n")
}

func lineSources(content string, pattern *regexp.Regexp) []string {
	var found []string
	for line := range strings.SplitSeq(content, "\n") {
		if match := pattern.FindStringSubmatch(line); match != nil {
			found = append(found, fragment.ReplaceAllString(match[1], ""))
		}
	}
	return found
}

// urlSources are the origins of downloaded archives, and the whole address of anything else (a git repository).
func urlSources(content string) []string {
	var found []string
	for _, match := range address.FindAllString(content, -1) {
		bare, _, _ := strings.Cut(match, "#")
		if web := webAddress.FindStringSubmatch(bare); web != nil && tarball.MatchString(web[2]) {
			bare = web[1]
		}
		found = append(found, bare)
	}
	return found
}
