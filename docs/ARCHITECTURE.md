# Architecture and decisions

The executable owns CLI and validation. Provider and journal are separate SQLite databases, so we explicitly model the gap between the effect and the engine learning its outcome. The engine has no provider-specific SQL. Cobra and a strict versioned YAML document define the command/configuration boundary. The SQLite driver is CGO-backed; the first supported hosts are Unix-like local systems.

## State transitions

A run is planned, forward, verified, rollback, or rolled back. A pause request is durable and acts at a checkpoint; it is not a claim that an in-flight mutation was cancelled. A step is planned, noop, forward intent, verified, rollback intent, rolled back, or confirmed not applied. An intent left unresolved by an error is intentionally not labeled failed or successful. Every step transition and its event share one journal transaction.

Forward records a snapshot and expected revision in the plan, materializes an intent with stable token `run/step/apply`, and calls atomic CAS. A committed provider transaction contains both the new revision and a matching receipt. The coordinator checks that the receipt, desired state and current revision agree before marking verified. A process failure before invocation consumes an attempt as a conservative accounting tradeoff. A missing authoritative receipt permits a later attempt if budget remains; a failed receipt lookup does not. During a single invocation only explicitly retryable no-effect errors get bounded exponential retries. A successful response with no receipt remains uncertain. The runner stops on any unresolved outcome.

Compensation uses a separate idempotency token and requires the recorded applied state and exact applied revision. It writes the old value or a new tombstone, preserving monotonic revision. The journal preserves both the forward result and compensation result. Status does not infer current target integrity from history: use verify.

## Concurrency and identity

The engine uses an advisory local OS lock per state directory, held across mutation runs and released by the process on exit. The SQLite lock is not held across provider I/O. Cross-journal contention on a shared target is handled by per-key SQL compare-and-swap. Concurrent readbacks may observe later changes; those lead to a conflict rather than false success. The design assumes an operator-controlled local host, no independent restores/edits of journal or provider internals, and no copied live database presented as the same provider. A random database identity guards accidental replacement by a different provider, not cloned snapshots or malicious edits.

See implementation plan for researched trade-offs and deferred capabilities. The first implementation uses explicit keys rather than unbounded discovery or a provider-specific filter language.
