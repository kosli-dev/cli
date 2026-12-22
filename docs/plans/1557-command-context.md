# Plan: run Kosli CLI commands with a context

> **Ticket:** https://github.com/kosli-dev/cli/issues/1557
> **Decision record:** [docs/adr/20261222-command-context.md](../adr/20261222-command-context.md)
> **Status:** written 2026-12-22 against CLI `main` @ `33513a0f`. No phase started.
> **Audience:** the agent or engineer who implements a phase. Follow the repo's TDD and thin-slice workflow (`CLAUDE.md`). Each phase below is a candidate sub-issue of the ticket.

---

## Summary

Every Kosli CLI command gets one `context.Context`, created in `main` and cancelled by Ctrl+C or SIGTERM, and passes it to everything that waits or does I/O. Today the root command runs without one, so there is no single way to cancel a command or give it a deadline.

The work is seven phases. Phase 1 changes how signals are handled for every command and unlocks the other six. Phases 1 and 2 are merged together; the rest can then land in any order.

The words "interrupt", "deadline", "cancel" and "stop" are used as the decision record defines them.

The decision record holds the decision; this document holds the how.

## Current state

Nothing passes a context from the top. The code that needs one for a library call creates its own: 46 `context.Background()` calls and 11 `context.TODO()` calls, 57 in all, in 22 non-test files.

