#!/bin/sh
# go-keyring has no public way to install a Keychain. Build against a copy whose
# mock delegates to a mock error that is itself a Keychain, so the tests can
# hold and fail single Keychain calls.
set -eu
cd "$(dirname "$0")/../.."
scratch=${COATCHECK_CONCURRENCY_SCRATCH:-${TMPDIR:-/tmp}}
mkdir -p "$scratch"
build=$(mktemp -d "$scratch/coatcheck-concurrency-build.XXXXXX")
trap 'rm -rf "$build"' EXIT HUP INT TERM
module=$(go list -m -f '{{.Dir}}' github.com/zalando/go-keyring)
cp -R "$module" "$build/keyring"
chmod -R u+w "$build/keyring"
python3 - "$build/keyring/keyring_mock.go" <<'PY'
import pathlib
import sys
source = pathlib.Path(sys.argv[1])
text = source.read_text()
for name, call in [('Set', 'Set(service, user, pass)'), ('Get', 'Get(service, user)'), ('Delete', 'Delete(service, user)'), ('DeleteAll', 'DeleteAll(service)')]:
    start = text.index('func (m *mockProvider) ' + name + '(')
    brace = text.index('{', start)
    text = text[:brace+1] + '\n if k, ok := m.mockError.(Keyring); ok { return k.' + call + ' }' + text[brace+1:]
source.write_text(text)
PY
cp go.mod "$build/go.mod"
cp go.sum "$build/go.sum"
go mod edit -modfile="$build/go.mod" -replace="github.com/zalando/go-keyring=$build/keyring"
go test -modfile="$build/go.mod" ./verification/concurrency -count=1 "$@"
