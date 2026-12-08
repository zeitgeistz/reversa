"""Release-package checks that do not execute the candidate binary."""

import os
from pathlib import Path
import re
import subprocess


MAX_GLIBC = (2, 34)
LOADER = "/lib64/ld-linux-x86-64.so.2"


def require(condition, message):
    if not condition:
        raise ValueError(message)


def inspect(*args):
    proc = subprocess.run(args, text=True, capture_output=True, timeout=30,
                          env={**os.environ, "LC_ALL": "C", "GOPROXY": "off"})
    require(proc.returncode == 0, f"{args[0]} inspection failed: {proc.stderr.strip()}")
    return proc.stdout


def check_glibc(version_info):
    # Definitions describe what an object exports, not its runtime requirements.
    needs = re.search(r"^Version needs section[^\n]*\n([\s\S]*?)(?=^Version |\Z)",
                      version_info, re.MULTILINE)
    require(needs is not None, "No ELF version needs section")
    names = re.findall(r"\bName:\s+(GLIBC_\S+)", needs.group(1))
    require(names, "No GLIBC version requirements found")
    versions = []
    for name in names:
        require(re.fullmatch(r"GLIBC_[0-9]+(?:\.[0-9]+)+", name),
                f"Unsupported glibc requirement: {name}")
        versions.append(tuple(int(part) for part in name[6:].split(".")))
    maximum = max(versions)
    require(maximum <= MAX_GLIBC,
            f"GLIBC_{'.'.join(map(str, maximum))} exceeds release ceiling GLIBC_2.34")
    return ".".join(map(str, maximum))


def checked_bytes(tar, name):
    members = [member for member in tar.getmembers() if member.name == name]
    require(len(members) == 1 and members[0].isfile(),
            f"Expected one regular archive member: {name}")
    with tar.extractfile(members[0]) as f:
        data = f.read()
    require(data.strip(), f"Empty archive member: {name}")
    return data


def check_revision(build_info, expected_revision):
    require(re.fullmatch(r"[0-9a-f]{40}|[0-9a-f]{64}", expected_revision),
            "Expected a full Git commit ID")
    # Require each setting exactly once, even if duplicate values match.
    for key, expected in (("vcs", "git"), ("vcs.modified", "false"),
                          ("vcs.revision", expected_revision)):
        prefix = f"\tbuild\t{key}="
        values = [line[len(prefix):] for line in build_info if line.startswith(prefix)]
        require(values == [expected],
                f"Expected one embedded {key}={expected} in release binary")


def check_package(tar, binary, source, expected_revision=None):
    # All calls inspect bytes or repository metadata; the binary is not run.
    header = inspect("readelf", "-hW", str(binary))
    require(re.search(r"^\s*Class:\s+ELF64\s*$", header, re.MULTILINE)
            and re.search(r"^\s*Machine:\s+Advanced Micro Devices X86-64\s*$", header, re.MULTILINE),
            "Expected a Linux x86-64 ELF executable")
    phdrs = inspect("readelf", "-lW", str(binary))
    require(f"[Requesting program interpreter: {LOADER}]" in phdrs,
            "Unexpected Linux x86-64 program interpreter")
    dynamic = inspect("readelf", "-dW", str(binary))
    require(re.findall(r"\(NEEDED\).*?\[([^]]+)\]", dynamic) == ["libc.so.6"],
            "Unexpected dynamic library requirements")
    glibc = check_glibc(inspect("readelf", "-VW", str(binary)))

    actual = inspect("go", "version", "-m", str(binary)).splitlines()
    packaged = checked_bytes(tar, "BUILD-INFO.txt").decode("utf-8").splitlines()
    # The first line's pathname is intentionally replaced by the packager.
    require(actual and packaged and packaged[0].startswith("reversa:")
            and actual[0].split(":", 1)[1] == packaged[0].split(":", 1)[1]
            and actual[1:] == packaged[1:], "Packaged build info differs from binary")
    if expected_revision is not None:
        check_revision(actual, expected_revision)
    linked = [line.split() for line in actual if line.startswith("\tdep\t")]
    require(linked and all(len(line) == 4 for line in linked)
            and not any(line.startswith("\t=>\t") for line in actual),
            "Expected linked dependency versions without module replacements")
    modules = {name: version for _, name, version, _ in linked}
    require(len(modules) == len(linked), "Duplicate linked module")
    module_lines = inspect("go", "list", "-mod=readonly", "-m", "-f",
                           '{{.Path}}{{"\t"}}{{.Version}}{{"\t"}}{{.Dir}}',
                           *sorted(modules)).splitlines()
    locations = [line.split("\t") for line in module_lines]
    require(all(len(parts) == 3 and parts[2] for parts in locations)
            and len(locations) == len(modules)
            and {name: ver for name, ver, _ in locations} == modules,
            "Linked dependencies do not match the reviewed Go module cache")

    goroot = Path(inspect("go", "env", "GOROOT").strip())
    for name, file in {
        "LICENSE": source / "LICENSE",
        "THIRD-PARTY/Go-LICENSE": goroot / "LICENSE",
        "THIRD-PARTY/Go-PATENTS": goroot / "PATENTS",
    }.items():
        require(checked_bytes(tar, name) == file.read_bytes(), f"Attribution differs: {name}")
    checked_bytes(tar, "THIRD-PARTY/SQLite.txt")

    for name, _, directory in locations:
        origin = Path(directory)
        licenses = [path for pattern in ("LICENSE*", "COPYING*") for path in origin.glob(pattern)]
        require(licenses, f"No source license found for {name}")
        for file in licenses + list(origin.glob("NOTICE*")) + list(origin.glob("PATENTS*")):
            member = f"THIRD-PARTY/{name}/{file.name}"
            require(checked_bytes(tar, member) == file.read_bytes(),
                    f"Attribution differs: {member}")
    return glibc, len(modules)
