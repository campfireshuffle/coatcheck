#!/usr/bin/env bash
# Usage: run.sh PORT [--keep DIR]
# Builds the web UI, serves it with an in-memory API, drives every interaction in Chrome
# and fails on layout shift, long frames, or motion on anything but transform and opacity.
set -euo pipefail
checks=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$checks/../.." && pwd)
port=${1:-17991}
if [[ $port == --doctor ]]; then exec "$checks/doctor.sh" "${2:-17991}"; fi
keep=
if [[ ${2:-} == --keep ]]; then keep=${3:?--keep needs a folder}; mkdir -p "$keep"; fi
[[ $port =~ ^[0-9]+$ ]] && ((port > 1024 && port < 65536)) || { echo 'Expected an unprivileged TCP port' >&2; exit 1; }
[[ $(agent-browser --version) == 'agent-browser 0.45.0' ]] || { echo 'Install agent-browser@0.45.0 (see CONTRIBUTING.md)' >&2; exit 1; }
command -v ffmpeg >/dev/null || { echo 'Install ffmpeg (see CONTRIBUTING.md)' >&2; exit 1; }
chrome=${CHROMIUM:-}
if [[ -z $chrome ]]; then
  for candidate in chromium google-chrome '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'; do
    if command -v "$candidate" >/dev/null; then chrome=$(command -v "$candidate"); break; fi
  done
fi
[[ -n $chrome && $("$chrome" --version) == *'158.0.8127.108'* ]] || { echo 'CHROMIUM must name Chrome 158.0.8127.108 (see CONTRIBUTING.md)' >&2; exit 1; }
scratch=$(mktemp -d "${TMPDIR:-/tmp}/coatcheck-motion.XXXXXX")
mock_pid=
session=
cleanup() {
  if [[ -n $session ]]; then agent-browser --session "$session" close >/dev/null 2>&1 || true; fi
  if [[ -n $mock_pid ]]; then kill "$mock_pid" 2>/dev/null || true; wait "$mock_pid" 2>/dev/null || true; fi
  rm -rf "$scratch"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
start=$SECONDS
source_root=${COATCHECK_UI_SOURCE:-$root}
mkdir "$scratch/web"
for item in "$source_root"/web/*; do
  case $(basename "$item") in node_modules|dist) continue ;; esac
  cp -R "$item" "$scratch/web/"
done
if [[ ! -d $root/web/node_modules ]]; then (cd "$root/web" && pnpm install --frozen-lockfile); fi
ln -s "$root/web/node_modules" "$scratch/web/node_modules"
# The linked packages are run directly: pnpm here would relink them to this scratch folder.
(cd "$scratch/web" && node node_modules/vite/bin/vite.js build --logLevel error)
python3 - "$port" <<'PY'
import socket, sys
# Only a listener makes the port busy: the last run's closed connections may still linger.
with socket.socket() as listener:
    listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    listener.bind(('127.0.0.1', int(sys.argv[1])))
PY
python3 "$checks/mock.py" "$port" "$scratch/web/dist" >"$scratch/mock.log" 2>&1 &
mock_pid=$!
url=http://127.0.0.1:$port
python3 - "$port" "$mock_pid" "$scratch/mock.log" <<'PY'
import os, pathlib, socket, sys, time
port, pid, log = int(sys.argv[1]), int(sys.argv[2]), pathlib.Path(sys.argv[3])
end = time.monotonic() + 10
while time.monotonic() < end:
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        raise SystemExit(f'Mock API exited:\n{log.read_text()}')
    try:
        socket.create_connection(('127.0.0.1', port), timeout=.1).close()
        break
    except OSError:
        time.sleep(.05)
else:
    raise SystemExit('Mock API did not become ready')
PY
session="coatcheck-motion-$$"
ab() { agent-browser --session "$session" --executable-path "$chrome" --headed false "$@"; }
ab open >/dev/null
ab set viewport 1280 800 >/dev/null
ab set media light no-preference >/dev/null
ab network requests --clear >/dev/null
# Load once to warm Chrome's caches, then measure a reload: what is left is the page's own work,
# not the machine compiling the bundle for the first time.
ab open "$url" >/dev/null
ab wait '[data-row]' >/dev/null
ab reload >/dev/null
ab eval --stdin < "$checks/load.js" > "$scratch/load.json"
# On a fresh page, the system switches to dark and back; each step reports what moved.
ab eval --stdin < "$checks/theme.js" > "$scratch/theme-0.json"
ab set media dark no-preference >/dev/null
ab eval --stdin < "$checks/theme.js" > "$scratch/theme-1.json"
ab set media light no-preference >/dev/null
ab eval --stdin < "$checks/theme.js" > "$scratch/theme-2.json"
ab record start "$scratch/take.mp4" --fps 60 >/dev/null
ab eval --stdin < "$checks/probe.js" > "$scratch/probe.json"
ab record stop >/dev/null
ab network requests --json > "$scratch/requests.json"
mkdir "$scratch/frames"
ffmpeg -loglevel error -i "$scratch/take.mp4" -vf fps=60 "$scratch/frames/%05d.png"
if [[ -n $keep ]]; then cp -R "$scratch/take.mp4" "$scratch/frames" "$scratch/load.json" "$scratch/probe.json" "$keep/"; fi
python3 "$checks/assert.py" "$scratch" "$url"
printf 'Motion check completed in %ss\n' "$((SECONDS - start))"
