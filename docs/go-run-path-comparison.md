# Python and Go run paths, side by side

The result of `ci-scope-compare` on the pull request history of every connected repository (task 265). A later
comparison replaces this file. Run on 2027-01-01 and 2027-01-02; `main` of ci-gates was `2234245` on both sides.

**Result.** In 7,016 runs on 1,754 pull requests no difference in a decision was found: the same exit code, and for
every check the same status. What differs is which processes are started, step labels, and the wording of two kinds of
error. Each difference fits an entry of `cmd/ci-scope-compare/explained.json`. The owner approved all 29 entries on
2027-01-02. With them no difference is unexplained, and the comparison of the history ends with exit 0: see "With the
approved entries".

**What this result does not show:**

- **Most runs were bound to fail.** The protected files of 1,209 of the 1,754 commits (69 %, so 4,836 of the 7,016
  runs) are not those the owner has approved today, and no project is in observe-only mode. MortrisServer has 279 of
  280 such commits, Soma 91 of 92, CI-Scope 194 of 231. `legacy-gates`, which is reported only when it fails, failed
  in 991 pull requests, 5 of them not among the 1,209. In these runs "the same exit code" says little: the evidence is
  the status of each check. The run saved only differences, so how many runs ended PASSED or FAILED on each side is
  not recorded; the 1,209 and the 5 were counted afterwards, with the gate and the rule themselves on every commit.
- **Four rows cannot show a difference in the rules.** `test-protection` is the same Go code on both sides;
  `code-linter`, `swift-compile` and `swift-quality` are the same Python programs. They show only that both paths
  start them alike and take over their answer. No other check runs a program of ci-gates on both sides.
- **The server always answered normally.** A server that is down, a project that is not registered and the local
  "skipped" result were never compared. The nine `server-…` entries rest on the tests of their own task, 252.
- **Many test steps stopped before the stand-in test tools**, see `project-tests` below.

## What was compared

| | |
|---|---|
| Connected repositories | 26, of which 25 have pull requests (AiNews has none) |
| Pull requests | 1,787, of which 1,754 compared, each at its last commit |
| Modes | `hook-commit`, `hook-push`, `manual-push`, `pull_request` |
| Runs on the history | 7,016 (each runs both paths), 0 errors |
| Same verdict line, letter for letter | 6,959 of 7,016 (99.2 %); the other 57 word an error differently |
| Runs with an injected fault | 572, 0 errors; in 276 of them the fault took effect |
| Differences without an entry | 0 |
| Time of the comparisons | about 6 hours at low priority, without the waits for the agent and for AC power |

Not compared, 33 pull requests: 24 change no file, 8 have no base commit that gives the number of changed files GitHub
counts, 1 names no commit in the history.

Not connected, so without settings to compare: SocialMediaBot, TelecomUnity, PlutoniumCore, PlutoniumWeb,
PlutoniumMacos, AfterBackend, AfterWeb, WorldScopeCore, FnSwitcher, Games. `.github`: `record` does not take the name.

## Checks

Runs on the history: same / differ with an entry. No cell has a difference without an entry or
an error. `(run)` is what belongs to no single check: here the started programs, which differ in every run, and the
verdict line, which differs in 57. "–": the check does not run there.

| Check | hook-commit | hook-push | manual-push | pull_request |
|---|---|---|---|---|
| (run) | 0 / 1754 | 0 / 1754 | 0 / 1754 | 0 / 1754 |
| agent-docs-stable | 1754 / 0 | 1754 / 0 | 1754 / 0 | 0 / 1754 |
| code-linter | 1754 / 0 | 1754 / 0 | 1754 / 0 | 1752 / 2 |
| duplicate-blocks | 1754 / 0 | 1754 / 0 | 1754 / 0 | 0 / 1754 |
| file-roles | 1754 / 0 | 1754 / 0 | 1754 / 0 | 0 / 1754 |
| forbidden-constructs | 1754 / 0 | 1754 / 0 | 1754 / 0 | 0 / 1754 |
| go-quality | – | 614 / 0 | 614 / 0 | 100 / 514 |
| legacy-gates | 991 / 0 | 991 / 0 | 991 / 0 | 991 / 0 |
| project-tests | – | 1330 / 0 | 1330 / 0 | 1330 / 0 |
| protected-files | 1754 / 0 | 1754 / 0 | 1754 / 0 | 1754 / 0 |
| python-quality | – | 748 / 0 | 748 / 0 | 748 / 0 |
| rust-quality | – | 291 / 0 | 291 / 0 | 291 / 0 |
| swift-compile | – | 503 / 0 | 503 / 0 | 503 / 0 |
| swift-quality | – | 503 / 0 | 503 / 0 | 503 / 0 |
| test-protection | 1754 / 0 | 1754 / 0 | 1754 / 0 | 0 / 1754 |
| web-quality | – | 190 / 19 | 190 / 19 | 190 / 19 |

