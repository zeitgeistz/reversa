# Security

Treat plan YAML, both SQLite databases including sidecars and backups, and explicit value output as sensitive. Snapshots and receipts contain plaintext provider data. Keep their directories owned by the runner, mode 0700, and their files mode 0600. Use encrypted disks where necessary, a least-privilege local account, and trusted parent directories on a local filesystem. Reversa does not protect against root, malicious same-user code, tampering with database files, or rollback of storage snapshots. Do not let unrelated processes write SQLite tables directly: use the target CLI or a contract-compliant provider. Never commit live state, secrets, YAML containing secrets, or operational logs to Git.

YAML contains no executable expressions, dynamic plugins or shell hooks. Parametrized SQL is used for input data. Resumability is not a guarantee of global atomicity. Unsupported formats and unproven reversibility fail closed.

Report suspected flaws privately through the repository's private vulnerability reporting if enabled once published. Until a project contact is established, do not post sensitive reproductions publicly.

## Release checks

CI pins the same Go patch in both test and release jobs. Run the Go advisory scan using the release toolchain and CGO settings. Before tagging, independently verify the bundled SQLite version against [SQLite release notes](https://sqlite.org/changes.html) and relevant upstream advisories: `govulncheck` is not a comprehensive audit of bundled C code. Re-run recovery and rollback tests whenever the driver or toolchain changes.
