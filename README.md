# Reversa

**Recoverable operations by design.**

Reversa is a local-first execution engine for administrative batches. It materializes a plan, records intent before each effect, verifies the result, and uses durable receipts to recover after an interruption. It never assumes that an operation is reversible or that a timeout means nothing happened.

The first supported provider is **sqlite-kv**, a versioned configuration store with compare-and-swap writes and transactional receipts. It supports setting and deleting text keys. This narrow scope makes the recovery rules testable rather than promising rollback for arbitrary shell scripts or APIs. There is no server, remote agent, web UI, or automatic rollback on failure.

The Linux amd64 release candidate is intended for supervised, single-host pilots with the bundled SQLite provider. Read the [pilot and release checklist](docs/RELEASE.md) before a live apply.

## Quick start

Go 1.26.11 or newer, a C compiler, and CGO are required. Linux is tested locally; the CI workflow also targets macOS. Windows is not supported yet. Build in the repository:

```sh
go build -o ./reversa ./cmd/reversa
```

Run a disposable example:

```sh
demo=$(mktemp -d)
cp examples/migration.yaml "$demo/migration.yaml"
./reversa target init "$demo/target/settings.sqlite"
printf %s Support | ./reversa target set "$demo/target/settings.sqlite" routing.department
./reversa --state-dir "$demo/journal" plan "$demo/migration.yaml" --show-values
```

Copy the **id** from the plan:

```sh
RUN_ID='paste-the-id-here'
./reversa --state-dir "$demo/journal" apply "$RUN_ID"
./reversa --state-dir "$demo/journal" status "$RUN_ID"
./reversa --state-dir "$demo/journal" verify "$RUN_ID"
./reversa --state-dir "$demo/journal" rollback "$RUN_ID"
./reversa --state-dir "$demo/journal" verify "$RUN_ID"
```

Use `resume RUN_ID` after a safely recoverable interruption, `pause RUN_ID` to stop at the next operation boundary, and `history` for run IDs. Commands return a nonzero exit status if they cannot establish the requested result. `status` includes append-only, redacted transition events. Operation keys appear in output, but values are hidden unless requested via `plan --show-values` or `target get`. Those two commands can expose sensitive values to terminal capture or CI logs.

## Guarantees and limits

- **Plan:** determines exact keys, actions, expected revisions and snapshots. It writes the local execution journal, not target values. Apply uses the saved plan, not edited YAML, and preflights revisions before starting.
- **Apply:** verifies a provider receipt and readback for each effect. Verification is per operation, not a global atomic snapshot. A partial run is possible and is kept in the journal.
- **Resume:** skips already verified steps. For abandoned intents it consults the authoritative receipt and checks the live target. ABA (a value changed away and back) is still drift because the revision increased.
- **Rollback:** compensates in reverse sequence and refuses to overwrite an independent edit. The first conflict stops the rollback, leaving any already verified compensation visible. A consumed retry budget is not reset by resume.
- **Unsupported/irreversible:** unknown YAML operations are rejected, and the coordinator refuses to apply a plan classified irreversible or only conditionally reversible. v0.1 deliberately does not offer a force flag or any built-in irreversible effect.
- **Scale:** one runner per state directory, sequential dispatch, explicit unique keys and bounded input. Operation dependencies are expressed by ordering only. No DAG, concurrent scheduling, SDK compatibility guarantee, remote provider, or multi-host access.

Read the [implementation plan](docs/IMPLEMENTATION_PLAN.md), [architecture](docs/ARCHITECTURE.md), [recovery guide](docs/RECOVERY.md), [provider guide](docs/PROVIDERS.md) and [security policy](SECURITY.md). Licensed under [Apache-2.0](LICENSE).
