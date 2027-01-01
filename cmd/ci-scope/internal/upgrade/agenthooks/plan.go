// The plan: every file change, decided before the first write so that a refusal leaves all files as they were.
package agenthooks

import (
	"fmt"
	"os"
	"syscall"
)

// Change is one file to write. Path is where the bytes go: the target when the client's file is a symlink.
type Change struct {
	Path, New string
	Old       string // what the file holds now; "" when Existed is false
	Existed   bool
}

// Plan is what Prepare decided. Nothing is written before Apply.
type Plan struct {
	changes []Change
	skipped []string
	disk    disk
}

// Changes lists what Apply would write, in its order.
func (p *Plan) Changes() []Change { return p.changes }

func (p *Plan) addSettings(path string, wanted *object) error {
	path = linkTarget(path)
	old, existed, err := readText(path)
	if err != nil {
		return err
	}
	document := new(object)
	if existed {
		value, err := decodeJSON(old)
		if err != nil {
			return fmt.Errorf("%s is not valid JSON (%w); not changing anything", path, err)
		}
		var ok bool
		if document, ok = value.(*object); !ok {
			return fmt.Errorf("%s is not a JSON object; not changing anything", path)
		}
	}
	merged, err := mergeHooks(document, wanted)
	if err != nil {
		return fmt.Errorf("%s: %w; not changing anything", path, err)
	}
	if equal(merged, document) {
		return nil
	}
	return p.add(Change{Path: path, Old: old, Existed: existed, New: encodeJSON(merged)})
}

func (p *Plan) addBlock(path, body string) error {
	path = linkTarget(path)
	old, existed, err := readText(path)
	if err != nil {
		return err
	}
	if !existed && body == "" {
		return nil
	}
	text, err := setBlock(old, body)
	if err == nil {
		err = p.add(Change{Path: path, Old: old, Existed: existed, New: text})
	}
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func (p *Plan) add(change Change) error {
	if change.Existed && change.Old == change.New {
		return nil
	}
	// fail now, not halfway through the writes: half of a surrogate pair is valid JSON but no UTF-8
	if err := checkEncodable(change.New); err != nil {
		return fmt.Errorf("%s: cannot write it as UTF-8 (%w); not changing anything", change.Path, err)
	}
	// the backup, the temporary file and the rename all need the folder; the file itself too when it exists
	if !writable(parent(change.Path)) || (exists(change.Path) && !writable(change.Path)) {
		return fmt.Errorf("%s is read-only; not changing anything", change.Path)
	}
	p.changes = append(p.changes, change)
	return nil
}

// Apply writes the plan: it checks that no file changed since Prepare, puts every backup on disk, then replaces the
// files one by one.
func (p *Plan) Apply() error {
	for _, change := range p.changes {
		text, existed, err := readText(change.Path)
		if err != nil {
			return err
		}
		if text != change.Old || existed != change.Existed { // another program's change would be lost
			return fmt.Errorf("%s changed after it was checked; it was left as it is, run the installer again", change.Path)
		}
	}
	stamp := p.disk.now().Format("20060102-150405")
	for _, change := range p.changes {
		if !change.Existed {
			continue
		}
		if err := p.disk.backup(change.Path, stamp); err != nil {
			return err
		}
	}
	for _, change := range p.changes {
		if err := p.disk.write(change.Path, change.New); err != nil {
			return err
		}
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func isFolder(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func writable(path string) bool {
	const writeAccess = 2 // W_OK
	return syscall.Access(path, writeAccess) == nil
}
