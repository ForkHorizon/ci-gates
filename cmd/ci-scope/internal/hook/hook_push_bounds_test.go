// Tests that chains of replaced targets and many pushes in one command stay bounded.
package hook

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestReplacedTargetsChainIsBounded(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	base := repoTarget("/r", time.Unix(1_800_000_000, 0))
	for i := range 12 {
		next := onBranch(base, "", strings.Repeat(string("0123456789ab"[i]), 40))
		next.PushedAt += int64(i)
		if err := updateSession(sid, func(c []sessionTarget) []sessionTarget { return recordTarget(c, next) }); err != nil {
			t.Fatal(err)
		}
	}
	depth := 0
	for p := readSession(sid)[0].Previous; p != nil; p = p.Previous {
		depth++
	}
	if depth != maxPrevious {
		t.Fatalf("depth %d, want %d", depth, maxPrevious)
	}
}

func TestManyPushesInOneCommandAreBounded(t *testing.T) {
	dirs := []string{"/a", "/b", "/a"}
	for i := range 40 {
		dirs = append(dirs, "/x"+strings.Repeat("y", i))
	}
	got := lastDistinct(append(dirs, "/a"), maxPushDirectories)
	if len(got) != maxPushDirectories || got[len(got)-1] != "/a" || slices.Contains(got, "/b") {
		t.Fatalf("got %q", got)
	}
	if got := lastDistinct([]string{"/a", "/b", "/a"}, maxPushDirectories); !reflect.DeepEqual(got, []string{"/b", "/a"}) {
		t.Fatalf("order: %q", got)
	}
}

func TestRepeatedPushesInOneCommandRecordOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, _ := pushedRepo(t, t.TempDir(), true)
	command := strings.Repeat("git -C "+root+" push; ", 300)
	started := time.Now()
	if code := runHookPushed("codex", false, pushedInput(command, "/"), newFakeHook(nil).env(), &bytes.Buffer{}); code != 0 || len(readSession(sid)) != 1 {
		t.Fatalf("code=%d session=%+v", code, readSession(sid))
	}
	if took := time.Since(started); took > 3*time.Second {
		t.Fatalf("took %s", took)
	}
}
