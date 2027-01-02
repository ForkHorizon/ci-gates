// The python3 that the check of a version starts for the gates that are still Python.
package upgrade

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// interpreter asks a python3 for its own path, as what is on PATH may be a script that picks one, and whether it is recent
// enough for the checks. The path is "" when it does not work.
func interpreter(ctx context.Context, name string) (path string, recent bool) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	output, err := exec.CommandContext(ctx, name, "-c", "import sys; print(sys.version_info >= (3, 11)); print(sys.executable)").Output()
	answer, path, _ := strings.Cut(strings.TrimSpace(string(output)), "\n")
	if err != nil || !filepath.IsAbs(path) {
		return "", false
	}
	return path, answer == "True"
}

// linkPython puts a link to the python3 that is on PATH now into the folder of a version, as an app that commits has
// another PATH. An upgrade may have such a short PATH itself: an old python3 there does not take the place of a recent one
// that this version or the installed one is linked to. What it returns is a warning, or "".
func (s store) linkPython(ctx context.Context, version string) (string, error) {
	program, recent := interpreter(ctx, "python3")
	warning := ""
	if !recent {
		found := "no working python3 is on PATH"
		if program != "" {
			found = program + " is older than Python 3.11"
		}
		warning = "\nwarning: " + found + ", which some checks need; put a newer python3 on PATH and upgrade again"
		if linked := s.recentLink(ctx, version); linked != "" {
			program, warning = linked, "\nwarning: "+found+"; the checks go on with "+linked
		}
	}
	if program == "" {
		return warning, nil
	}
	return warning, hookSet{"python3": {link: program}}.put(version, "python3")
}

// recentLink is where the python3 of this version or of the installed one leads, if that still works and is recent.
func (s store) recentLink(ctx context.Context, version string) string {
	folders := []string{version}
	if installed, err := filepath.EvalSymlinks(filepath.Join(s.hooks, "ci-scope")); err == nil {
		folders = append(folders, filepath.Dir(installed))
	}
	for _, folder := range folders {
		link := filepath.Join(folder, "python3")
		target, err := os.Readlink(link)
		if err != nil || !filepath.IsAbs(target) {
			continue
		}
		if _, recent := interpreter(ctx, link); recent {
			return target
		}
	}
	return ""
}
