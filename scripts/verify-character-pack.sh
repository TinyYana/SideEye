#!/usr/bin/env bash
set -eu
cd "$(dirname "$0")/.."
scratch=$(mktemp -d)
trap 'if [ -f "$scratch/pet.test" ]; then unlink "$scratch/pet.test"; fi; rmdir "$scratch"' EXIT

GOPROXY=off go test -c -o "$scratch/pet.test" ./internal/pet
cd internal/pet
perl -e 'alarm 20; exec @ARGV' "$scratch/pet.test" -test.v -test.count=1 -test.run '^TestDefaultCharacterPack'
