// What the gates that print one finding per line have in common.
package gate

import (
	"iter"
	"path"
	"strings"

	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/gitfiles"
	"github.com/ForkHorizon/ci-gates/cmd/ci-scope/internal/result"
)

// Found is the result of a gate with these finding lines, made as from the output of a command. With an error the check
// fails, whatever was found.
func Found(id string, findings []string, err error) result.Result {
	switch {
	case err != nil:
		return result.CheckResult(id, 2, id+": "+strings.ToValidUTF8(err.Error(), "\ufffd")+"\n", result.TestCount{}, "")
	case len(findings) == 0:
		return result.CheckResult(id, 0, "", result.TestCount{}, "")
	}
	return result.CheckResult(id, 1, Output(findings), result.TestCount{}, id)
}

// Output is what is kept of the output of a command that printed these lines.
func Output(findings []string) string {
	return result.Tail(strings.ToValidUTF8(strings.Join(findings, "\n")+"\n", "\ufffd"), result.MaxOutput)
}

// Each gives the files one by one and reports about 20 times on the way how many are done.
func (in Input) Each(step string, files []gitfiles.File) iter.Seq[gitfiles.File] {
	return func(yield func(gitfiles.File) bool) {
		every := max(1, len(files)/20)
		for at, file := range files {
			if number := at + 1; number == 1 || number%every == 0 || number == len(files) {
				in.Activity(map[string]any{"step": step, "current": number, "total": len(files), "detail": path.Base(file.Name)})
			}
			if !yield(file) {
				return
			}
		}
	}
}
