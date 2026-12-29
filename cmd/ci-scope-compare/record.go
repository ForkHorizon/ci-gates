// `record`: what the server says of a repository, saved for later runs. The token stays in this process.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/comparekit"
)

const (
	tokenHeader = "x-ci-scope-config-token"
	api         = "/api/ci/v2"
	maxReply    = 2_000_000
)

// replies are the three reads of a run: the file each is saved in and its address.
var replies = []struct{ file, path string }{
	{"config.json", api + "/projects/config"},
	{"baseline.json", api + "/projects/baseline"},
	{"test-approved.json", api + "/changes/test-approved"},
}

var slug = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*/[A-Za-z0-9_-][A-Za-z0-9_.-]*$`)

func recordCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("ci-scope-compare record", flag.ContinueOnError)
	flags.SetOutput(stderr)
	repository := flags.String("repository", "", "owner/name (required)")
	out := flags.String("out", "", "folder of the fixtures; the replies go to <out>/<name> (required)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 || *out == "" || !slug.MatchString(*repository) {
		return errors.New("record needs --repository OWNER/NAME and --out DIR, and nothing else")
	}
	address, token, secrets, err := comparekit.Settings()
	if err != nil {
		return err
	}
	saved := map[string][]byte{}
	for _, reply := range replies {
		raw, err := read(ctx, address+reply.path+"?repository="+url.QueryEscape(*repository), token)
		if err == nil {
			err = clean(raw, secrets)
		}
		if err != nil { // never with a text of the server: it may hold the token
			return fmt.Errorf("%s of %s: %w", strings.TrimSuffix(reply.file, ".json"), *repository, err)
		}
		saved[reply.file] = raw
	}
	if err := digestHolds(saved["config.json"]); err != nil {
		return err
	}
	_, name, _ := strings.Cut(*repository, "/")
	folder := filepath.Join(*out, name)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	for file, raw := range saved { // nothing is written before all three are good
		if err := os.WriteFile(filepath.Join(folder, file), raw, 0o600); err != nil {
			return err
		}
	}
	_, _ = fmt.Fprintf(stdout, "recorded %s in %s\n", *repository, folder)
	return nil
}

func read(ctx context.Context, address, token string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errors.New("the server's address is malformed")
	}
	request.Header.Set(tokenHeader, token)
	request.Header.Set("accept", "application/json")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return nil, errors.New("cannot reach the CI Scope server")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the server answered %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxReply+1))
	if err != nil || len(raw) > maxReply {
		return nil, errors.New("the reply is cut off or too long")
	}
	return raw, nil
}

// clean refuses a reply that is no JSON object or repeats a secret, however it is escaped.
func clean(raw []byte, secrets []string) error {
	value, err := decode(raw)
	if err != nil {
		return errors.New("the reply is not JSON")
	}
	if _, object := value.(map[string]any); !object {
		return errors.New("the reply is not a JSON object")
	}
	for _, secret := range secrets {
		if secret != "" && (bytes.Contains(raw, []byte(secret)) || holds(value, secret)) {
			return errors.New("the reply repeats a token of this device; nothing is saved")
		}
	}
	return nil
}

func holds(value any, secret string) bool {
	switch v := value.(type) {
	case string:
		return strings.Contains(v, secret)
	case []any:
		for _, item := range v {
			if holds(item, secret) {
				return true
			}
		}
	case map[string]any:
		for key, item := range v {
			if strings.Contains(key, secret) || holds(item, secret) {
				return true
			}
		}
	}
	return false
}

func digestHolds(raw []byte) error {
	value, err := decode(raw)
	if err != nil {
		return err
	}
	reply, _ := value.(map[string]any)
	sum, err := digest(reply["config"])
	if err == nil && sum != reply["digest"] {
		err = errors.New("the config digest does not match; nothing is saved")
	}
	return err
}

func digest(config any) (string, error) {
	text, err := comparekit.Canonical(config)
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:]), err
}

// decode reads one JSON value with its numbers as they are written.
func decode(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("more than one JSON value")
	}
	return value, nil
}
