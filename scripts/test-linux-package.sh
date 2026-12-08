#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."

version=${1:?Usage: bash scripts/test-linux-package.sh VERSION [output-directory]}
out=${2:-dist}
export PYTHONDONTWRITEBYTECODE=1
python3 -m unittest discover -s scripts -p test_package_checks.py
bash scripts/package-linux.sh "$version" "$out"
(cd -- "$out" && sha256sum -c SHA256SUMS)
read -r checksum _ < "$out/SHA256SUMS"
python3 scripts/disposable-pilot.py "$out/reversa-linux-amd64.tar.gz" "$checksum" "$version"
