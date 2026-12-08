# Reversa

**Know what changed when a batch job stops halfway through.**

Reversa is a command-line tool for running batches of configuration changes. It shows you what will change before you start, tracks what actually changed, and helps you decide whether to continue or undo the changes after an interruption.

## The problem

Suppose you queue 1,000 configuration changes and the process dies during step 438. The last log says the step started. Did the write happen? Running the batch again could repeat it. Undoing it could overwrite a newer edit.

![An interrupted batch: 437 verified changes, one uncertain write, and 562 not started.](docs/images/interrupted-batch.svg)

Reversa separates **verified**, **uncertain**, and **not started** work. It uses a saved plan and a persistent journal to resume without repeating confirmed writes. If it can’t establish what happened, or if another process changed the target, it stops for review.

## Build and try it

**You need:** Linux x86-64, Go 1.26.11, and a C compiler such as GCC. From the repository root:

```sh
CGO_ENABLED=1 go build -o ./reversa ./cmd/reversa
./reversa demo
```

The demo creates its own temporary SQLite database, then previews **one update and one deletion**. No target values are changed by the preview. Copy the **apply** command it prints to try those changes. Reuse that command with `verify` in place of `apply` to check the result, or `rollback` to undo the demo changes. Keep the same run ID and `--state-dir`.

You can remove the temporary directory printed by the demo when you’re done.

## How recovery works

![Reversa saves the plan, records intent, applies a conditional write, then checks the receipt and current revision.](docs/images/safe-recovery.svg)

1. **Plan.** Preview creates, updates, and deletions. The saved plan records the expected revisions so a stale plan can’t silently overwrite a newer change.
2. **Apply and verify.** Reversa records intent before each write. It updates a key only if its revision still matches, then checks the provider’s receipt and reads the target back.
3. **Recover.** Start with `status`. Resume skips confirmed work and retries only when the provider confirms the write didn’t commit and attempts remain. Rollback is separate: it uses saved snapshots to undo eligible changes in reverse order and stops before overwriting a later edit.

| What you want to do | Command |
| --- | --- |
| Preview and save a plan | `reversa plan FILE` |
| See where a run stopped | `reversa status RUN_ID` |
| Check that a completed run still matches the target | `reversa verify RUN_ID` |
| Continue an interrupted run or rollback | `reversa resume RUN_ID` |
| Undo eligible changes | `reversa rollback RUN_ID` |

Run commands against the same journal. If Reversa reports a conflict or an uncertain outcome, use the [recovery runbook](docs/RECOVERY.md) before continuing. There’s no force flag.

## What it supports today

The v0.1 release candidate is scoped to **supervised Linux x86-64 pilots**. Its only provider, `sqlite-kv`, sets and deletes text keys in a dedicated SQLite configuration store. It does not manage arbitrary SQLite schemas, run shell scripts, or change remote machines.

A batch is not one atomic transaction. Successful changes can remain after a stop. Rollback is explicit, and v0.1 rejects operations it cannot classify as reversible. Run one batch at a time per state directory. Keep the journal and target on trusted local storage; snapshots can contain plaintext values.

## Next steps

- **Run your own batch:** start with the [example YAML](examples/migration.yaml) and [operator runbook](docs/RECOVERY.md).
- **Understand the engine:** read the [architecture](docs/ARCHITECTURE.md) and [provider contract](docs/PROVIDERS.md).
- **Contribute:** see [CONTRIBUTING.md](CONTRIBUTING.md), the [release checklist](docs/RELEASE.md), and the [security policy](SECURITY.md).

Licensed under [Apache-2.0](LICENSE).
