#!/bin/sh
# The export check: every test the export doctor's mutants must fail.
# Arguments pass through to go test (the doctor adds -overlay, -count, -v).
set -eu
cd "$(dirname "$0")/../.."
exec go test ./cmd/coatcheck -run 'Export|OlderDaemon|DaemonOf' "$@"
