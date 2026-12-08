#!/usr/bin/env bash
set -eu
cd "$(dirname "$0")/.."
scratch=$(mktemp -d)
trap 'rm -f "$scratch/pet.test" "$scratch/tui.test"; rmdir "$scratch"' EXIT

GOPROXY=off go test -c -o "$scratch/pet.test" ./internal/pet
(cd internal/pet && perl -e 'alarm 20; exec @ARGV' "$scratch/pet.test" -test.v -test.count=1 -test.run '^TestDefaultCharacterPack')
GOPROXY=off go test -c -o "$scratch/tui.test" ./internal/tui
(cd internal/tui && perl -e 'alarm 20; exec @ARGV' "$scratch/tui.test" -test.v -test.count=1 -test.run '^TestDefaultTUIPack')
