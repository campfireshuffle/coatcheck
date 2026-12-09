#!/usr/bin/env bash
set -euo pipefail
checks=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$checks/../.." && pwd)
port=${1:-17990}
if [[ $port == --doctor ]]; then exec "$checks/doctor.sh" "${2:-17990}"; fi
[[ $port =~ ^[0-9]+$ ]] && ((port > 1024 && port < 65536)) || { echo 'Expected an unprivileged TCP port' >&2; exit 1; }
[[ $(agent-browser --version) == 'agent-browser 0.45.0' ]] || { echo 'Install agent-browser@0.45.0 (see CONTRIBUTING.md)' >&2; exit 1; }
chrome=${CHROMIUM:-}
if [[ -z $chrome ]]; then
  for candidate in chromium google-chrome '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'; do
    if command -v "$candidate" >/dev/null; then chrome=$(command -v "$candidate"); break; fi
  done
fi
[[ -n $chrome && $("$chrome" --version) == *'158.0.8127.108'* ]] || { echo 'CHROMIUM must name Chrome 158.0.8127.108 (see CONTRIBUTING.md)' >&2; exit 1; }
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
node --experimental-strip-types "$checks/check-api.mjs" "$source_root"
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
# The linked packages are run directly: pnpm here would relink them to this scratch folder.
(cd "$scratch/source/web" && node node_modules/typescript/bin/tsc -b && node node_modules/vite/bin/vite.js build)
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
pid=01900000-0000-7000-8000-00000000a001
wid=01900000-0000-7000-8000-00000000a002
rid=01900000-0000-7000-8000-00000000a003
fid=00000000-0000-7000-8000-000000000000
sid=01900000-0000-7000-8000-00000000b001
did=01900000-0000-7000-8000-00000000b002
lid=01900000-0000-7000-8000-00000000b004
ex="$url/v1/mcp/example-00000000a001/demo-00000000b001"
dk="$url/v1/mcp/work-00000000a002/docs-00000000b002"
rk="$url/v1/mcp/work-00000000a002/relay-00000000b004"
# demo is signed out in example; relay is signed in and docs is a missing folder, both in work; research is empty.
fixture="{\"listen\":\"127.0.0.1:$port\",\"profiles\":[{\"id\":\"$fid\",\"name\":\"default\",\"icon\":\"•\",\"servers\":[]},{\"id\":\"$pid\",\"name\":\"example\",\"servers\":[{\"id\":\"$sid\",\"name\":\"demo\",\"endpoint\":\"$ex\"}]},{\"id\":\"$rid\",\"name\":\"research\",\"icon\":\"🧪\",\"servers\":[]},{\"id\":\"$wid\",\"name\":\"work\",\"icon\":\"💼\",\"servers\":[{\"id\":\"$did\",\"name\":\"docs\",\"endpoint\":\"$dk\"},{\"id\":\"$lid\",\"name\":\"relay\",\"endpoint\":\"$rk\"}]}],\"servers\":[{\"id\":\"$sid\",\"name\":\"demo\",\"url\":\"https://example.com/mcp\",\"icon\":\"auto\",\"profile\":\"$pid\",\"endpoint\":\"$ex\",\"signedIn\":false},{\"id\":\"$did\",\"name\":\"docs\",\"dir\":\"~/docs\",\"icon\":\"auto\",\"profile\":\"$wid\",\"endpoint\":\"$dk\",\"unavailable\":\"folder ~/docs not found\"},{\"id\":\"$lid\",\"name\":\"relay\",\"url\":\"https://example.com/relay\",\"icon\":\"auto\",\"profile\":\"$wid\",\"endpoint\":\"$rk\",\"signedIn\":true}]}"
# solo has no profile; relay is in work.
oid=01900000-0000-7000-8000-00000000b003
so="$url/v1/mcp/default-000000000000/solo-00000000b003"
fallback="{\"listen\":\"127.0.0.1:$port\",\"profiles\":[{\"id\":\"$fid\",\"name\":\"default\",\"icon\":\"•\",\"servers\":[{\"id\":\"$oid\",\"name\":\"solo\",\"endpoint\":\"$so\"}]},{\"id\":\"$wid\",\"name\":\"work\",\"icon\":\"💼\",\"servers\":[{\"id\":\"$lid\",\"name\":\"relay\",\"endpoint\":\"$rk\"}]}],\"servers\":[{\"id\":\"$lid\",\"name\":\"relay\",\"url\":\"https://example.com/relay\",\"icon\":\"auto\",\"profile\":\"$wid\",\"endpoint\":\"$rk\",\"signedIn\":true},{\"id\":\"$oid\",\"name\":\"solo\",\"url\":\"https://example.com/mcp\",\"icon\":\"auto\",\"profile\":\"$fid\",\"endpoint\":\"$so\",\"signedIn\":true}]}"
# Status JSON the UI must survive: random icon labels (joiners, flags, RTL, zero-width,
# combining marks, long runs, Object.prototype names) on the fixture's profiles and nine more.
seed=${UI_FUZZ_SEED:-$RANDOM}
echo "icon fuzz seed $seed"
fuzz=$(python3 -c 'import json, random, sys
rng = random.Random(int(sys.argv[2]))
pieces = ["👩🏽‍💻", "👨‍👩‍👧‍👦", "🇫🇷", "🇯🇵", "🏴󠁧󠁢󠁳󠁣󠁴󠁿", "1️⃣", "שלום", "مرحبا", "\u202e", "\u200b", "\u200d", "\u2060", "\ufeff",
          "e\u0301\u0301\u0301", "Z\u0334\u0321\u031b\u0316\u0317\u0347\u0344\u033e\u035b", "abcdefghij", "WWWWWWWWWWWW", "constructor", "__proto__", " ", "🙂"]
status = json.loads(sys.argv[1])
status["profiles"] += [{"id": "01900000-0000-7000-8000-%012x" % (0xf000 + i), "name": "fuzz-%d" % i, "servers": []} for i in range(9)]
for i, profile in enumerate(p for p in status["profiles"] if p["name"] != "default"):
    # Every page shows at least one label of eight or more characters.
    profile["icon"] = "".join(rng.choice(pieces) for _ in range(rng.randint(1, 5))) + ("WWWWWWWWW" if i == 0 else "")
print(json.dumps(status))' "$fixture" "$seed")
# Enough servers in work for a second page, so its pager has an edge to reach.
many=$(python3 -c 'import json, sys
status = json.loads(sys.argv[1])
work = next(p for p in status["profiles"] if p["name"] == "work")
for i in range(25):
    sid, name = "01900000-0000-7000-8000-%012x" % (0xe000 + i), "page-%02d" % i
    endpoint = "%s/v1/mcp/work-00000000a002/%s" % (sys.argv[2], name)
    work["servers"].append({"id": sid, "name": name, "endpoint": endpoint})
    status["servers"].append({"id": sid, "name": name, "url": "https://example.com/%s" % name, "icon": "auto",
                              "profile": work["id"], "endpoint": endpoint, "signedIn": True})
print(json.dumps(status))' "$fixture" "$url")
# Each profile row: its height, where its name starts, and whether the label's visible ink stays in its tile.
layout='JSON.stringify({boundary: Boolean(document.querySelector("[data-error=grid]")), overflow: document.scrollingElement.scrollWidth - innerWidth,
  groups: [...document.querySelectorAll("[data-group]")].map(row => {
    const tile = row.querySelector("[aria-hidden]"), range = document.createRange()
    range.selectNodeContents(tile)
    let {left, top, right, bottom} = range.getBoundingClientRect()
    for (let el = tile; el; el = el.parentElement) {
      if (getComputedStyle(el).overflow === "visible") continue
      const box = el.getBoundingClientRect()
      left = Math.max(left, box.left); top = Math.max(top, box.top); right = Math.min(right, box.right); bottom = Math.min(bottom, box.bottom)
    }
    const box = tile.getBoundingClientRect()
    const inside = right - left <= 0 || bottom - top <= 0 || (left >= box.left - .5 && right <= box.right + .5 && top >= box.top - .5 && bottom <= box.bottom + .5)
    return {name: row.dataset.group, height: row.getBoundingClientRect().height, nameLeft: tile.nextElementSibling.getBoundingClientRect().left, inside}
  })})'
