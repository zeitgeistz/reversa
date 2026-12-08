# Pilot and release checklist

## Supervised pilot

- Use Linux x86-64, the bundled `sqlite-kv` provider, and trusted local storage. This is a single-host tool for bounded batches, not a distributed execution service. Native Windows is not supported. macOS is configured in CI but is not part of pilot sign-off.
- Name the operator responsible for pausing a run and the approver for resuming it or reopening target access. Run a disposable test on the intended host first. Check the exact archive and runtime as described below; the binary targets Linux x86-64 with glibc and a standard x86-64 loader. The build's required glibc symbols must not exceed 2.34. This static ceiling is not a test on every distribution or on glibc 2.34 itself; use a build from source for an incompatible host.
- Use an explicit state directory. Start with a small, representative plan. Review the dry run, write down the run ID, and create a matched backup before the first live apply. Follow the [recovery runbook](RECOVERY.md) for a restore drill and stop conditions.
- During the pilot, keep the first batch supervised. After apply, run `reversa --state-dir "$STATE_DIR" verify "$RUN_ID"`. On drift or an uncertain result, stop. Inspect `status` before deciding whether `resume` or `rollback` is appropriate.

## Build and review

1. Use the Go patch pinned in CI and a Linux amd64 C toolchain. Build a candidate locally without creating a Git tag:

   ```sh
   bash scripts/package-linux.sh v0.1.0-rc.1
   cd dist
   sha256sum -c SHA256SUMS
   tar -xzf reversa-linux-amd64.tar.gz
   ./reversa --version
   ```

2. Run the same disposable recovery test as CI: `bash scripts/test-linux-package.sh v0.1.0-rc.1` from the repository root (Python 3.11+, GNU readelf, and the build Go toolchain/module cache). Before running the archive, the gate checks the ELF and glibc requirements, cross-checks build metadata, and compares archived dependency license/notice files against the build module cache. Linux pull requests use a synthetic version; release tags test the exact package that would be uploaded and reject it unless the binary reports a clean Git build from the commit identified by both the tag and the push event. To exercise that additional check locally from a clean checkout without creating a tag, pass an output directory followed by the full commit: `bash scripts/test-linux-package.sh v0.1.0-rc.1 dist "$(git rev-parse HEAD)"`. The script creates its own databases and does not read live data.
3. Record the reviewed Git commit, build toolchain and driver from `BUILD-INFO.txt`, and the bundled SQLite version. Confirm the package lists dependency notices. Run formatting checks, module verification, vet, tests with the race detector, and the Go advisory scan. Check bundled SQLite advisories separately.
4. On the intended host, run apply, verify, backup/restore, rollback and verification using only disposable data. Record the OS and result. A successful drill on a different host does not sign off the deployment environment.

## Publish only after approval

- Set a repository tag ruleset limiting `v*` tags to authorized maintainers, and enable private vulnerability reporting before making the project public.
- After approving the exact commit on `main`, a maintainer may push an approved tag, such as `v0.1.0-rc.1`. The workflow tests the tag, checks that its commit is on `main`, and creates a **draft**, not a public release.
- Verify the draft's archive, checksum and version against the approved candidate. Review the release notes and release scope, then publish explicitly. Keep RCs marked as prereleases and do not mark them latest.
