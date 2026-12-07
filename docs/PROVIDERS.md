# Provider author guide

The Go contract lives in package `provider`. The first implementation is `internal/kv`. In v0.1 integrations are compiled in; neither dynamic loading nor a stable plugin ABI is offered.

| Method | Contract |
| --- | --- |
| Identity | Stable namespace identifier. Must change for a different target. |
| Observe | Read-only snapshot with an opaque-in-principle, monotonic revision (currently int64); absence after a mutation still has a revision. |
| Plan | Read only; returns immutable key, before state, desired state and a reversibility classification. |
| Mutate | Atomically check all required preconditions, write, and preserve evidence linked to a stable token. Same token with different intent must not be accepted. |
| Lookup | Return the exact result attributable to the token, or a provable no-commit result. If the eventual outcome is not knowable, return an error wrapping ErrUnknown. |

The engine treats reverse effects as new writes, with independent tokens and provider checks. Do not implement a merely best-effort read-then-write CAS. A generic remote API must support stronger evidence than an HTTP status, matching field value or elapsed time. Where reliable attribution/conditional writes are unavailable, classify unsupported or irreversible and refuse execution. Be conservative with timeouts, partial writes and cancellation. Test crash after effect before receipt observation in both directions, write races, receipt mismatch, eventual consistency and endpoint identity switches before proposing a provider.