# Text fields that a password manager would still fill: each must carry every opt-out.
unguarded='JSON.stringify([...document.querySelectorAll("input:not([type=hidden], [type=radio], [type=checkbox]), textarea")].filter(el =>
  el.getAttribute("autocomplete") !== "off" || !el.hasAttribute("data-1p-ignore") || !el.hasAttribute("data-lpignore") ||
  !el.hasAttribute("data-bwignore") || el.getAttribute("data-form-type") !== "other").map(el => el.id || el.getAttribute("aria-label") || el.placeholder))'
for mode in normal reduced; do
  session="coatcheck-ui-$$-$mode"
  ab() { agent-browser --session "$session" --executable-path "$chrome" --headed false "$@"; }
  # Install the mocked status before the first application navigation.
  ab open >/dev/null
  ab network route "$url/v1/status" --body "$fixture" >/dev/null
  if [[ $mode == reduced ]]; then
    ab set device 'iPhone 14' >/dev/null
    ab set media light reduced-motion >/dev/null
  else
    ab set viewport 1100 850 >/dev/null
    ab set media light no-preference >/dev/null
  fi
  ab open "$url" >/dev/null
  ab wait --text 'Sign in' >/dev/null
  ab eval "$layout" > "$scratch/$mode-layout.json"
  ab eval --stdin < "$checks/check-ui.js" > "$scratch/$mode.json"
  # Accessibility rules on the open profile menu of Add server, from a fresh page.
  # Each reading waits for the menu's and dialog's animations, then for a closed one to unmount.
  settle='await new Promise(requestAnimationFrame); await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {})))
    for (let i = 0; i < 60 && document.querySelector(":is([data-slot=popover-content], [data-slot=dialog-content])[data-state=closed]"); i++) await new Promise(requestAnimationFrame)'
  ab open "$url" >/dev/null
  ab wait --text 'Sign in' >/dev/null
  ab click 'header [aria-label="Add server"]' >/dev/null
  ab wait '[data-picker="profile"]' >/dev/null
  ab eval "(async () => { $settle })()" >/dev/null
  ab click '[data-picker="profile"]' >/dev/null
  ab wait '[data-slot="dropdown-menu-content"]' >/dev/null
  ab eval "(async () => { $settle })()" >/dev/null
  ab a11y --json --selector '[data-slot=dropdown-menu-content]' > "$scratch/$mode-picker-axe.json"
  ab eval "$unguarded" > "$scratch/$mode-autofill-server.json"
  # Remove and Undo; Move to by keyboard and by drag; Duplicate.
  if [[ $mode == normal ]]; then
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-undo.js" > "$scratch/undo.json"
    ab eval --stdin < "$checks/check-profile.js" > "$scratch/profile.json"
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-move.js" > "$scratch/move.json"
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-drag.js" > "$scratch/drag-setup.json"
    # A real pointer drag: relay's row onto the research group.
    ab mouse move $(python3 -c 'import json,sys; b=json.loads(json.load(open(sys.argv[1])))["from"]; print(b[0], b[1])' "$scratch/drag-setup.json") >/dev/null
    ab mouse down >/dev/null
    for step in 1 2 3 4 5 6 7 8; do
      ab mouse move $(python3 -c 'import json,sys; d=json.loads(json.load(open(sys.argv[1]))); a,b=d["from"],d["to"]; t=int(sys.argv[2])/8; print(round(a[0]+(b[0]-a[0])*t), round(a[1]+(b[1]-a[1])*t))' "$scratch/drag-setup.json" "$step") >/dev/null
    done
    ab eval 'JSON.stringify({lifted: Boolean(document.querySelector("[data-lifted]")), over: [...document.querySelectorAll("[data-over]")].map(el => el.dataset.group || el.dataset.empty || el.dataset.row)})' > "$scratch/drag-over.json"
    if [[ -n ${UI_SHOTS:-} ]]; then ab screenshot "$UI_SHOTS/drag-$mode.png" >/dev/null; fi
    ab mouse up >/dev/null
    ab eval "(async () => { $settle; await new Promise(r => setTimeout(r, 300)); return JSON.stringify(window.__sent ?? []) })()" > "$scratch/drag.json"
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-icon.js" > "$scratch/icon.json"
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab click '[aria-label="More"]' >/dev/null
    ab wait '[data-slot="dropdown-menu-content"]' >/dev/null
    ab eval '[...document.querySelectorAll("[data-slot=dropdown-menu-item]")].find(el => el.textContent.trim() === "New profile").click()' >/dev/null
    ab wait '#profile-icon' >/dev/null
    ab eval "(async () => { $settle })()" >/dev/null
    ab click '#profile-icon' >/dev/null
    ab wait '[aria-label="Search emoji"]' >/dev/null
    ab eval "$unguarded" > "$scratch/autofill-profile.json"
    ab press Escape >/dev/null
    # Real Enter presses on the pager: a button that turns disabled must not drop focus to the page.
    ab network unroute "$url/v1/status" >/dev/null
    ab network route "$url/v1/status" --body "$many" >/dev/null
    ab open "$url" >/dev/null
    ab wait '[data-pager="work"]' >/dev/null
    ab focus '[data-pager="work"] [aria-label="Next page"]' >/dev/null
    for _ in 1 2; do
      ab press Enter >/dev/null
      ab eval "(async () => { $settle; return document.activeElement.getAttribute('aria-label') || document.activeElement.tagName })()"
    done > "$scratch/pager.txt"
    ab network unroute "$url/v1/status" >/dev/null
    ab network route "$url/v1/status" --body "$fallback" >/dev/null
    ab open "$url" >/dev/null
    ab wait '[data-group="work"]' >/dev/null
    ab eval --stdin < "$checks/check-fallback.js" > "$scratch/fallback.json"
    ab network unroute "$url/v1/status" >/dev/null
    ab network route "$url/v1/status" --body "$fixture" >/dev/null
  fi
  # The page must survive odd icon labels in the status JSON.
  ab network unroute "$url/v1/status" >/dev/null
  ab network route "$url/v1/status" --body "$fuzz" >/dev/null
  ab open "$url" >/dev/null
  ab wait '[data-group], [data-error=grid]' >/dev/null || true
  ab eval "$layout" > "$scratch/$mode-fuzz.json"
  ab close >/dev/null
  session=
done
python3 "$checks/assert-ui.py" "$scratch"
printf 'UI check completed in %ss\n' "$((SECONDS - start))"
