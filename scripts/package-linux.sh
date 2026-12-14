#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export GOOS=linux GOARCH=amd64 CGO_ENABLED=0 GOAMD64=v1
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
archive=deadman-go-linux-amd64.tar.gz

go build -mod=readonly -trimpath -o "$stage/deadman" .
cp README.md LICENSE deadman.conf "$stage/"

# Include the Go runtime and the modules actually linked for this target.
goroot=$(go env GOROOT)
license="$goroot/LICENSE"
if [[ ! -f "$license" ]]; then
  license="$goroot/../LICENSE" # Homebrew
fi
{
  go version
  cat "$license"
  go list -mod=readonly -deps -f '{{if and .Module (not .Module.Main)}}{{.Module.Path}} {{.Module.Version}} {{.Module.Dir}}{{end}}' . |
    LC_ALL=C sort -u |
    while read -r module version dir; do
      printf '\n\n%s %s\n' "$module" "$version"
      license="$dir/LICENSE"
      if [[ ! -f "$license" ]]; then
        license="$dir/LICENSE.txt"
      fi
      cat "$license"
      if [[ -f "$dir/NOTICE" ]]; then
        cat "$dir/NOTICE"
      fi
    done
} > "$stage/THIRD_PARTY_NOTICES"

mkdir -p dist
COPYFILE_DISABLE=1 tar -czf "dist/$archive" -C "$stage" deadman deadman.conf README.md LICENSE THIRD_PARTY_NOTICES
cd dist
shasum -a 256 "$archive" > SHA256SUMS
