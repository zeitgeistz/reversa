#!/usr/bin/env python3
"""Exercise a reviewed Reversa release archive using newly generated test data."""
import argparse
import hashlib
import json
import os
import platform
from pathlib import Path
import shutil
import sqlite3
import subprocess
import sys
import tarfile
import tempfile
from contextlib import closing

from package_checks import check_package, checked_bytes


def require(condition, message):
    if not condition:
        raise SystemExit(message)


def sha256(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def db(path):
    return sqlite3.connect(path.as_uri() + "?mode=ro", uri=True)


def snapshot(path):
    with closing(db(path)) as conn:
        return dict((key, (rev, present, value)) for key, rev, present, value in
                    conn.execute("SELECT key,revision,present,value FROM entries"))


def backup(src, dst, foreign_keys=False):
    with closing(db(src)) as source, closing(sqlite3.connect(dst)) as dest:
        source.backup(dest)
        require(dest.execute("PRAGMA integrity_check").fetchall() == [("ok",)],
                "Backup failed integrity_check")
        if foreign_keys:
            require(not dest.execute("PRAGMA foreign_key_check").fetchall(),
                    "Journal backup failed foreign_key_check")


p = argparse.ArgumentParser(description=__doc__)
p.add_argument("archive", type=Path)
p.add_argument("trusted_sha256", help="Expected digest from the reviewed build, not an untrusted mirror")
p.add_argument("version", help="Expected candidate version (for example v0.1.0-rc.1)")
p.add_argument("--expected-revision", help="Require a clean Git build from this full commit ID")
a = p.parse_args()
require(sys.version_info >= (3, 11), "Needs Python 3.11 or newer")
require(platform.system() == "Linux" and platform.machine() == "x86_64", "Needs Linux x86-64")
os.umask(0o077)

with tempfile.TemporaryDirectory(prefix="reversa-pilot-") as tmp:
    root = Path(tmp).resolve()
    archive = root / "candidate.tar.gz"
    shutil.copyfile(a.archive, archive)
    digest = sha256(archive)
    require(digest == a.trusted_sha256.lower(), "Release archive checksum mismatch")
    binary = root / "reversa"
    with tarfile.open(archive, "r:gz") as tar:
        try:
            binary.write_bytes(checked_bytes(tar, "reversa"))
            glibc, dependencies = check_package(tar, binary, Path(__file__).resolve().parent.parent,
                                                expected_revision=a.expected_revision)
        except (ValueError, OSError, subprocess.TimeoutExpired) as err:
            raise SystemExit(f"Release package rejected: {err}") from None
    binary.chmod(0o700)

    def cli(*args, data=None):
        return subprocess.run([binary, *args], input=data, text=True, check=True,
                              stdout=subprocess.PIPE, timeout=120).stdout

    require(cli("--version").strip() == f"reversa version {a.version}", "Unexpected CLI version")
    target = root / "live.sqlite"
    initial, recovered = root / "journal", root / "recovered"
    pairs = root / "backups"
    for directory in (recovered, pairs):
        directory.mkdir(mode=0o700)
    cli("target", "init", target)
    cli("target", "set", target, "update", data="original")
    cli("target", "set", target, "delete", data="original")
    before = snapshot(target)
    plan = root / "plan.yaml"
    plan.write_text("version: 1\nname: disposable-release-pilot\nprovider:\n"
                    "  type: sqlite-kv\n  path: " + json.dumps(str(target)) + "\n"
                    "operations:\n"
                    "  - {key: update, action: set, value: changed}\n"
                    "  - {key: delete, action: delete}\n"
                    "  - {key: create, action: set, value: new}\n", encoding="utf-8")
    run = json.loads(cli("--state-dir", initial, "plan", plan, "--json"))
    rid = run["id"]
    require(len(run["steps"]) == 3 and snapshot(target) == before, "Dry run changed target")

    cli("--state-dir", initial, "apply", rid)
    cli("--state-dir", initial, "verify", rid)
    applied = snapshot(target)
    require({k: v[2] for k, v in applied.items() if v[1]} ==
            {"update": "changed", "create": "new"}, "Forward target values differ")

    jcopy, tcopy = pairs / "journal.sqlite", pairs / "target.sqlite"
    backup(initial / "journal.sqlite", jcopy, foreign_keys=True)
    backup(target, tcopy)
    dest_journal = recovered / "journal.sqlite"
    shutil.copyfile(jcopy, dest_journal)
    restored_target = root / "restored.sqlite"
    shutil.copyfile(tcopy, restored_target)
    require(sha256(jcopy) == sha256(dest_journal) and sha256(tcopy) == sha256(restored_target),
            "Restored files do not match captured backup set")
    # All writers and backup connections have exited. Preserve the old DB and
    # any sidecars together, at the same basename in a different directory.
    original = root / "original-apply-result"
    original.mkdir(mode=0o700)
    for suffix in ("", "-wal", "-shm", "-journal"):
        old = target.with_name(target.name + suffix)
        if old.exists():
            old.rename(original / old.name)
    restored_target.rename(target)
    cli("--state-dir", recovered, "verify", rid)
    require(snapshot(target) == applied, "Restored state differs from captured state")
    cli("--state-dir", recovered, "rollback", rid)
    cli("--state-dir", recovered, "verify", rid)
    after = snapshot(target)
    require({k: v[2] for k, v in after.items() if v[1]} ==
            {k: v[2] for k, v in before.items() if v[1]}, "Rollback did not restore original values")
    require(all(after[k][0] > applied[k][0] for k in applied), "Rollback revisions did not advance")
    print(json.dumps({"version": a.version, "archive_sha256": digest,
                      "platform": platform.platform(), "run_id": rid,
                      "glibc_required": glibc, "licenses_verified": dependencies,
                      "result": "PASS: dry-run, create/update/delete, backup, restore, rollback"}, indent=2))
