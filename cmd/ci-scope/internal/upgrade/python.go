// The python3 that the check of a version starts for the gates that are still Python.
package upgrade

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// linkPython puts a link to the python3 that is on PATH now beside the binary, as an app that commits has another PATH.
// The interpreter names itself: what is on PATH may be a script that picks one. What it returns is a warning, or "".
func (s store) linkPython(ctx context.Context, sha string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	output, err := exec.CommandContext(ctx, "python3", "-c", "import sys; print(sys.version_info >= (3, 11)); print(sys.executable)").Output()
	recent, program, _ := strings.Cut(strings.TrimSpace(string(output)), "\n")
	if err != nil || !filepath.IsAbs(program) {
		return "\nwarning: no working python3 on PATH; the checks that are still Python need 3.11 or newer", nil
	}
	if err := (hookSet{"python3": {link: program}}).put(filepath.Dir(s.binary(sha)), "python3"); err != nil {
		return "", err
	}
	if recent != "True" {
		return fmt.Sprintf("\nwarning: %s is older than Python 3.11, which some checks need; put a newer python3 on PATH and upgrade again", program), nil
	}
	return "", nil
}
