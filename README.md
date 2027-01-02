# ci-gates

> **Part of [CI Scope](https://forkhorizon.com/ci-scope).** These are the checks the CI Scope agent runs on each pull
> request. They are pinned by commit SHA so the same change always gets the same result. Status: working prototype,
> designed for and used on self-hosted macOS runners; other platforms are not covered yet. A license
> has not been chosen yet, so all rights are reserved until one is added. Questions or interest in collaborating:
> [forkhorizon.com/ci-scope](https://forkhorizon.com/ci-scope). The macOS app and agent live in
> [`ForkHorizon/CI-Scope`](https://github.com/ForkHorizon/CI-Scope); the control plane is private for now.
>
> Older planning notes and reports are kept in [`docs/history/`](docs/history/); they may be out of date.

The CI Scope agent runs these checks on each pull request through
`scripts/ci_scope_cli.py`, from a ci-gates checkout pinned by commit SHA. Each
project picks its checks in `.ci-scope.json`; there are no reusable GitHub
Actions workflows any more.

## Checks

| Check id | What it checks |
|---|---|
| `code-linter` | Dependency-free structure checks for 21 mapped language/config families plus `.gitignore`: file ≤ 300 lines, function ≤ 50 lines, control-flow nesting ≤ 4, parameters ≤ 5, prose comment block ≤ 5 lines, doc-comment block ≤ 50 lines, top-level types per file ≤ 2, plus syntax and lexical block-balance checks. YAML and `.gitignore` receive syntax-only policy checks; YAML mappings also reject duplicate keys. Blank lines inside a comment run do not reset its limit; recognized SPDX/license headers have a bounded allowance of 30 lines under the default policy. |
| `swift-compile` | Project compiles; fails on critical warnings (Swift 6 concurrency, Sendable, data races). |
| `swift-quality` | Build, `swift-format lint --strict`, dead code via Periphery. |
| `web-quality`, `web-test` | TS/JS: `tsc --noEmit`, ESLint (if the repo has a config), dead code + unused deps via knip, copy-paste via jscpd; tests. |
| `python-quality`, `python-pytest` | Ruff lint (strict fallback config in `configs/ruff-strict.toml`) and `ruff format --check`; pytest. |
| `go-quality` | `go vet`, `gofmt -l`, `golangci-lint run`. |
| `rust-quality` | Rust lint and format checks. |
| `forbidden-constructs`, `duplicate-blocks` | See below. |
| `file-roles`, `agent-docs-stable`, `test-protection` | Repository policy checks. |
| `project-tests` | The project's own test command. It sees `CI_SCOPE_BASE_SHA` and `CI_SCOPE_HEAD_SHA`, the commits being checked (for example `scripts/check-version.sh bump "$CI_SCOPE_BASE_SHA"`). |
| `slop-review` | **Advisory, non-blocking.** Sends each changed file's diff to a local Ollama model to flag semantic AI-slop that linters miss, with a 3-vote adversarial refutation pass. Never affects the verdict. |

Per-repo tuning stays in the project via config files:
`.code-linter.json`, `.swift-compile-gate.json`,
`.swift-quality-gate.json`. See each script's `DEFAULT_CONFIG` in
[scripts/](scripts/) for the available keys.

The Code Linter uses `.code-linter.json` by default and fails if that file is
missing. Its config is strictly validated. Unsupported
extensions, unknown keys, empty extension lists, non-positive limits, and
malformed language overrides fail the job. Limits are bounded and blanket
source ignores such as `*.py` are rejected. Changing the config
forces an all-files structure scan. The gate does not replace a
compiler, type checker, security scanner, or tests; use the language-specific
quality checks alongside it.

The local `.ci-scope.json` runner also accepts `forbidden-constructs` and
`duplicate-blocks`. Both default to `mode: "new"`, scanning added lines in a
worktree or commit range. The first checks TypeScript, Swift, Go, and Python
for selected unsafe constructs; an exception needs a nearby
`allow-<rule-id>: reason` comment. The second hashes normalized windows of 10
significant lines and reports copies found elsewhere. Optional project
overrides live in `.forbidden-constructs.json` and `.duplicate-blocks.json`.

Coverage gaps are accounted for separately. The default `coverage_mode` is
`report`: tracked files in ignored source directories, excluded supported
extensions, and recognized unsupported code/config surfaces are listed as
warnings instead of disappearing silently. Set `"coverage_mode":
"strict"` to fail on any unapproved gap. Intentional exclusions for surfaces
that still need a dedicated analyzer must be documented with a pattern and
reason, for example:

```json
{
  "coverage_mode": "strict",
  "coverage_exceptions": [
    {
      "pattern": "vendor/",
      "reason": "third-party dependency mirrored from upstream"
    },
    {
      "pattern": ".github/workflows/",
      "reason": "validated by actionlint in the workflow gate"
    }
  ]
}
```

The coverage inventory recognizes common C/C++, Objective-C, Dart, Scala,
shell, SQL, build, web, serialization, and workflow/configuration surfaces.
C/C++, Objective-C, Dart, Scala, and Groovy/Gradle now use the existing
brace-based structural checks; JSON and TOML use standard-library syntax
parsers, Bash-compatible shell files use native `bash -n` plus structural
checks, and YAML workflows/configuration use dependency-free lexical checks.
`.gitignore` receives policy-pattern checks. Other recognized surfaces remain
explicit gaps, and unknown UTF-8 text files are reported too; binary files and
clearly documentary files such as Markdown are excluded from that inventory.
Strict mode never approves an ignored or excluded extension that already has
structural support; this prevents a self-declared generated/vendor exception
from hiding handwritten code. Such files must be scanned or removed from the
policy gap before release.

Function detection is dependency-free and best-effort lexical analysis, not a
full parser for every supported language. Keep language-specific quality gates
enabled when complete grammar coverage is required.

This repository also checks itself on every pull request, merge-queue run, and
push to `main`. The self-check executes the scripts from the exact revision
being reviewed, runs the full unit-test suite, applies the default Code Linter
policy, checks Ruff lint/format, and validates its own workflow files. The public
`scripts/code-linter.py` entry point remains stable; its implementation is split
across the small modules in `scripts/code_linter/`.

When a check fails, `scripts/explain-failure.py` sends the log tail and diff
summary to the local Ollama and writes a "Why this failed" analysis. Advisory
only: it never changes the verdict and silently skips if Ollama is unreachable.

## `ci-scope`: the check of a commit, for AI agents

`scripts/install_hooks.py` builds the Go CLI into `~/.config/ci-scope/hooks/ci-scope` (and links it from `~/.local/bin` when that
folder exists and the name is free) beside the existing `ci-scope-check`. Go must be installed when hooks are installed.

To upgrade, check out the wanted commit in `~/.ci-scope/gates` and run `~/.config/ci-scope/hooks/ci-scope upgrade` (the first
time, in that copy: `go run ./cmd/ci-scope upgrade`). It builds `~/.ci-scope/bin/<commit>/ci-scope`, unless that exists, and makes
the git hooks, `ci-scope` and `ci-scope-check` use it. `--gates DIR` builds from another copy. It refuses a copy with changes that
are not committed, and never overwrites a file that CI Scope did not write. Five versions are kept, always with the one in use,
the one a rollback needs and the one the agent is pinned to. The `python3` on PATH at that moment is linked beside the binary for the
checks that are still Python (they need 3.11), as an app that commits has a shorter PATH; one that is too old does not replace a
link to a recent one.

To roll back, run `ci-scope upgrade --rollback`: it puts the four previous files back exactly as they were, and a second one goes
forward again. When the installed binary is broken, any `~/.ci-scope/bin/<commit>/ci-scope upgrade --rollback` does the same. An
upgrade or a rollback that was killed or failed leaves hooks that work; run the command again, or `--rollback`.

Without a `ci-scope` the hooks run `ci-scope-check`; without either they run no check, say so and let the commit pass. When
`~/.ci-scope/bin` was deleted, or only the `ci-scope` link, every commit is refused and the message names the repair: the upgrade from the copy with
`go run`, as above.

`ci-scope` reads the CI Scope server only, never
GitHub. Common flags: `--root <checkout>` (default: the current directory), `--repository owner/name`, `--head
<full sha>`, `--json`. The first line is always `CI Scope: <STATE> — <detail>`, the last one `next: <what to do>`.

`scripts/install_hooks.py --agents` also registers `ci-scope hook pushed` and `ci-scope hook stop` in
`~/.claude/settings.json` and `~/.codex/hooks.json` (by absolute path, merged with what is there, after a timestamped
backup) and adds a marked instruction block to `~/.claude/CLAUDE.md` and `~/.codex/AGENTS.md`. A client whose folder
is missing is skipped; invalid JSON, a read-only file or `CODEX_HOME` / `CLAUDE_CONFIG_DIR` pointing elsewhere make it
refuse and change nothing. `--agents --uninstall` removes our entries and block and keeps the files. Codex runs the new
hooks only after you trust them in `/hooks`.

The git pre-push hook runs every check of the project. A push of tags only runs the fast checks: no branch changes, and
a project test that wants a version greater than `main`'s can never pass on a release tag of `main`.

| Command | What it does | Status |
|---|---|---|
| `ci-scope status` | Print the state of the check once | available |
| `ci-scope wait [--timeout 540]` | Block until a final state or the timeout | available |
| `ci-scope rerun` / `ci-scope cancel` | Restart or cancel the check (needs `agentToken`) | available |
| `ci-scope doctor [--restart-agent]` | Inspect the Mac agent and optionally restart it if offline; report leftover processes of tests and checks | available |
| `ci-scope hook stop\|pushed [--agent claude\|codex]` | Hook entry points (installed into the clients by task 07) | available |
| `ci-scope check` | The run path in Go (see "Go run path layout"); the git hooks run it, the agent still runs `scripts/ci_scope_cli.py` | available |
| `ci-scope upgrade [--gates DIR]` / `ci-scope upgrade --rollback` | Install the version checked out in the ci-gates copy; put the previous one back | available |
| `ci-scope hook premerge` | Refuse a merge until `PASSED` | not yet |
| `ci-scope bind`, `review --local`, `answer`, `evidence add` | Review engine | not yet |
| `ci-scope connect` | Ask the owner to connect a repository | not yet |

| State | Exit code |
|---|---|
| `PASSED` | 0 |
| `FAILED`, `ENVIRONMENT-ERROR`, `CANCELLED`, `REJECTED`, `REVIEW` | 1 |
| `ERROR` (usage, setup or server error) | 2 |
| `QUEUED`, `RUNNING`, `AGENT-OFFLINE` | 3 |
| `NEEDS-OWNER` | 4 |
| `NOT-TRACKED` | 5 |
| `INCOMPLETE` | 6 |

`NEEDS-OWNER` means the owner's approval is all that is known to be missing. When a check that approval cannot clear has failed
too (a workflow file, a test), the state is `FAILED` and the `next:` line names the check to fix first.

`wait` polls every 3 seconds and prints changes to progress. Give the Bash tool a timeout of 600000 ms
when running it. It reports a final verdict within 5 seconds when server reads are prompt; slow server
responses can extend that time. A wait that times out exits 3. Use `--json` to receive one object at the end
of the wait.

`rerun` and `cancel` use the agent token in `~/.config/ci-scope/device.json` (or
`CI_SCOPE_AGENT_TOKEN`). An accepted action exits 0. Its first line tells you whether a job was requeued,
asked to stop, or already in the requested state.

`doctor` reports the last contact, launchd state, and up to 20 redacted lines from the agent error log.
A restart requires an installed LaunchAgent and a heartbeat older than 120 seconds or 45 seconds of
confirmed absent contact. Continuing server errors prevent a restart.

When the Mac paused CI Scope on purpose (the lid is closed, the battery is low, it is too hot, it went to sleep), the
server reports it in `agentPause`. A queued check is then `QUEUED — waiting for the Mac: <reason> since <age>`, never
`AGENT-OFFLINE`; `doctor` reports `PASSED` while launchd shows the agent running (else `AGENT-OFFLINE`: the pause may be
stale), and neither `wait` nor `doctor --restart-agent` restarts the agent. `--json`
carries `agentPause` (`null` when there is none or the server is too old to send it).

It also reports leftover processes: those of the current user that launchd adopted (parent pid 1), that used more than
10 minutes of CPU time, and whose working folder or command line is inside `~/.cache/ci-scope-worktrees`, the agent's
`gate-workspaces`, its `/tmp/ci-scope-job-*` folders or a Go test folder in a temp folder. Each line has the pid, age,
CPU time, folder, short command (other arguments are left out, they can hold tokens) and the `kill` command; `--json`
lists them in `leftoverProcesses` (`null` when they could not be checked). `doctor` never stops a process, and the
state and exit code stay those of the agent. Look at CPU time, not at `%cpu`: a script that keeps exec-ing itself shows 0.0.

### Hooks: `ci-scope hook pushed` and `ci-scope hook stop`

Both read the client's hook JSON on stdin; `--agent claude` (default) or `--agent codex` picks the client. A
session only cares about checks it pushed: `~/.cache/ci-scope/sessions/<session id>.json` lists them (repository
root, `origin` slug, branch, head, push time, block count); files older than 7 days are deleted.

- `hook pushed` (PostToolUse, and PostToolUseFailure in Claude Code, on Bash) records every `git push`,
  `gh pr create` and `gh pr ready` in the command, also in `&&` / `;` chains, with `git -C <path>` or a leading
  `cd <path> &&` (not `--dry-run`, `echo`, quoted text or heredoc bodies). One check per repository and branch:
  a newer head replaces the branch's target, and the older one comes back if the newer head turns out not to be
  on the remote (a failed push): the waiter then waits for it, and the Stop hook judges it in the same stop. In
  Claude Code (run it with `asyncRewake`, `timeout` 3600) it then waits up to 55 minutes and exits 2 with the
  verdict on stderr, which wakes the session; it stays silent when a newer push took over, the server has no job
  and the commit is not on the remote, no job appears in 90 s, or the server is unreachable for 5 minutes.
  Codex cannot be woken, so `--agent codex` (or `--record-only`) only records.
- `hook stop` blocks the end of a turn while a check of this session is queued, running or not registered yet
  (the first 90 s after a push), telling the agent to run `ci-scope wait --root ... --repository ... --head ...`
  (Bash timeout 600000 ms). After 7 blocks for one check it lets the turn end with a note and keeps the check, so
  its verdict is still shown at a later stop. A final verdict, or an owner request, is shown once. Any error, a
  slow server (3 s budget) or malformed input lets the turn end silently.

A verdict is shown once: the hooks claim it with the `~/.cache/ci-scope/shown/` marker that `status` and `wait`
write. Limits: when the owner approves a `NEEDS-OWNER` request later, an idle session is not woken; the Stop hook
sees the rerun the next time the agent works in that session. `wait` and `status` always print, so if the
background waiter claims a verdict a moment before the agent's own `wait` returns, the agent sees it twice (a 5 s
pause makes this rare). The marker is per machine, not per session: `ci-scope status` in another session also
silences the hooks for that verdict. The waiter claims a verdict before Claude Code delivers its wake: where
`asyncRewake` is not delivered, that verdict is seen only through the agent's own `ci-scope wait` or `status`. A
marker that cannot be written (no space, permissions) shows the verdict once rather than hiding it. A push that
Claude Code runs in the background (its Bash timeout, `run_in_background`, Ctrl+B) is followed through the
client's output file: until its last line is `[exited with code N]` or `[killed]` (at most 55 minutes) the waiter
keeps waiting and the Stop hook keeps the check without blocking (Claude Code starts a new turn when the command
ends); after that the 90 s window counts from its end and the remote decides. A push sent to the background with
`&` is not judged "not on the remote" before its 90 s window ends; one that takes longer than 90 s is dropped, and
its verdict comes only from the agent's own `wait`. One waiter per branch: a second pull request from the same head keeps the first waiter,
which ends 55 minutes after its own push; after that only the Stop hook covers the new job. `gh pr create|ready`
that names another pull request, branch or repository (a number, URL, `--head`, `-R`) is not recorded; the `git
push` before it is. A push of only tags (`--tags`, `tag v1`, `refs/tags/...` with no destination or to
`refs/tags/`) is not recorded; a bare tag name (`git push origin v1`) cannot be told from a branch and is. "Not on
the remote" is `git branch -r --contains`, for the hooks and for `wait` and `status` alike; when any remote does
not fetch every branch into `refs/remotes/` (a single-branch clone, a worktree of a bare clone; any
`remote.<name>.*` setting, in any git config, names a remote), a push may leave no tracking ref to find, so it
always counts as on the remote and only the 90 s window drops it; with no remote at all it counts as not pushed. A
push to a URL instead of a remote name updates no tracking ref, so where a remote fetches every branch it counts as
not pushed until a fetch. When the newest job for a head was created before the push was recorded (the hook records
it when the whole command ends; or a second pull request from the same commit), the Stop hook shows an unseen
verdict at once and keeps the target for the push's 90 s window, so a new job that appears in it is followed; the
waiter, which wakes only once, waits out the window first; while the shown verdict is still the newest, the hooks
wait quietly; the Stop hook does not block for it, because `wait` would print the old verdict again. That test
compares the server's job time with this machine's clock, so a clock running far behind the server's can miss the
new job. A command that pushes several repositories gets a waiter for the last one; the Stop hook covers the
others. A push through a variable (`git -C "$R"`, `cd $DIR`) or `bash -c` is not recognised; `git push --delete`,
`--tags`, `:ref` and `--dry-run` are not pushes of a commit.

## Go run path layout

`ci-scope check` moves the run path from Python to Go. Its packages are under `cmd/ci-scope/internal/`, one per folder:

| Package | Owns | Task |
|---|---|---|
| `run` | `check`: flags, settings, order of a run, exit code; `gates.go` is the gate list | 250, 255 |
| `gate` | the `Gate` interface, its `Input`, the registry type, the result of a gate that prints finding lines; imports `gitfiles` | 250, 270 |
| `gate/<name>` | one in-process gate per folder: `protectedfiles`, `testprotection` | 260, 261 |
| `gate/textforbidden` | `forbidden-constructs`: forbidden text in added lines, by language; imports `gitfiles` | 270 |
| `gate/textduplicates` | `duplicate-blocks`: added blocks that are a copy of other lines; imports `gitfiles` | 270 |
| `gate/fileroles` | `file-roles`: a header comment in every added source file; imports `gitfiles` | 270 |
| `gate/agentdocs` | `agent-docs-stable`: no dates, commits or PR numbers in added lines of `AGENTS.md` and `CLAUDE.md`; imports `gitfiles` | 270 |
| `gate/swiftquality` | `swift-quality`: finds the Swift project and builds it; run as `ci-scope gate swift-quality`, which nothing calls yet; its `format` and `dead-code` stages come with task 383 | 382 |
| `checkspec` | server config to check specs and their commands, per language adapter; imports `gitfiles` | 254 |
| `gitfiles` | git's file list, the disk's spelling of its names, the changed files and added lines, and the `Project` the gates of a run share | 254, 270 |
| `server` | requests to the CI Scope server, the config digest | 252 |
| `command` | one external command: process group, output cap, timeout, environment, markers; imports `gitfiles` | 253 |
| `schedule` | the checks of a run: the fast ones at once, then the language checks at once, but one that builds or installs alone, then the project's tests (`run/order.go`), the commands of one check in order; imports `checkspec` and `command` | 255 |
| `hold` | holding a heavy command while memory is short or the Mac is hot | 262 |
| `result` | `Result`, verdict line, failure digest, JSON line | 250 |
| `timings` | timing entries and the local runs file | 256 |
| `teststep` | test listing and counting | 257, 258 |
| `machine` | how busy the Mac is (load, memory pressure, swap, display, lock), when that counts as overloaded, and what a report says of it | overload |
| `upgrade` | `ci-scope upgrade` and its rollback: the version folders in `~/.ci-scope/bin/`, the four files in the hooks folder; imports `gitfiles` | 266 |

A package may import `core`, `result` and `gate`; `run` imports the others and nothing in `internal/` imports `run`. A gate
is registered only in `internal/run/gates.go`. A task that needs another package creates its folder with a package comment
and adds a row here: package, what it owns, the task number, and any other internal package it may import.

Go code uses the standard library only. A module dependency needs a named owner decision, and only the package that
decision names may import it.

## Comparing the Python and the Go run path

`cmd/ci-scope-compare` runs both on the same commits and lists every difference. It stays until the last Python is gone.

- `record --repository OWNER/NAME --out DIR` saves the server's config, baseline and approved test edits (reads only).
- `run --old-gates DIR --new-bin PATH --history DIR --clones DIR --fixtures DIR --out DIR` compares the last commit of
  every pull request in four modes: `hook-commit` (a real `git commit` starts it, the change is staged on its base),
  `hook-push` (a real `git push` in a linked worktree does), `manual-push` and `pull_request`. It never clones or fetches: prepare `<clones>/<name>` with every pull request head yourself.
  `--inject` adds a fault (`tests-fail`, `tests-hang`, `tests-flood`, `linters-fail`) or an approval
  (`protected-file-approved`, `test-edit-approved`). A run that never reaches the fault is listed and not counted.

Both sides get the same paths, environment, fake server and stand-ins for the heavy tools (`testdata/stubs.json`).
`python3` is real for the gates only: the tests of the project are not run. Every start of a stand-in or a gate is
compared, with its arguments, folder and what CI Scope and git set in its environment. Timings, random names of temporary folders
and the counts a run happens to see before the last one are not compared. `explained.json` lists the intended
differences: an entry counts only with the owner's date in `approvedByOwner`. Loading the list refuses only grossly broad
patterns and cannot prove that an entry is narrow: the owner reads the pattern of each entry before dating it. Exit code: 0 without unexplained
differences and errors, 1 with some, 2 when nothing was compared or the tool was stopped. The result is in `summary.md`
and `differences.jsonl`, which has the command that repeats each one and is written after every comparison. Commits that
could not be compared stand on top of the summary; they do not change the exit code. One of them is a pull request for
which no base gives as many changed files as GitHub counts.

Each side starts from the same new folder. What it leaves running is killed when it certainly is its own; another process
in that folder is named as an error and left alone. Its small repository only borrows the objects of the clone: no
content, ref or config of the clone changes, but the time of an object file may. Its `origin/main` is the base of the pull request: local runs look for the change there, also after a merge.

## Test steps and the live test count

A project's tests lane on the CI Scope website is a list of steps `{name, runner, command}`, run in order, each in
its own shell from the repository root; the first that fails ends the check. Runners: `cargo`, `pytest`,
`unittest`, `vitest`, `node`, `go`, `swift`, `xcodebuild`, `gradle`, `other`. A config with only the older single
`tests.command` runs it as one `other` step named `tests`.

Just before each step runs, its total is asked from its runner while the agent listens (`cargo test -- --list`,
`pytest --collect-only`, `vitest list`, `go test -list`, `swift test --list-tests`, `xcodebuild -enumerate-tests`,
unittest loaded without running), so an earlier step can install what the listing needs. Before the runner, the
step's command may only set up (`cd`, `export`, `set`, `NAME=value`, `source`; these run twice), and the runner's
own command may only start with a launcher and its options (`env A=1`, `uv run --extra dev`, `python3 -m`, `npx`,
`pnpm exec`, ...; not a script: `npm`, `pnpm`, `yarn` and `bun` need `exec`, `dlx` or `x`; no `-r`/`--workspaces`
run over several packages); after it, only closing parentheses or the next command (`&&`, `||`, `;`), which the
listing leaves out and which must not run the runner again. A listing gives up after 10 minutes. A redirect, pipe,
comment or line continuation after the runner, a filter the listing ignores (`go test -run`/`-skip`/`-json`, `swift
test --filter`, `xcodebuild -only-testing`), or anything but setup before it, is not listed. A bare `other` command
still has its `cargo test` listed. Otherwise the total is the count of that step's last finished run on this Mac
(`~/.cache/ci-scope/test-totals.json`, keyed by repository, lane and step name): a green run sets it (unless it
counted nothing), a red run only raises it. The agent shows `tests 120/458 · core · cargo`, with `approx` (shown as
`≈458`) when part of the total is remembered, and a compiler bar as `build 220/222`. Keep installs in their own
`other` step before the test steps.

## An overloaded Mac

This is live only on the Go run path (`ci-scope check`), which the git hooks use. The agent does not use it yet: it still runs
`scripts/ci_scope_cli.py`, which reads nothing and runs nothing twice.

`ci-scope check` reads the Mac at its start, when a step fails and at its end: load averages and cores, memory pressure, swap,
display on or off, screen locked. What cannot be read is `unknown` and changes nothing. The JSON line has all of it in
`machine`; a local run prints it to stderr above the verdict; a pull request run puts one reading into the verdict line,
`CI Scope: FAILED (Mac when project-tests failed: load …) — …`, because that line is what reaches the server.

Overloaded is a 1-minute load of at least 2.0 per core or memory pressure at warning or worse (`internal/machine`). A failed
step of the project's tests may then run once more (`schedule/rerun.go`, `gitfiles/clean.go`):

- **When:** only with `CI_SCOPE_DISPOSABLE_CHECKOUT=1`, by which the caller says that nobody works in the checkout; the output
  names a failed test; and at least as much of the step's 30 minutes is left as the first run took.
- **What is cleaned:** the folder named with `--root` (else the working directory), never one above it: `git checkout --force
  --detach` of the commit from before the run, which moves no branch, then `git clean -ffdx`: **everything else in the folder
  is deleted**, ignored files too. Then the checks are planned again, as in a fresh clone: the commands of every check that ran
  before the step run, also an install that a kept `node_modules` had made unnecessary, and then the step itself, all with an
  empty `TMPDIR`. The verdicts of the other checks stay. State in `.git` (branches, config, tags, stashes), caches in `$HOME` and
  daemons that run survive.
- **A pass** is exit code 0, no failure in the output, at least as many tests as the first run and no more skipped. The detail
  then says `unstable under load`, the failed tests and both loads; else the first failure or both failures stand, with the reason.
- **Never:** without the variable; when the folder is no full clone (a linked worktree, a folder in a checkout), is not at
  `--head`, had changes or new files before the run, has submodules or files that git is told not to look at, or holds the home
  folder; when the first run changed the branch or replaced the repository; when git or a repeated command fails; when the
  output names no failed test (a compile error, jest, Playwright, `cargo nextest`) or the rerun's shows no count (`go test`
  without `-v`). With `cargo test` an `#[ignore]` test in a binary after the one that failed counts as one more skipped.
- **Limits:** the second run starts from a cold build, so a large project may run out of time and keep its first failure.
  Caches that lay in the checkout before the run (`node_modules`, `target`) are deleted too; they are installed and built again,
  which only costs time.
  A cache folder that is kept in the checkout but not listed in `.gitignore` makes every rerun refuse ("had changes before the run").
  Filters from the global git config (git-lfs) are off during the clean: their files count as changed, so a repository that uses
  them this way gets no rerun.

When only tests failed, by name, and each time on an overloaded Mac, the verdict line says `Mac overloaded when …`. The `next:` line
of `ci-scope wait` and `status` then allows one `ci-scope rerun`, as long as no agent has used a rerun for this commit.

## Go mutation share

`go build -o /tmp/ci-scope-mutate ./cmd/ci-scope-mutate && /tmp/ci-scope-mutate --pkg <folder> --out OUT.jsonl [--count 120]
[--seed 7] [--full-priority]` breaks a Go package in one place at a time (a comparison flipped, an `if`/`for` condition negated, `true` and
`false` swapped, a returned value replaced by the zero value of its type), runs the tests of the package and of the folders
under it, puts the file back and reports the share the tests caught. The same seed and count give the same places. A check
ported from Python with unchanged behaviour may replace it only when its Go share is at least the Python share in
`cmd/ci-scope-mutate/testdata/python-baselines.json`. Read every survivor (`"killed_by":0`) first: some mutants behave exactly
like the original, and those are not counted against the port once the owner has seen the list. A condition that is one
comparison counts twice (flipped and negated), in Go as in Python; Python's `is None` counts once.

`go test` runs with `nice -n 20`: it uses every free core, but checks on the same Mac go first. `--full-priority` turns that off.

One run at a time per checkout, and do not touch the package during it: any change to the mutated file, a `git checkout`
too, ends the run. `OUT.jsonl` must be a new file. The original of the changed file is kept in `~/.cache/ci-scope/mutate/`, and
`.ci-scope-mutate-run` in the module's folder says so; after a run that was killed outright, the next one refuses to start and
prints the command that puts the original back. At its end a run stops every process its tests left, except one that was started
with an emptied environment, in a process group of its own, and whose parent has already ended: nothing ties that to the run.

## Versioning

The agent pins a full commit SHA of this repository, so a push here does not
change any verdict until the pin is moved. If a rollout misbehaves, move the pin
back or revert the commit.
