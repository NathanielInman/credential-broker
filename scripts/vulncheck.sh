#!/bin/sh
# Checks every module against the Go vulnerability database, with the Go
# version its releases are built with (go.mod's), not whatever is installed:
# a newer local Go would hide what the published binaries have.
set -eu
cd "$(dirname "$0")/.."
bad=""
for dir in . broker-dialog broker-board; do
  go=$(awk '$1 == "go" { print $2; exit }' "$dir/go.mod")
  echo "== $dir (go$go)"
  (cd "$dir" && GOTOOLCHAIN="go$go" go run golang.org/x/vuln/cmd/govulncheck@latest ./...) || bad="$bad $dir"
done
if [ -n "$bad" ]; then
  echo "error: govulncheck failed in:$bad (bump the go line or the dependency it names, then release)" >&2
  exit 1
fi
