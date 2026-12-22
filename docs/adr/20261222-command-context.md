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

## Terms

- **Interrupt**: a SIGINT (Ctrl+C) or SIGTERM sent to kosli from outside.
- **Deadline**: a time limit kosli sets on its own work.
- **Cancel**: the command's context ending, because of an interrupt or a deadline.
- **Stop**: watch mode ending normally. An interrupt is the only way to stop it, and it is not a failure.

## Context

The root command runs with `ExecuteC()` and no context. Code that needs a context for a library call creates one with `context.Background()` or `context.TODO()`: 57 calls in 22 non-test files. The consequences:

- A wait cannot be cancelled by its caller. `evaluations.WaitForTerminal` and `regopolicies.WaitForTerminal` accept a context, but every caller passes a background one, and `sonar.GetCETaskData` accepts none.
- There is no single place to put a deadline. A stalled connection to Kosli hangs the command (#1550), and the same is true of the cloud provider calls.
- Stopping is handled case by case. Watch mode has its own signal handler and stop channel; `login` and `logout` each build their own signal context. `internal/buildexec` catches SIGINT, SIGTERM, SIGHUP and SIGQUIT while a build command runs and passes them on to the build. Every other command relies on the process being killed, so deferred cleanup does not run.

Each new long-running feature has had to solve stopping again. A context from the top solves it once.

## Decision

1. **One context, created in `main`, cancelled by an interrupt.** It is passed to the root command with `ExecuteContextC`, and commands read it with `cmd.Context()`. It reaches both of `main`'s paths: the single run through `innerMain`, and `runMultiHost`, which does not start the next host once the context is cancelled. SIGINT and SIGTERM are the whole signal set. SIGHUP and SIGQUIT keep Go's default and end the process, as they do today: after a hang-up nobody is left to read a message, and SIGHUP does not exist on Windows, so one set works everywhere.

2. **An interrupted command gets 10 seconds to return.** After the first interrupt the command is asked to return. If it has not returned 10 seconds later, kosli ends itself, and a second interrupt ends it at once. Code that does not honour the context, such as a long fingerprint or a provider SDK call, would otherwise be unstoppable, and a process supervisor never sends a second signal. The 10 seconds are fixed, not a flag.

3. **The build command is the one exception.** `internal/buildexec` keeps its own signal relay and does not receive the cancellable context: `exec.CommandContext` kills a command the moment its context is cancelled, which would bypass the relay that passes the signal to the build's process group and gives it 10 seconds before killing it. Go delivers a signal to every registered handler, so the relay and the context both act on the same interrupt. kosli's own 10 seconds start only when the build has ended, so the two never race and neither timer nor a second interrupt cuts a build short. The worst case from interrupt to exit is therefore about 20 seconds.

4. **The context is passed explicitly.** A function that waits or does I/O takes `ctx context.Context` as its first parameter. `context.Background()` and `context.TODO()` are allowed only in `main` and in tests, and a lint rule enforces it once the last phase lands. The one exception in shape is `internal/requests`, where the context travels as a field on `RequestParams`. That is permanent, not a stepping stone: `RequestParams` is built for one request and discarded, which is the case `http.Request` itself makes for carrying a context, and it is never stored beyond the call.

5. **Cancellation is an error, never a retry.** A cancelled wait or request returns the context's error. No retry layer, in the HTTP client or in watch mode, tries again after it.

6. **A cancelled command may leave work unfinished, but never sends part of something.** A command that makes several requests, one per host or an upload followed by an attestation, may end between them, and nothing is rolled back. That is what a kill does today. What it must not do is send a single request whose content was cut short: a cancelled snapshot fails, it is not reported with the workloads found so far.

7. **An interrupt that makes a command fail exits 130 or 143, under `--dry-run` too.** `main` decides the exit code in this order:

   1. A build command failed: the build's exit code, as today. An interrupted build already reports `128 + signal`, the same value.
   2. The command returned no error: 0, even if it was interrupted. Watch mode stopping is the case that matters; it is a service ending normally, and a supervisor must not see it as a failure.
   3. The command returned an error and the context was cancelled by an interrupt: 130 for SIGINT, 143 for SIGTERM, with a line saying the command was interrupted.
   4. Anything else: as today, including dry-run turning an error into exit 0.

   For step 3 `main` reads the signal from `context.Cause(ctx)` and does not inspect the returned error. An error passed up through retry layers and `%v` wraps cannot be relied on to still match `context.Canceled`, and reading the context before the dry-run handling is what keeps an interrupt from exiting 0 under `--dry-run` or `KOSLI_API_TOKEN=DRY_RUN`. When kosli ends itself after the 10 seconds, it exits with the same code and says the command did not stop in time.

   The codes are `128 + signal`, the convention shells, CI systems and process supervisors already read. This record decides them. Any other exit-code scheme for the CLI, including the one proposed in #714, takes them as given and keeps the range above 128 for signals.

## Alternatives considered

- **Keep per-feature signal handling.** It works for watch mode and login, but each feature repeats it, and it gives requests and provider calls nothing.
- **Time limits on the HTTP transport only.** This is what #1550 proposes and it fixes the stalled connection without any of this. It does not make a wait cancellable or cover the provider SDKs, so it complements this decision and does not replace it.
- **A package-level context.** Less plumbing, but it hides the dependency, makes tests share state, and is what the first-parameter convention exists to avoid.

## Consequences

- Ctrl+C and SIGTERM are caught instead of killing the process. With only the top-level change in place, almost no code looks at the context, so the first interrupt would have no visible effect for 10 seconds. The top-level change and the change to requests to Kosli are therefore reviewed and merged together, as two pull requests.
- Deferred cleanup in a command runs on an interrupt, where that command returns when its context is cancelled. Today none of it runs. `main` itself still ends with `os.Exit`, and the unknown-subcommand path exits from inside `logger.Error`, so defers in `main` are not part of this.
- `login` and `logout` lose their own signal handling. Interrupted, they exit 130 where they exit 1 today, and they now react to SIGTERM as well as Ctrl+C. Their own messages stay.
- Watch mode keeps exiting 0 when it is stopped.
- Function signatures change across `internal/`. The change is mechanical but wide, so it is delivered a package at a time.
- A deadline for a command or a request becomes a `context.WithTimeout` on the command's context. A command-wide timeout flag and a flag for the 10 seconds are then possible, and are not part of this decision.
- A job that runs the CLI under a supervisor, such as the Kubernetes reporter, exits within 10 seconds of SIGTERM, or about 20 with a build command, inside Kubernetes' default grace period of 30.

## Related

- #1557, the issue this record belongs to
- #1550, requests to Kosli have no timeout
- #714, differentiated exit codes. It leaves signals undecided; this record settles them, and takes precedence over #714 where the two meet
- [docs/plans/1557-command-context.md](../plans/1557-command-context.md), the phased plan
