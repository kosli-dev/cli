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

The root command runs with `ExecuteC()` and no context. Code that needs a context for a library call creates one with `context.Background()`: 46 calls in 22 non-test files. The consequences:

- A wait cannot be cancelled by its caller. `evaluations.WaitForTerminal` and `regopolicies.WaitForTerminal` accept a context, but every caller passes a background one, and `sonar.GetCETaskData` accepts none.
- There is no single place to put a deadline. A stalled connection to Kosli hangs the command (#1550), and the same is true of the cloud provider calls.
- Stopping is handled case by case. Watch mode has its own signal handler and stop channel; `login` and `logout` each build their own signal context. Every other command relies on the process being killed, so deferred cleanup does not run.

Each new long-running feature has had to solve stopping again. A context from the top solves it once.

## Decision

1. **One context, created in `main`.** `signal.NotifyContext` for SIGINT and SIGTERM, passed to the root command with `ExecuteContextC`. Commands read it with `cmd.Context()`.

2. **A second signal ends the process at once.** After the first signal the command is asked to stop; code that does not yet honour the context would otherwise be unstoppable. This is what watch mode does today.

3. **The context is passed explicitly.** A function that waits or does I/O takes `ctx context.Context` as its first parameter. `context.Background()` is allowed only in `main` and in tests, and a lint rule enforces it once the last phase lands. The one exception in shape is `internal/requests`, where the context travels as a field on `RequestParams` so the change does not have to touch every caller of the client at once.

4. **Cancellation is an error, never a retry.** A cancelled wait or request returns the context's error. No retry layer, in the HTTP client or in watch mode, tries again after it.

5. **An interrupted command exits non-zero and says so.** The proposal is exit code 130 for SIGINT and 143 for SIGTERM, the shell conventions. This point is open: #714 proposes differentiated exit codes for the CLI and leaves signals undecided, so the two have to be agreed together.

## Alternatives considered

- **Keep per-feature signal handling.** It works for watch mode and login, but each feature repeats it, and it gives requests and provider calls nothing.
- **Time limits on the HTTP transport only.** This is what #1550 proposes and it fixes the stalled connection without any of this. It does not make a wait cancellable or cover the provider SDKs, so it complements this decision and does not replace it.
- **A package-level context.** Less plumbing, but it hides the dependency, makes tests share state, and is what the first-parameter convention exists to avoid.

## Consequences

- Ctrl+C and SIGTERM are caught instead of killing the process. Until the later phases land, most code does not look at the context, so the first signal has no visible effect on it and the second signal is what stops it. This is the main reason the top-level change is a phase of its own.
- Deferred cleanup runs on an interrupt, which it does not today.
- Function signatures change across `internal/`. The change is mechanical but wide, so it is delivered a package at a time.
- A deadline for a command or a request becomes a `context.WithTimeout` on the command's context. A command-wide timeout flag is then possible, and is not part of this decision.
- Jobs that run the CLI under a supervisor, such as the Kubernetes reporter, must still exit within the supervisor's grace period after SIGTERM, and a cancelled snapshot must fail and not be reported in part.

## Related

- #1557, the issue this record belongs to
- #1550, requests to Kosli have no timeout
- #714, differentiated exit codes
- [docs/plans/1557-command-context.md](../plans/1557-command-context.md), the phased plan
