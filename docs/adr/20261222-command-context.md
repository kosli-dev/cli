---
title: "20261222 - Run every command with one context, cancelled by a signal"
description: "Create a single context in main, cancel it on Ctrl+C or SIGTERM, and pass it to everything a command waits on, so commands can be cancelled and given deadlines in one way"
status: "Proposed"
date: "2026-12-22"
---

# 20261222 - Run every command with one context, cancelled by a signal

## Overview

`main` creates one `context.Context`, cancels it on Ctrl+C or SIGTERM, and runs the root command with it. Every command passes that context to whatever it waits on: requests to Kosli, polling waits, watch mode, cloud and source-control clients. Nothing below `main` creates a context of its own.

The work is split into seven phases, each independently mergeable. They are described in [docs/plans/1557-command-context.md](../plans/1557-command-context.md), together with the current state, the risks and how each phase is checked. This record holds only the decision.

## Context

The root command runs with `ExecuteC()` and no context. Code that needs a context for a library call creates one with `context.Background()` or `context.TODO()`: 57 calls in 22 non-test files. The consequences:

- A wait cannot be cancelled by its caller. `evaluations.WaitForTerminal` and `regopolicies.WaitForTerminal` accept a context, but every caller passes a background one, and `sonar.GetCETaskData` accepts none.
- There is no single place to put a deadline. A stalled connection to Kosli hangs the command (#1550), and the same is true of the cloud provider calls.
- Stopping is handled case by case. Watch mode has its own signal handler and stop channel; `login` and `logout` each build their own signal context. `internal/buildexec` catches SIGINT, SIGTERM, SIGHUP and SIGQUIT while a build command runs and passes them on to the build. Every other command relies on the process being killed, so deferred cleanup does not run.

Each new long-running feature has had to solve stopping again. A context from the top solves it once.

## Decision

1. **One context, created in `main`, cancelled by SIGINT and SIGTERM.** It is passed to the root command with `ExecuteContextC`, and commands read it with `cmd.Context()`. It reaches both of `main`'s paths: the single run through `innerMain`, and `runMultiHost`, which stops before the next host once the context is cancelled. The signal set is those two and no others. SIGHUP and SIGQUIT keep Go's default and end the process, as they do today, and SIGHUP does not exist on Windows.

2. **A second signal ends the process at once.** After the first signal the command is asked to stop; code that does not yet honour the context would otherwise be unstoppable. This is what watch mode does today.

   `internal/buildexec` keeps its own signal relay. Passing a signal on to the build's process group, and killing the group if it does not stop, is a different job from cancelling kosli's own work, and Go delivers a signal to every registered handler, so both act on the same signal. The second-signal exit must not cut that relay short: while a build command is running, kosli waits for the build to end, which the relay's own kill timer guarantees.

3. **The context is passed explicitly.** A function that waits or does I/O takes `ctx context.Context` as its first parameter. `context.Background()` and `context.TODO()` are allowed only in `main` and in tests, and a lint rule enforces it once the last phase lands. The one exception in shape is `internal/requests`, where the context travels as a field on `RequestParams`. That is permanent, not a stepping stone: `RequestParams` is built for one request and discarded, which is the case `http.Request` itself makes for carrying a context, and it is never stored beyond the call.

4. **Cancellation is an error, never a retry.** A cancelled wait or request returns the context's error. No retry layer, in the HTTP client or in watch mode, tries again after it.

5. **An interrupted command exits non-zero and says so, under `--dry-run` too.** `main` decides this from the context, not from the returned error: the signal is recorded as the context's cause, and `main` reads `context.Cause(ctx)` before any other handling of the error. Two reasons. Dry-run turns every error except a failed build into exit 0, so an interrupt that was only a returned error would exit 0 under `--dry-run` or `KOSLI_API_TOKEN=DRY_RUN`. And an error passed up through retry layers and `%v` wraps cannot be relied on to still match `context.Canceled`.

   A failed build keeps precedence: when `kosli attest artifact` ran a build command, the build's exit code is kosli's exit code, as today. An interrupted build already reports `128 + signal`, which is the same value.

   The codes are 130 for SIGINT and 143 for SIGTERM: `128 + signal`, the convention shells, CI systems and process supervisors already read, and the value an interrupted build command already reports through kosli. This record decides them. Any other exit-code scheme for the CLI, including the one proposed in #714, takes them as given and keeps the range above 128 for signals.

## Alternatives considered

- **Keep per-feature signal handling.** It works for watch mode and login, but each feature repeats it, and it gives requests and provider calls nothing.
- **Time limits on the HTTP transport only.** This is what #1550 proposes and it fixes the stalled connection without any of this. It does not make a wait cancellable or cover the provider SDKs, so it complements this decision and does not replace it.
- **A package-level context.** Less plumbing, but it hides the dependency, makes tests share state, and is what the first-parameter convention exists to avoid.

## Consequences

- Ctrl+C and SIGTERM are caught instead of killing the process. Until the later phases land, most code does not look at the context, so the first signal has no visible effect on it and the second signal is what stops it. This is the main reason the top-level change is a phase of its own.
- Deferred cleanup in a command runs on an interrupt, where that command returns when its context is cancelled. Today none of it runs. `main` itself still ends with `os.Exit`, and the unknown-subcommand path exits from inside `logger.Error`, so defers in `main` are not part of this.
- Function signatures change across `internal/`. The change is mechanical but wide, so it is delivered a package at a time.
- A deadline for a command or a request becomes a `context.WithTimeout` on the command's context. A command-wide timeout flag is then possible, and is not part of this decision.
- Jobs that run the CLI under a supervisor, such as the Kubernetes reporter, must still exit within the supervisor's grace period after SIGTERM, and a cancelled snapshot must fail and not be reported in part.

## Related

- #1557, the issue this record belongs to
- #1550, requests to Kosli have no timeout
- #714, differentiated exit codes. It leaves signals undecided; this record settles them, and takes precedence over #714 where the two meet
- [docs/plans/1557-command-context.md](../plans/1557-command-context.md), the phased plan
