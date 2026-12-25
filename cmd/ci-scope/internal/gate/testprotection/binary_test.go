// Files that are not UTF-8: CI once failed every pull request with an image, since git's output was read as text.
package testprotection

import (
	"testing"
)

// Images without a NUL byte: git shows their lines, as it does for a text in another encoding. Read as text, all of
// them are the same: every byte that is not UTF-8 becomes the same character.
const (
	oldImage   = "\x89PNG\r\n\x1a\n\xff"
	newImage   = "\x89PNG\r\n\x1a\n\xfe"
	otherImage = "\x89PNG\r\n\x1a\n\xfd"
	realImage  = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\xff" // with one, git calls it a binary file
)

func imageRepo(t *testing.T) repo {
	return newRepo(t, map[string]string{"tests/old.png": oldImage, "Makefile": "test:\n", "app.py": "x = 1\n"})
}

func TestABinaryFileOutsideTheTestsGivesNoFinding(t *testing.T) {
	t.Parallel()
	for _, image := range []string{newImage, realImage} {
		r := imageRepo(t)
		r.write("logo.png", image)
		if items := r.wantRules(r.committed()); items != nil {
			t.Errorf("asks the owner about %+v", items)
		}
		if code, stdout, stderr := r.run("--git-mode", "committed", "--base", "base"); code != 0 || stdout+stderr != "" {
			t.Errorf("exit %d: %q %q", code, stdout, stderr)
		}
	}
}

func TestANewBinaryTestFileIsAllowed(t *testing.T) {
	t.Parallel()
	r := imageRepo(t)
	r.write("tests/new.png", newImage)
	r.wantRules(r.worktree())
	r.wantRules(r.committed())
}

func TestAnEditOfABinaryTestFileIsClearedOnlyByItsOwnApproval(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		edit  func(r repo, image string)
		rule  string
		kinds []string
	}{
		"changed": {func(r repo, image string) { r.write("tests/old.png", image) }, "tests/old.png test-modified", []string{"modified"}},
		"renamed": {func(r repo, _ string) { r.git("mv", "tests/old.png", "tests/new.png") }, "tests/old.png test-renamed", []string{"deleted", "added"}},
		"deleted": {func(r repo, _ string) { r.remove("tests/old.png") }, "tests/old.png test-deleted", []string{"deleted"}},
	} {
		for _, image := range []string{newImage, realImage} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				r := imageRepo(t)
				test.edit(r, image)
				inHook := r.wantRules(r.worktree(), test.rule)
				scan := r.committed()
				items := r.wantRules(scan, test.rule)
				if len(items) != len(test.kinds) || len(inHook) != len(items) {
					t.Fatalf("items %+v, in the hook %+v", items, inHook)
				}
				for index, item := range items {
					if item.Kind != test.kinds[index] || (item.Fingerprint == nil) != (item.Kind == "deleted") {
						t.Errorf("item %+v", item)
					}
					if !allApproved([]Item{item}, approve(inHook[index])) {
						t.Errorf("the hook asks for %+v, CI checks %+v", inHook[index], item)
					}
				}
				scan.Approved = approve(items...)
				r.wantRules(scan)
				for index := range scan.Approved { // the same edit, with another image
					scan.Approved[index].Fingerprint = fingerprint("tests/old.png", otherImage, true)
				}
				r.wantRules(scan, test.rule)
			})
		}
	}
}

func TestDifferentBinaryFilesHaveDifferentFingerprints(t *testing.T) {
	t.Parallel()
	seen := map[string]string{}
	for _, image := range []string{oldImage, newImage, otherImage, realImage, "\x89PNG\n\x1a\n\xff", "\ufffdPNG\n\x1a\n\ufffd"} {
		sum := *fingerprint("tests/a.png", image, true)
		if other, taken := seen[sum]; taken {
			t.Errorf("%q and %q have one fingerprint", image, other)
		}
		seen[sum] = image
	}
}

func TestAChangedMakefileNextToAnAddedImageIsStillReported(t *testing.T) {
	t.Parallel()
	r := imageRepo(t)
	r.write("logo.png", newImage)
	r.write("Makefile", "test:\n\ttrue\n")
	r.wantRules(r.committed(), "Makefile runner-config-changed")
}

func TestARunnerConfigThatIsNotUTF8IsReportedAndClearedOnlyByItsBytes(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"Makefile", "Cargo.toml", "package.json"} {
		r := newRepo(t, map[string]string{path: "\xff"})
		r.write(path, "\xfe")
		rule := map[string]string{"Cargo.toml": "test-build-config-changed"}[path]
		if rule == "" {
			rule = "runner-config-changed"
		}
		r.wantRules(r.worktree(), path+" "+rule)
		scan := r.committed()
		r.wantRules(scan, path+" "+rule)
		scan.ConfigApproved = approve(Item{Path: path, Fingerprint: fingerprint("x", "\xfd", true)})
		r.wantRules(scan, path+" "+rule)
		scan.ConfigApproved = approve(Item{Path: path, Fingerprint: fingerprint("x", "\xfe", true)})
		r.wantRules(scan)
	}
}

func TestASkipMarkerInATestOfAnotherEncodingIsFound(t *testing.T) {
	t.Parallel()
	r := newRepo(t, map[string]string{"tests/a.test.js": "// caf\xe9\nit('a', () => {});\n"})
	r.write("tests/a.test.js", "// caf\xe9\nit('a', () => {});\nit.skip('\xe9', () => {});\n") // allow-skip: rule fixture
	r.wantRules(r.worktree(), "tests/a.test.js:3 test-skip-added")
	r.wantRules(r.committed(), "tests/a.test.js:3 test-skip-added")
}
