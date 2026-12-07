#!/bin/sh
# go-keyring v0.2.8's mock uses an unguarded map. Synchronize only the test
# provider, so concurrent profile refreshes test the daemon, not a mock map race.
set -eu
cd "$(dirname "$0")/../.."
scratch=${COATCHECK_AUTH_SCRATCH:-${TMPDIR:-/tmp}}
mkdir -p "$scratch"
build=$(mktemp -d "$scratch/coatcheck-auth-build.XXXXXX")
trap 'rm -rf "$build"' EXIT HUP INT TERM
module=$(go list -m -f '{{.Dir}}' github.com/zalando/go-keyring)
cp -R "$module" "$build/keyring"
chmod -R u+w "$build/keyring"
cp go.mod "$build/go.mod"
cp go.sum "$build/go.sum"
python3 - "$build/keyring/keyring_mock.go" <<'PY'
import pathlib
import sys
source = pathlib.Path(sys.argv[1])
text = source.read_text()
text = text.replace('package keyring\n', 'package keyring\n\nimport "sync"\n', 1)
text = text.replace('type mockProvider struct {', 'type mockProvider struct {\n mu sync.Mutex', 1)
for name in ['Set', 'Get', 'Delete', 'DeleteAll']:
    start = text.index('func (m *mockProvider) ' + name + '(')
    brace = text.index('{', start)
    text = text[:brace+1] + '\n m.mu.Lock(); defer m.mu.Unlock()' + text[brace+1:]
source.write_text(text)
PY
go mod edit -modfile="$build/go.mod" -replace="github.com/zalando/go-keyring=$build/keyring"
export COATCHECK_AUTH_SYNC_MOCK=1
export CGO_ENABLED=${CGO_ENABLED:-0}
go test -modfile="$build/go.mod" ./verification/auth -count=1 "$@"
