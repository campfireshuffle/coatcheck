#!/usr/bin/env bash
set -euo pipefail
checks=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$checks/../.." && pwd)
port=${1:-17990}
if [[ $port == --doctor ]]; then exec "$checks/doctor.sh" "${2:-17990}"; fi
[[ $port =~ ^[0-9]+$ ]] && ((port > 1024 && port < 65536)) || { echo 'Expected an unprivileged TCP port' >&2; exit 1; }
[[ $(agent-browser --version) == 'agent-browser 0.45.0' ]] || { echo 'Install agent-browser@0.45.0 (see README)' >&2; exit 1; }
chrome=${CHROMIUM:-}
if [[ -z $chrome ]]; then
  for candidate in chromium google-chrome '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'; do
    if command -v "$candidate" >/dev/null; then chrome=$(command -v "$candidate"); break; fi
  done
fi
[[ -n $chrome && $("$chrome" --version) == *'158.0.8127.108'* ]] || { echo 'CHROMIUM must name Chrome 158.0.8127.108 (see README)' >&2; exit 1; }
scratch=$(mktemp -d "${TMPDIR:-/tmp}/coatcheck-ui.XXXXXX")
daemon_pid=
session=
cleanup() {
  if [[ -n $session ]]; then agent-browser --session "$session" close >/dev/null 2>&1 || true; fi
  if [[ -n $daemon_pid ]]; then kill "$daemon_pid" 2>/dev/null || true; wait "$daemon_pid" 2>/dev/null || true; fi
  rm -rf "$scratch"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
start=$SECONDS
source_root=${COATCHECK_UI_SOURCE:-$root}
# Build a snapshot: neither Vite's output cleanup nor Go module updates touch the checkout.
mkdir "$scratch/source"
cp -R "$source_root/cmd" "$source_root/internal" "$scratch/source/"
cp "$source_root/go.mod" "$source_root/go.sum" "$scratch/source/"
mkdir "$scratch/source/web"
for item in "$source_root"/web/*; do
  case $(basename "$item") in node_modules|dist) continue ;; esac
  cp -R "$item" "$scratch/source/web/"
done
mkdir "$scratch/source/web/dist"
touch "$scratch/source/web/dist/.gitkeep"
if [[ ! -d $root/web/node_modules ]]; then (cd "$root/web" && pnpm install --frozen-lockfile); fi
ln -s "$root/web/node_modules" "$scratch/source/web/node_modules"
(cd "$scratch/source/web" && pnpm build)
(cd "$scratch/source" && GOFLAGS=-mod=mod go build -o "$scratch/coatcheck" ./cmd/coatcheck)
printf 'listen = "127.0.0.1:%s"\n' "$port" > "$scratch/config.toml"
python3 - "$port" <<'PY'
import socket, sys
with socket.socket() as listener:
    listener.bind(('127.0.0.1', int(sys.argv[1])))
PY
COATCHECK_CONFIG="$scratch/config.toml" "$scratch/coatcheck" serve >"$scratch/daemon.log" 2>&1 &
daemon_pid=$!
# Wait on socket readiness, but never drive another process already using the port.
python3 - "$port" "$daemon_pid" "$scratch/daemon.log" <<'PY'
import os, pathlib, socket, sys, time
port, pid = map(int, sys.argv[1:3])
end = time.monotonic() + 15
while time.monotonic() < end:
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        raise SystemExit(pathlib.Path(sys.argv[3]).read_text())
    if 'address already in use' in pathlib.Path(sys.argv[3]).read_text():
        raise SystemExit('Requested port is already in use')
    try:
        with socket.create_connection(('127.0.0.1', port), timeout=.1):
            if 'coatcheck listening' in pathlib.Path(sys.argv[3]).read_text():
                break
    except OSError:
        pass
    time.sleep(.05)
else:
    raise SystemExit('Daemon did not become ready')
PY
url=http://127.0.0.1:$port
fixture="{\"servers\":[{\"name\":\"demo\",\"url\":\"https://example.com/mcp\",\"accounts\":[{\"name\":\"example\",\"endpoint\":\"$url/demo/example/mcp\",\"signedIn\":false}]}]}"
for mode in normal reduced; do
  session="coatcheck-ui-$$-$mode"
  ab() { agent-browser --session "$session" --executable-path "$chrome" --headed false "$@"; }
  # Install the mocked status before the first application navigation.
  ab open >/dev/null
  ab network route "$url/api/status" --body "$fixture" >/dev/null
  if [[ $mode == reduced ]]; then
    ab set device 'iPhone 14' >/dev/null
    ab set media light reduced-motion >/dev/null
  else
    ab set viewport 1100 850 >/dev/null
    ab set media light no-preference >/dev/null
  fi
  ab open "$url" >/dev/null
  ab wait --text 'Sign in' >/dev/null
  ab eval --stdin < "$checks/check-ui.js" > "$scratch/$mode.json"
  ab close >/dev/null
  session=
done
python3 "$checks/assert-ui.py" "$scratch"
printf 'UI check completed in %ss\n' "$((SECONDS - start))"
