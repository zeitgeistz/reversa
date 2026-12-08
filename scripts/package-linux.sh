#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."

version=${1:-}
if [[ ! "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9]+([.-][a-zA-Z0-9]+)*)?$ ]]; then
  printf 'Usage: bash scripts/package-linux.sh v0.1.0-rc.1 [output-directory]\n' >&2
  exit 2
fi

export GOOS=linux GOARCH=amd64 CGO_ENABLED=1 GOTOOLCHAIN=local
out=${2:-dist}
mkdir -p -- "$out"
out=$(cd -- "$out" && pwd)
stage=$(mktemp -d)
trap 'rm -rf -- "$stage"' EXIT
mkdir -- "$stage/THIRD-PARTY"
go build -mod=readonly -trimpath -ldflags "-X main.version=$version" -o "$stage/reversa" ./cmd/reversa
go version -m "$stage/reversa" | sed '1s/^[^:]*:/reversa:/' > "$stage/BUILD-INFO.txt"
cp -- LICENSE "$stage/LICENSE"
cp -- "$(go env GOROOT)/LICENSE" "$stage/THIRD-PARTY/Go-LICENSE"
cp -- "$(go env GOROOT)/PATENTS" "$stage/THIRD-PARTY/Go-PATENTS"
printf '%s\n' 'SQLite is distributed under its public-domain dedication: https://sqlite.org/copyright.html' > "$stage/THIRD-PARTY/SQLite.txt"

go list -mod=readonly -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}{{"\t"}}{{.Dir}}{{end}}{{end}}' ./cmd/reversa |
  sed '/^$/d' | LC_ALL=C sort -u > "$stage/modules"
shopt -s nullglob
while IFS=$'\t' read -r name dir; do
  license=("$dir"/LICENSE* "$dir"/COPYING*)
  if (( ${#license[@]} == 0 )); then
    printf 'Missing license for %s\n' "$name" >&2
    exit 1
  fi
  mkdir -p -- "$stage/THIRD-PARTY/$name"
  cp -- "${license[@]}" "$dir"/NOTICE* "$dir"/PATENTS* "$stage/THIRD-PARTY/$name/"
done < "$stage/modules"

tar -czf "$out/reversa-linux-amd64.tar.gz" -C "$stage" reversa LICENSE BUILD-INFO.txt THIRD-PARTY
(cd -- "$out" && sha256sum reversa-linux-amd64.tar.gz > SHA256SUMS)
