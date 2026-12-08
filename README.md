# Reversa

**Preview a batch of configuration changes, verify what landed, and recover after an interruption.**

You queue 1,000 settings changes. The process stops during step 438. The log says the step started, but did SQLite save it? Rerunning the batch could repeat work. Restoring an old value could overwrite someone else's edit.

![An interrupted batch with 437 verified changes, one uncertain write, and 562 waiting.](docs/images/interrupted-batch.svg)

Reversa is an open-source command-line tool for operators who change many settings at once. It saves the exact batch you reviewed, checks each change against the target, and keeps a local journal you can inspect after a crash. Use it for tasks like updating routing defaults and removing old settings in a SQLite-backed configuration store.

## Build and try it

From the repository root on **Linux x86-64**, with **Go 1.26.11 or newer** and a C compiler such as GCC:

```sh
CGO_ENABLED=1 go build -o ./reversa ./cmd/reversa
./reversa demo
```

The demo creates a disposable target database and journal, then previews one update and one deletion. Copy the printed **apply** command to make those changes. Run the same command with **verify** in place of **apply** to check the result, then use **rollback** to undo the demo changes. Keep the printed run ID and `--state-dir` for each command. The demo prints the temporary directory so you can remove it afterward.

On a Windows host, build and run these commands inside an x86-64 Linux distribution under WSL 2 or a Linux guest in Hyper-V. Keep the checkout, journal, and target database on the Linux filesystem for the drill. Native Windows is outside the supported scope. The [pilot checklist](docs/RELEASE.md) describes the full disposable test for the intended Linux host.

## Plan a real batch

The bundled `sqlite-kv` provider manages text keys in Reversa's revisioned SQLite store. The [example plan](examples/migration.yaml) sets `routing.department` to `Operations` and deletes `routing.legacy-notice`. Adapt it to an existing `sqlite-kv` target.

```sh
./reversa plan migration.yaml
```

Review the preview and copy the exact `apply` command it prints. Planning saves the operations and their expected revisions without changing the target values. Apply uses the saved plan even if you edit the YAML afterward. Before writing, Reversa checks the planned revisions. Each write also checks its expected revision so a concurrent edit can cause a conflict instead of being overwritten.

## Recover a stopped run

Reversa records intent before each write. If the process stops before the journal records the result, Reversa checks the provider's durable receipt and reads the target's current revision before it decides what to do.

![Recovery decision diagram. Reversa records a confirmed write without repeating it, retries a proven non-commit when attempts remain, and stops on a conflict or insufficient evidence.](docs/images/safe-recovery.svg)

1. **Inspect.** Run `status RUN_ID` with the original state directory and target. An unfinished intent means the write may already have landed.
2. **Continue.** Follow the [recovery runbook](docs/RECOVERY.md) before using `resume RUN_ID`. Resume skips verified work. A matching receipt and revision let Reversa record the result without repeating the write. If the provider proves the write did not commit, Reversa can retry within the remaining attempt budget. Unclear outcomes and revision conflicts stop the run. A newer revision counts as a conflict even if the value matches.
3. **Undo when needed.** `rollback RUN_ID` restores eligible changes from snapshots in reverse order. It stops at the first conflict to protect later edits. If rollback itself is interrupted, use `resume RUN_ID` to continue it.

| Command | What it gives you |
| --- | --- |
| `history` | Recorded runs and their IDs |
| `status RUN_ID` | Run mode, step states, and redacted journal events |
| `pause RUN_ID` | A stop request at the next operation boundary |
| `verify RUN_ID` | A fresh check that the recorded result still matches the target |

## Supported scope

The v0.1 release candidate is scoped to **supervised Linux x86-64 pilots** with the bundled **`sqlite-kv`** provider. The provider works with its own key-value schema. Reversa runs locally, with one batch at a time per state directory on trusted storage.

Reversa applies changes one at a time, so verified changes can remain after a stop. Rollback is an explicit operation limited to eligible changes. The journal and snapshots can contain plaintext values. Protect both databases and their backups, and [back them up and restore them together](docs/RECOVERY.md#back-up-and-restore-a-matched-set).

[Architecture](docs/ARCHITECTURE.md) · [Provider contract](docs/PROVIDERS.md) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md) · [Apache-2.0 license](LICENSE)
