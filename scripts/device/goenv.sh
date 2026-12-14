#!/bin/bash
# Source this file: keeps every Go download and cache inside the project.
#   . scripts/device/goenv.sh
_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")/../.." && pwd)"
export GOMODCACHE="$_ROOT/.toolchain/gomod"
export GOCACHE="$_ROOT/.toolchain/gocache"
export GOFLAGS="-mod=vendor"
export GOPROXY="off"          # vendored dependencies only, no network at build time
export GONOSUMDB="*"
export GOTELEMETRY="off"
export CGO_ENABLED=0
unset _ROOT
