# Reversa

**Plan a batch, verify what changed, and recover after an interruption.**

Reversa is a local execution engine for bulk administrative changes. It saves a dry-run plan, records intent before each write, and verifies what actually happened. If a process crashes between a write and the journal update, Reversa checks the provider's durable receipt and the target's current revision before deciding whether it can continue.

> **Status:** v0.1 is a release candidate for supervised Linux x86-64 pilots. The only supported provider is `sqlite-kv`, a versioned SQLite store for setting and deleting text keys. No arbitrary shell commands, remote execution, or automatic rollback. Native Windows is not supported; macOS is tested in CI but is not part of the pilot scope.

## Quick start

From the repository root on Linux, with Go 1.26.11 or newer and a C compiler:

```sh
CGO_ENABLED=1 go build -o ./reversa ./cmd/reversa

demo=$(mktemp -d)
cp examples/migration.yaml "$demo/migration.yaml"
./reversa target init "$demo/target/settings.sqlite"
printf '%s' Support | ./reversa target set "$demo/target/settings.sqlite" routing.department
printf '%s' Legacy | ./reversa target set "$demo/target/settings.sqlite" routing.legacy-notice
./reversa --state-dir "$demo/journal" plan "$demo/migration.yaml"
```

The plan changes `routing.department` to `Operations` and deletes `routing.legacy-notice`. It saves the exact operations and expected revisions in the journal without writing to the target. Copy the `id` from the JSON output:

```sh
RUN_ID='paste-the-id-here'
./reversa --state-dir "$demo/journal" apply "$RUN_ID"
./reversa --state-dir "$demo/journal" verify "$RUN_ID"
./reversa --state-dir "$demo/journal" rollback "$RUN_ID"
./reversa --state-dir "$demo/journal" verify "$RUN_ID"
```

The first `verify` checks the applied state. The second checks that the original values were restored. Rollback writes new revisions; it does not rewind the database.

## When a run stops

| If you need to... | Start here |
| --- | --- |
| See what actually finished | `status RUN_ID` shows the run mode, step states, and redacted journal events. |
| Pause a running batch | `pause RUN_ID` requests a stop at the next operation boundary. |
| Continue after a crash | Review `status` first, then use `resume RUN_ID` if the [recovery runbook](docs/RECOVERY.md) says it is safe. Resume handles both forward execution and interrupted rollback. |
| Undo a verified change | `rollback RUN_ID` compensates eligible steps in reverse order. It stops at the first conflict and leaves completed compensation visible. |
| Find a previous run | `history` lists recorded runs. |

Use the same `--state-dir` for all commands in a run. A nonzero exit means Reversa could not establish the requested result. A timeout is not proof that a write failed. If a receipt no longer matches the target or an outcome remains uncertain, stop and inspect; there is no force flag.

## What Reversa guarantees

- **Pinned plans.** Apply uses the saved plan, not edited YAML. It checks the planned revisions before starting and uses conditional writes to protect against intervening changes.
- **Verified effects.** Each effect needs a provider receipt and readback. A batch is not one atomic transaction, and a partial run can leave verified changes in place.
- **No blind retries.** Resume skips verified work, preserves consumed retry budgets, and uses receipts to reconcile abandoned intents. A newer revision still counts as a conflict even when the value matches.
- **Limited rollback.** v0.1 rejects operations classified as irreversible or only conditionally reversible. It uses snapshots for eligible rollback and refuses to overwrite an independent change.

Run one batch at a time per state directory on trusted local storage. There are no distributed workers or dependency graphs. Journal and snapshot files can contain plaintext values; protect them and their backups. `plan --show-values` and `target get` can expose values to shell output or CI logs, and ordinary output still includes operation keys.

## Tests and contributing

```sh
CGO_ENABLED=1 go test -race ./...
go vet ./...
```

[GitHub Actions](https://github.com/zeitgeistz/reversa/actions) runs Linux and macOS checks. On Linux, pull requests also build the package and run a disposable apply, verify, paired database restore, and rollback drill. See the [release checklist](docs/RELEASE.md) for the build procedure and intended-host pilot.

- [Architecture](docs/ARCHITECTURE.md) and [provider contract](docs/PROVIDERS.md)
- [Implementation plan](docs/IMPLEMENTATION_PLAN.md) and [contributing guide](CONTRIBUTING.md)
- [Recovery runbook](docs/RECOVERY.md) and [security policy](SECURITY.md)

Licensed under [Apache-2.0](LICENSE).
