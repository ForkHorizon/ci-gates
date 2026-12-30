// File contents before and after the change, their fingerprints and approvals.
package testprotection

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"unicode/utf8"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gate/protectedfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
)

// Item is one file a request to the owner lists. The JSON is the server's contract.
type Item struct {
	Path        string  `json:"path"`
	Kind        string  `json:"kind"` // modified, deleted or added
	Fingerprint *string `json:"fingerprint"`
	Previous    *string `json:"previous"`
}

func allApproved(items []Item, approved []gate.File) bool {
	for _, item := range items {
		if !isApproved(approved, item.Path, item.Fingerprint) {
			return false
		}
	}
	return true
}

// isApproved: an approval without a fingerprint is one of a deletion.
func isApproved(approved []gate.File, path string, fingerprint *string) bool {
	return slices.ContainsFunc(approved, func(file gate.File) bool {
		if file.Path != path || file.Fingerprint == nil || fingerprint == nil {
			return file.Path == path && file.Fingerprint == fingerprint
		}
		return *file.Fingerprint == *fingerprint
	})
}

// item describes one side or both sides of a change; kind.old and kind.new are "" where the file does not exist.
func (s Scan) item(ctx context.Context, kind change) (Item, error) {
	item := Item{Path: kind.new, Kind: kind.status}
	if kind.old != "" {
		item.Path = kind.old
		content, found, err := gitfiles.At(s.Changes.Old()).File(ctx, s.Root, kind.old)
		if err != nil {
			return Item{}, err
		}
		item.Previous = fingerprint(kind.old, content, found)
	}
	if kind.new != "" {
		content, err := s.now(ctx, kind.new)
		if err != nil {
			return Item{}, err
		}
		item.Fingerprint = fingerprint(kind.new, content, true)
	}
	return item, nil
}

// fingerprint covers a text as the server fingerprints it, and every byte of a file that is not UTF-8: read as text,
// two different images can look the same, and approving one would approve the other.
func fingerprint(path, content string, found bool) *string {
	if !found {
		return nil
	}
	sum := protectedfiles.Sum(content)
	if utf8.ValidString(content) {
		sum = protectedfiles.Fingerprint(path, protectedfiles.NormalizeNewlines(content))
	}
	return &sum
}

// now is a changed file as the change leaves it. Git listed it, so one that is not there is an error and no empty file.
func (s Scan) now(ctx context.Context, path string) (string, error) {
	tree, err := s.after()
	if err != nil {
		return "", err
	}
	content, found, err := tree.File(ctx, s.Root, path)
	if err == nil && !found {
		err = fmt.Errorf("git lists %s as changed but does not have it", path)
	}
	return content, err
}

// configApproved needs an approval of the whole content: a protected fingerprint can leave out what changed (a
// Cargo.toml's covers lint settings only, not [[test]]).
func (s Scan) configApproved(ctx context.Context, path string) (bool, error) {
	content, err := s.now(ctx, path)
	if err != nil {
		return false, err
	}
	sum := protectedfiles.ContentFingerprint(content)
	return isApproved(s.ConfigApproved, path, &sum), nil
}

// differs compares what `read` takes from the file before and after the change. A link and a file that is not UTF-8
// cannot be read, so any change of them counts.
func (s Scan) differs(ctx context.Context, file change, read func(content string) any) (bool, error) {
	if file.link {
		return true, nil
	}
	before, _, err := gitfiles.At(s.Changes.Old()).File(ctx, s.Root, file.old)
	if err != nil {
		return false, err
	}
	after, err := s.now(ctx, file.new)
	if err != nil {
		return false, err
	}
	if !utf8.ValidString(before) || !utf8.ValidString(after) {
		return before != after, nil
	}
	return !reflect.DeepEqual(read(before), read(after)), nil
}

// unread is the text of a file that could not be read; it is never equal to anything read from one.
type unread string

// packageTestScript is the whole text when it is no JSON this reader takes: what it runs is then unknown.
func packageTestScript(content string) any {
	parsed, err := protectedfiles.DecodeJSON(content)
	if err != nil || protectedfiles.HalfSurrogate(content) {
		return unread(content)
	}
	document, _ := parsed.(map[string]any)
	scripts, _ := document["scripts"].(map[string]any)
	return scripts["test"]
}
