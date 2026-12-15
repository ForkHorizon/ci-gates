// Redacts sensitive values from diagnostic output.
package main

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// logTokenLike is the broad rule for the agent's log tail only, where an unknown secret (the device's
// credential proof, a third-party key) can appear; status output is server data and keeps its names.
var logTokenLike = regexp.MustCompile(`\b[A-Za-z0-9_+/=.-]{32,}\b`)
var credentialField = regexp.MustCompile(`(?i)(["']?[\w.-]*(?:token|password|secret|api[-_]?key|authorization|credential|proof)["']?\s*[:=]\s*)(?:"[^"]*"|'[^']*'|(?:bearer\s+|basic\s+)?[^\s,;}]+)`)
var credentialPrefix = regexp.MustCompile(`(?i)\b(?:bearer\s+|basic\s+|gh[pousr]_|github_pat_|glpat-|xox[abprs]-|sk-)[A-Za-z0-9_+/=.-]+`)

var secretSnapshot struct {
	sync.RWMutex
	values []string
}

func rememberSecrets(secrets []string) func() {
	secretSnapshot.Lock()
	previous := secretSnapshot.values
	secretSnapshot.values = append(append([]string{}, previous...), secrets...)
	secretSnapshot.Unlock()
	return func() {
		secretSnapshot.Lock()
		secretSnapshot.values = previous
		secretSnapshot.Unlock()
	}
}

func configuredSecrets() []string {
	s := []string{os.Getenv("CI_SCOPE_CONFIG_TOKEN"), os.Getenv("CI_SCOPE_AGENT_TOKEN")}
	secretSnapshot.RLock()
	s = append(s, secretSnapshot.values...)
	secretSnapshot.RUnlock()
	if home, e := os.UserHomeDir(); e == nil {
		if d, _, e := readDevice(filepath.Join(home, ".config/ci-scope/device.json")); e == nil {
			s = append(s, stringValue(d["token"]), stringValue(d["agentToken"]))
		}
	}
	return s
}

func maskSecrets(text string, secrets []string) string {
	var forms []string
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		encoded, _ := json.Marshal(secret)
		quoted := strconv.Quote(secret)
		forms = append(forms, secret, string(encoded[1:len(encoded)-1]), quoted[1:len(quoted)-1])
	}
	sort.Slice(forms, func(i, j int) bool { return len(forms[i]) > len(forms[j]) })
	for _, form := range forms {
		text = strings.ReplaceAll(text, form, "[redacted]")
	}
	return text
}
func mustJSON(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return "{}"
	}
	return string(raw)
}
func redact(text string, secrets []string) string {
	return scrubText(text, secrets, "")
}

func scrubValue(value any, secrets []string, head string) any {
	switch v := value.(type) {
	case string:
		return scrubText(v, secrets, head)
	case map[string]any:
		if v == nil {
			return nil
		}
		clean := make(map[string]any, len(v))
		for key, item := range v {
			lower := strings.ToLower(key)
			cleanKey := scrubText(key, secrets, "")
			if credentialKey.MatchString(lower) {
				clean[cleanKey] = "[redacted]"
			} else if key == "id" && validJobIdentity(stringValue(item)) {
				clean[cleanKey] = scrubInstruction(stringValue(item), secrets)
			} else if (key == "headSha" || key == "baseSha" || key == "sha") && headPattern.MatchString(stringValue(item)) {
				clean[cleanKey] = scrubInstruction(stringValue(item), secrets)
			} else {
				clean[cleanKey] = scrubValue(item, secrets, head)
			}
		}
		return clean
	case []any:
		if v == nil {
			return nil
		}
		clean := make([]any, len(v))
		for i, item := range v {
			clean[i] = scrubValue(item, secrets, head)
		}
		return clean
	case []string:
		clean := make([]string, len(v))
		for i, item := range v {
			clean[i] = scrubText(item, secrets, head)
		}
		return clean
	default:
		return value
	}
}

var commitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)
var credentialKey = regexp.MustCompile(`(?i)^(?:[\w.-]*(?:token|password|secret|api[-_]?key|credential|proof)|authorization)$`)

func validJobIdentity(id string) bool {
	parts := strings.Split(id, "~")
	if len(parts) != 4 {
		return false
	}
	repo, err := url.PathUnescape(parts[0])
	pr, numberErr := strconv.Atoi(parts[1])
	return err == nil && numberErr == nil && pr > 0 && repositoryPattern.MatchString(repo) && headPattern.MatchString(parts[2]) && headPattern.MatchString(parts[3])
}

func scrubInstruction(text string, secrets []string) string {
	text = maskSecrets(text, secrets)
	// No credential-prefix rule here: it would rewrite a root such as "Basic Projects" into a command that cannot run.
	return cleanControls(credentialField.ReplaceAllString(text, "${1}[redacted]"))
}

func scrubText(text string, secrets []string, head string) string {
	text = maskSecrets(text, secrets)
	const placeholder = "\x00HEAD\x00"
	if headPattern.MatchString(head) {
		text = strings.ReplaceAll(text, head, placeholder)
	}
	text = credentialField.ReplaceAllString(text, "${1}[redacted]")
	text = credentialPrefix.ReplaceAllString(text, "[redacted]")
	return cleanControls(strings.ReplaceAll(text, placeholder, head))
}

// redactLog also hides long runs that look random (2+ digits and 4+ letters), except commit SHAs.
func redactLog(text string, secrets []string) string {
	return logTokenLike.ReplaceAllStringFunc(redact(text, secrets), redactTokenLike)
}

func redactTokenLike(match string) string {
	if commitSHA.MatchString(match) {
		return match // a commit the agent has to act on, not a secret
	}
	digits, letters := 0, 0
	for _, r := range match {
		if unicode.IsDigit(r) {
			digits++
		} else if unicode.IsLetter(r) {
			letters++
		}
	}
	if digits >= 2 && letters >= 4 {
		return "[redacted]"
	}
	return match
}

func cleanControls(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Cf) {
			return ' '
		}
		return r
	}, text)
}
func oneLine(text string, limit int) string {
	text = redact(text, configuredSecrets())
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > limit && limit > 0 {
		return string(runes[:limit-1]) + "…"
	}
	return text
}