| Area | How it runs today |
| --- | --- |
| Root command | `cmd/kosli/main.go` runs it with `ExecuteC()`. No context, no signal handling. There are two paths: one run through `innerMain`, or one run per host through `runMultiHost`. |
| Exit code | `main` exits 1 on any error. Under `--dry-run` every error becomes exit 0, except a failed build, whose exit code is passed on. |
| Build command | `internal/buildexec` catches SIGINT, SIGTERM, SIGHUP and SIGQUIT while the build of `attest artifact` runs, passes them on to the build's process group, and kills the group if it does not stop. An interrupted build reports `128 + signal`. |
| Commands | 211 `RunE` functions. Only `login` and `logout` read `cmd.Context()`. |
| Requests to Kosli | `internal/requests` builds them with `http.NewRequest`. No context and no time limit ([#1550](https://github.com/kosli-dev/cli/issues/1550)). |
| Polling waits | `evaluations.WaitForTerminal` and `regopolicies.WaitForTerminal` take a context, but their callers pass `context.Background()`. `sonar.GetCETaskData` takes none. |
| Watch mode | `snapshot path(s) --watch` has its own stop channel and signal handler, `interrupted()`. A second signal ends the process. |
| GitHub GraphQL retry | Takes a context for the waits between attempts. |
| SonarQube client | Its HTTP client has a 60 second limit per request. |
| Cloud and source-control clients | AWS, Kubernetes, Docker, Azure, GitHub and GitLab calls receive a background context. |

For a command that makes one request and exits, this costs little: Ctrl+C ends the process. It matters where a command runs long or can hang, which is watch mode, the polling waits and a stalled connection.

Where the background contexts are created:

| Package or file | `Background()` | `TODO()` |
| --- | --- | --- |
| `internal/aws` | 6 | 10 |
| `internal/azure` | 8 | 1 |
| `internal/docker` | 6 | 0 |
| `internal/kube` | 5 | 0 |
| `internal/github` | 5 | 0 |
| `cmd/kosli` (7 files) | 7 | 0 |
| `internal/requests` | 2 | 0 |
| `internal/digest` | 2 | 0 |
| `internal/sonar`, `internal/login`, `internal/intoto`, `internal/version`, `internal/evaluate` | 1 each | 0 |

The `TODO()` calls in `internal/aws` are the ones a user waits on longest: loading the AWS configuration, listing Lambda functions and ECS tasks, and the S3 listing and downloads.

## Target design

The context is created once, in `main`, and handed down; nothing below `main` creates its own.

```mermaid
flowchart TD
    main["main<br/>creates ctx; Ctrl+C or SIGTERM cancels it<br/>(phase 1)"]
    root["Root command<br/>runs with ExecuteContextC(ctx)<br/>(phase 1)"]
    cmd["Each command (RunE)<br/>passes cmd.Context() to what it calls<br/>(phases 2 to 7)"]
    main --> root --> cmd
    cmd --> requests["Kosli requests<br/>internal/requests<br/>(phase 2)"]
    cmd --> waits["Polling waits<br/>evaluate, sonar, rego policies<br/>(phase 3)"]
    cmd --> watch["Watch mode<br/>snapshot path(s)<br/>(phase 4)"]
    cmd --> envs["Environments<br/>docker, kube, aws, azure<br/>(phase 5)"]
    cmd --> scm["Source control<br/>github, gitlab, azure devops<br/>(phase 6)"]
```

Read it top down: `main` creates the context, the root command carries it, and each command passes it to the work it starts. The label on each box is the phase that connects it. Phase 7 covers the calls left over: digest, login, version check, local evaluation.

The rules the code follows once all phases have landed:

- **One source.** `context.Background()` and `context.TODO()` appear only in `main` and in tests.
- **First parameter.** A function that waits or does I/O takes `ctx context.Context` as its first parameter, the Go convention.
- **Cancellation is an error, not a retry.** A cancelled wait or request returns the context's error, and no retry layer tries again.
- **Deadlines are contexts.** A limit on a command or a request is a `context.WithTimeout` derived from the command's context.

## Phases

Phase 1 comes first. Phases 2 to 7 each depend only on phase 1, so they can be done in any order and by different people. Each phase leaves the CLI working and is one sub-issue, created once the decision record is accepted.

| Phase | Scope | Done when |
| --- | --- | --- |
| 1. Top-level context | `cmd/kosli/main.go`: create the context, cancelled by SIGINT and SIGTERM with the signal as its cause, and run the root command with `ExecuteContextC` on both paths, `innerMain` and `runMultiHost`. kosli ends itself 10 seconds after the first interrupt if the command has not returned, and at once on a second interrupt; while a build command runs, both wait for the build to end. `main` picks the exit code in the order the decision record gives. `buildexec.Run` keeps a context that an interrupt does not cancel. | Tests show: the context handed to a command is cancelled by SIGTERM; a command that ignores the context is ended after 10 seconds, and at once by a second interrupt; a command that fails because of an interrupt exits 130 or 143, also under `--dry-run`; a command that returns no error after an interrupt exits 0; `runMultiHost` does not start the next host after an interrupt; an interrupted build passes on its own exit code and is not cut short. No command uses the context yet. |
| 2. Requests to Kosli | `internal/requests`: `RequestParams` carries a context and requests are built with `http.NewRequestWithContext`. Callers pass the command's context. | A request in flight returns promptly when the context is cancelled, and is not retried. |
| 3. Polling waits | `evaluate`, `publish rego-policy`, `attest sonar`: pass the command's context to `WaitForTerminal`; `sonar.GetCETaskData` gains a context parameter. | Cancelling during a wait returns the context's error without another read. |
| 4. Watch mode | `snapshot path(s) --watch`: stop through the command's context in place of `interrupted()` and the stop channel. | The existing watch tests pass with the context as the only way to stop. `interrupted()` is deleted. |
| 5. Environment snapshots | `internal/docker`, `internal/kube`, `internal/aws`, `internal/azure`, and the `snapshot` commands for Docker, GKE and Cloud Run (39 of the 57 calls: 28 `Background()` and all 11 `TODO()`). | These packages call neither `context.Background()` nor `context.TODO()`. |
| 6. Source-control integrations | `internal/github`, `internal/intoto`, and GitLab, Bitbucket and Azure DevOps where their clients accept a context. | These packages call neither `context.Background()` nor `context.TODO()`. |
| 7. Remaining calls | `internal/digest`, `internal/login`, `internal/version`, `internal/evaluate`, `cmd/kosli/storedLogin.go`, `cmd/kosli/attestArtifact.go`. | No non-test file under `cmd` or `internal` calls `context.Background()` or `context.TODO()`, and a lint rule that matches both keeps it so. |

Notes on the order:

- **Phase 1 is separate on purpose.** It changes what Ctrl+C does for every command, so it gets its own review.
- **Phases 1 and 2 go in together.** With phase 1 alone, an interrupt would have no visible effect for 10 seconds, because nothing reads the context yet. Both pull requests are opened as drafts, marked ready at the same time and merged back to back.
- **Phase 2 has the most user-visible value.** It is what lets a request in flight be aborted, and it is where a fix for #1550 can land if that fix uses a deadline on the context.
- **Phase 3 is the smallest.** It makes the context parameters that already exist do something.
- **Phases 5 and 6 are one sub-issue each, with a pull request per package.** The change in each package is the same mechanical one.
- **Phase 5 carries the partial-content rule.** A cancelled listing of pods, tasks or objects returns an error. It never becomes a snapshot of what was found so far, which would report running workloads as gone.

`login` and `logout` each wrap `cmd.Context()` in their own `signal.NotifyContext` for Ctrl+C today. Phase 7 removes that, so they are interrupted the same way as every other command: they exit 130 where they exit 1 today, and they react to SIGTERM as well. Their own messages stay.

Each phase follows the repo's working style: a test list in `TODO.md`, a failing test first, one thin slice per pull request.

## Decisions

Settled in the decision record, listed here with the phase that needs each. One is still open.

| Decision | Outcome | Needed by |
| --- | --- | --- |
| Which signals cancel the context | SIGINT and SIGTERM only. SIGHUP and SIGQUIT keep ending the process, as today. | Phase 1 |
| How long an interrupted command gets to return | kosli ends itself 10 seconds after the first interrupt, and at once on a second. A fixed value, not a flag. | Phase 1 |
| The build command | `internal/buildexec` keeps its signal relay and does not receive the cancellable context. kosli's 10 seconds start once the build has ended. | Phase 1 |
| Exit code when interrupted | In order: a failed build's own code; 0 if the command returned no error; 130 for SIGINT or 143 for SIGTERM if it failed, also under `--dry-run`; otherwise as today. The signal is read from `context.Cause`. Takes precedence over #714, which leaves signals open. | Phase 1 |
| Exit code when watch mode is stopped | 0. It returns no error. | Phase 4 |
| How the context reaches a request | A field on `RequestParams`, permanently. | Phase 2 |
| Whether a cancelled request is an error to report | Yes: the command fails with the context's error, and nothing is retried. | Phase 2 |
| Unfinished work | A cancelled command may end between requests with no rollback, but never sends one request with partial content. | Phases 2, 5 |
| Flags for a command-wide timeout and for the 10 seconds | Not in this work. | none |
| Whether #1550 is fixed with a transport limit or a context deadline | Open. #1550 proposes a limit on the HTTP transport and does not need this work. A context deadline is the other option once phase 2 has landed. | #1550 |

## Risks and verification

| Risk | Phase | How it is contained |
| --- | --- | --- |
| After phase 1, Ctrl+C is caught, so code that ignores the context keeps running. Until phases 2 to 7 land, that is most code. | 1 | kosli ends itself after 10 seconds, and at once on a second interrupt. Phases 1 and 2 are merged together, so requests to Kosli, where most commands spend their time, react at once. |
| A command that was killed mid-write now runs its deferred cleanup, which can behave differently from a hard stop. | 1 | Cleanup that runs is the intended gain. The phase 1 test covers a command with a deferred cleanup. Defers in `main` itself still do not run, because it ends with `os.Exit`. |
| An interrupt is reported as success under `--dry-run`, or changes the exit code of a failed build. | 1 | The exit code comes from the context's cause, read before the dry-run handling, and a build's exit code keeps precedence. A test for each. |
| kosli's own exit, after 10 seconds or on a second interrupt, ends it while a build command is still running, leaving the build behind. | 1 | Both wait for the build, which the relay's kill timer bounds. A test covers it. |
| Watch mode reports a failure to its supervisor when it is stopped. | 1, 4 | A command that returns no error exits 0. A test stops watch mode with SIGTERM and checks the exit code. |
| A cancelled request is retried by the HTTP client or by watch mode's own retry. | 2, 4 | A test for each: cancellation is returned, not retried. |
| Watch mode's stop behaviour changes when its own signal handling is removed. | 4 | The existing watch tests already pin it: stop on SIGTERM, and a second signal ends the process. |
| A wide, mechanical change hides a missed call site. | 5, 6, 7 | A lint rule that forbids `context.Background()` and `context.TODO()` outside `main` and tests, turned on for each package as its phase lands. |
| Function signatures change across many packages, which conflicts with other open branches. | 5, 6, 7 | One package per pull request, merged quickly. |

How each phase is checked:

- **Cancellation tests run on a fake clock.** `testing/synctest` is already used for the watch, login, poll and SonarQube waits, so a wait that is cancelled halfway can be tested without real delays.
- **Signal tests run a child process.** The repo already tests SIGTERM and a second signal that way for watch mode.
- **The command suites still pass.** `make test_integration` covers the commands end to end and needs the local Kosli server.

## Out of scope

- **A command-wide timeout flag.** Possible after phase 1; a feature of its own.
- **A flag for the 10 seconds kosli gives a command to return.** It is a fixed value here and can become a flag later.
- **Retries for Jira, Bitbucket and Azure DevOps.** They have none today. That is a separate question from cancellation.
- **A time limit on requests to Kosli.** Tracked in #1550, which can be fixed independently.
- **Changing what any command reports or its output format.** Only stopping and deadlines are affected.

## Related

| Item | Relation |
| --- | --- |
| [#1557](https://github.com/kosli-dev/cli/issues/1557) Run commands with a context | The parent issue. Each phase here becomes a sub-issue of it. |
| [#1550](https://github.com/kosli-dev/cli/issues/1550) Requests to Kosli have no timeout | Independent. Overlaps with phase 2 only if it is fixed with a context deadline. |
| [#1556](https://github.com/kosli-dev/cli/pull/1556) attest sonar: check the scan for the whole of `--max-wait` | Merged. Moved the SonarQube wait to `poll.Until` with a background context; phase 3 replaces that with the command's context. |

Other issues and pull requests in `kosli-dev/cli` that touch this work, found by searching the tracker on 22 December 2026:

| Item | State | Relation |
| --- | --- | --- |
| [#714](https://github.com/kosli-dev/cli/pull/714) Differentiated exit codes (0/1/2/3/4) | Open, draft | Overlaps with phase 1. It rewrites how `cmd/kosli/main.go` exits and brings its own ADR on exit codes. A review comment there asks what the CLI does on SIGTERM. The decision record answers that with 130 and 143 for a command that fails because of an interrupt, and #714 has to fit around it. |
| [#824](https://github.com/kosli-dev/cli/issues/824) Performance audit | Open | Its item 1 is phase 5 for AWS: API calls with no timeout and no cancellation. Item 2 lists HTTP clients without a time limit. Item 9 is unbounded goroutines in the Kubernetes pod listing. The audit dates from before October 2026, so each item needs checking against today's code. |
| [#722](https://github.com/kosli-dev/cli/pull/722) Add request timeout configuration | Closed, not merged | An earlier attempt at request time limits using `context.WithTimeout`, bundled with unrelated changes. Background for #1550 and phase 2. |
| [#1469](https://github.com/kosli-dev/cli/issues/1469) CLI startup refactor | Open | An outside contributor's proposed refactor of root-command startup in `root.go`. It may touch the same code as phase 1. |
| [#1506](https://github.com/kosli-dev/cli/issues/1506), [#1546](https://github.com/kosli-dev/cli/pull/1546) Browser login after cancellation | Closed, merged | Cancellation bugs in `login`, which already runs on its own signal context. Examples of what phase 7 has to keep working. |