The whole rows in `pull_request` are step labels: only that mode reports them.

`project-tests`: today's test command was run on old commits, with stand-ins for the tools. In 592 of the 1,330 pull
requests (45 %) it stopped before the stand-in test tools, so only an early stop was compared (in Shardrail_Web some of
the project's own shell tests had run):

| Why it stopped | Pull requests |
|---|---|
| The script is not there at that commit | 399: MortrisServer 250, Shardrail_Core 65, Shardrail_Web 64, Shardrail_MacOS 12, KopumiWeb 8 |
| The stand-in build leaves no program to start, or the commit has no `protocol/` | 69: Kopumi 66, HeadsetMicGuard 3 |
| The system's `openssl` has no ed25519, which a test of the release scripts needs | 38: Shardrail_Web |
| The stand-in for `python3 -c` prints nothing, so another test of the release scripts reads an empty version | 4: Shardrail_Web |
| The sandbox of this run does not let Java or Node start | 48: KopumiAndroind 34, SingularityWeb 14 |
| `createdb` is not there | 30: MortrisServer |
| The script clones from GitHub, which is not allowed | 4: KopumiIOS |

The command of Shardrail_MacOS runs no test at all (the other 9 pull requests). The remaining 729 reached the stand-in
test tools. The repositories of this table, MailsCore and DemoProjectCIScope were observed in a later run of
`manual-push`, which gave every one of these results. In CI-Scope-Web, Heuriva, NexusUnity, Soma and ci-gates the
command consists of stand-ins only, so nothing stops it earlier; that was seen on one pull request each.

## Injected faults

One pull request of each repository, in all four modes: the newest that could be compared, for `test-edit-approved`
the newest that edits an existing file with "test" in its path. So each fault was tried once per repository, not on
the history.

| Fault | Repositories where it took effect | Runs | Differences without an entry |
|---|---|---|---|
| `tests-fail` | 9 of 25 | 27 | 0 |
| `tests-flood` | 9 of 25 | 27 | 0 |
| `tests-hang` | 9 of 25 | 27 | 0 |
| `linters-fail` | 17 of 25 | 51 | 0 |
| `protected-file-approved` | 25 of 25 | 100 | 0 |
| `test-edit-approved` | 11 of 25 | 44 | 0 |

The tool itself counts 304 runs. It checks only for the first four faults that the fault was met. The two approvals
were checked afterwards by taking the approval away: `protected-files` then fails in all 25 repositories (in
MortrisServer it fails with the approval too, for other files, and only the list changes). `test-protection` passes
without any approval in 7 of the 18 pull requests with a test edit, so these 28 runs prove nothing about approvals:
DemoProjectCIScope #10, KopumiWeb #24, MailsCore #8, MortrisClient #20, Shardrail_Core #95, Shardrail_Web #106,
ci-gates #227.

Where a fault was not met:

- `tests-*`, no test step in the settings: CI-Scope, MailsWeb, MortrisClient, WebSite, ci-scope-canary, finance_ios,
  finance_web, moodling.
- `tests-*`, the command stops before the stand-in test tools, for the reasons in the table above: HeadsetMicGuard,
  Kopumi, KopumiAndroind, KopumiIOS, MortrisServer, Shardrail_Web, SingularityWeb. The commands of HeadsetMicGuard and
  Kopumi would call no test tool after that either. In Shardrail_Web `openssl` is only the first obstacle: the silent
  stand-in for `python3 -c` would stop it next.
- `tests-*`, the command only checks the version: Shardrail_MacOS.
- `linters-fail`, no language check in the settings: DemoProjectCIScope, HeadsetMicGuard, KopumiAndroind, KopumiIOS,
  KopumiWeb, MortrisClient, SingularityWeb, ci-scope-canary.
- `test-edit-approved`, no compared pull request edits such a file: HeadsetMicGuard, Kopumi, MailsWeb, WebSite,
  ci-scope-canary, finance_ios, finance_web.

## Entries that the owner approved

All 29 entries have `approvedByOwner: "2027-01-02"`. These 14 were met. "Runs" counts the 7,016 runs on the history
and all 572 with a fault, 7,588 together, also those where the fault had no effect. One run may need several entries.

| Entry | Task | What differs | Runs |
|---|---|---|---|
| `gates-in-the-run-itself` | 270 | Four gates are part of the Go program, so no process is started for them | 7588 |
| `test-protection-in-the-run-itself` | 261 | The same for test-protection | 7588 |
| `gates-in-the-run-itself-have-no-step` | 270 | Those four gates show no step name in the progress line | 1897 |
| `test-protection-in-the-run-itself-has-no-step` | 261 | The same for test-protection, whose step was called `env` | 1897 |
| `gofmt-call-without-python` | 254 | gofmt is started by a shell line, not by `python -c` | 1599 |
| `gofmt-without-python` | 254 | So the step is called `gofmt` | 533 |
| `command-not-started-text` and `…-of-go` | 253 | The wording when a program is missing; the program must be the same | 81 |
| `command-not-started-text-cut` and `…-cut-of-go` | 253 | The same where the verdict line cuts the path | 79 |
| `command-timed-out-text` | 253 | Go names a command that ran too long by its label, Python by all its arguments | 29 |
| `test-chain-timed-out-text-cut` | 253 | The same where the verdict line cuts it: the tests of Shardrail_Core | 3 |
| `gates-test-chain-timed-out-text-cut` | 253 | The same: the tests of ci-gates | 3 |
| `code-linter-timed-out-text-cut` | 253 | The same: code-linter | 2 |

Seven of them are new with this task: the two about a missing step name and the five with `cut` in their id. The other
15 entries of the file were not met here, because the comparison does not show what they describe:
`python3-from-path`, `tier-edit-refused`, `timings-key`, `machine-readings`, `rerun-under-load`, `event-order` and the
nine `server-…` entries. Their evidence is the tasks named in them.

## With the approved entries

Exit 0 was confirmed in two ways on 2027-01-02, and not by a second full run. That would take about 6 hours and repeat
the same gaps: the same stand-ins, the same sandbox, the same normal server.

- **All saved differences were judged again.** The tool has no mode for that, so a throwaway Go program called its own
  `judge` with the approved entries: 17,934 differences, 0 unexplained. The saved runs have no error and none is
  unfinished. By the tool's rule all 84 pieces of the history (83, and one with the 60-second limit) then end with
  exit 0.
- **A sample was really run again**, with the tool of this commit and both sides built from `main` `0f8ffe5`: the
  smallest piece of each of the 25 repositories, 333 pull requests in 1,332 runs. Each of the 25 ended with exit 0, 0
  unexplained differences and 0 errors. 2 more pull requests have no base commit, as before. The smallest piece is the
  last one of a repository's history, so the sample holds its oldest pull requests.

**Exit 0 holds for the history and for the faults that were reached, not for every piece with a fault.** Of the 150
pieces with a fault, 87 then end with exit 0. The other 63 end with exit 2 whatever is approved, because the tool
takes no empty comparison for a good one: in 56 no run met the fault (16 for each of the three `tests-*`, 8 for
`linters-fail`), and in 7 there was nothing to compare (`test-edit-approved`). "Injected faults" names them. The
faults were not run again.

## Deliberate breakages that the tests catch

| Check | Python | Go |
|---|---|---|
| protected-files | 50 / 62 (80.6 %) | 157 / 157 (100 %) |
| test-protection | 75 / 87 (86.2 %) | 72 / 78 (92.3 %) |
| edit-protection | 40 / 51 (78.4 %) | 22 / 22 (100 %) |
| verdict (`internal/result`) | 68 / 74 (91.9 %) | 114 / 114 (100 %) |

The verdict's Go figure is a sample of 120 places, of which 6 did not compile, not all places. Task 264 had left it at
103 / 114 (90.4 %), below Python's 91.9 %. All 11 survivors were in `text.go`. The tests added here catch each of
them: every one was made by hand and seen to fail. The sample itself was not run again, so 114 assumes that the 103
are still caught; no test was removed. Over all places a reviewer of this task got 183 / 186 (98.4 %). The three that
survive are `text.go:56`, `text.go:62` and `digest.go:134`; that no test of the package notices them was seen again by
hand, the total was not counted again. The 72 of test-protection and the 22 of edit-protection were finished by hand
as well (#226).

## Limits

- Compilers, linters and test tools are stand-ins that answer the same to both sides. The comparison shows how the run
  path treats an answer, not that the tools give it.
- The started programs are compared without their order, as checks run at the same time. What a side writes to stderr
  is not compared, except the progress events.
- The comparison of test-protection with the Python rules is that of task 261.
- The runs were in a sandbox without network, without writes outside the run folder and without Node and Java, because
  some projects' own test scripts would have run for real.
- Soma #32 and #35, and the fault `tests-hang`, ran with a limit of 60 seconds for a command on both sides, not 30
  minutes. On those two pull requests `code-linter`, one program for both sides, does not end in time.
- The entries for a cut timeout name one command each. Another long test command that times out needs its own entry.
- The tool was built again on 2027-01-02 at 10:05, with the last two entries. That build ran six pieces of
  `tests-hang` once more: Shardrail_Core, ci-gates, ci-scope-canary, finance_ios, finance_web and moodling. All 17,934
  recorded differences were then judged again with the entries of this commit: none is without an entry, and none gets
  another one.
- `main` moved to `3a60d1a` after the runs: a `swift-quality` subcommand that no run uses yet, an installer package
  and tests.
