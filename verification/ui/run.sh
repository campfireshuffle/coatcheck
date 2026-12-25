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
node --experimental-strip-types "$checks/check-api.mjs" "$scratch/source"
# The linked packages are run directly: pnpm here would relink them to this scratch folder.
(cd "$scratch/source/web" && node node_modules/typescript/bin/tsc -b && node node_modules/vite/bin/vite.js build)
(cd "$scratch/source" && GOFLAGS=-mod=mod go build -o "$scratch/coatcheck" ./cmd/coatcheck)
printf 'listen = "127.0.0.1:%s"\n' "$port" > "$scratch/config.toml"
python3 - "$port" <<'PY'
import socket, sys
# Only a listener makes the port busy: the last run's closed connections may still linger.
with socket.socket() as listener:
    listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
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
sid=01900000-0000-7000-8000-00000000b001
did=01900000-0000-7000-8000-00000000b002
oid=01900000-0000-7000-8000-00000000b003
lid=01900000-0000-7000-8000-00000000b004
# demo is signed out in example; docs is a missing folder and relay is signed in, both in work;
# solo is in no profile; research is empty. relay has a site icon; demo's fails to load (the daemon serves no such host).
fixture=$(python3 -c 'import json, sys
url = sys.argv[1]
png = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
ids = dict(zip("pid wid rid sid did oid lid".split(), sys.argv[2:]))
def server(key, name, **rest):
    return {"id": ids[key], "name": name, "icon": "auto", "endpoint": "%s/v1/mcp/%s-%s" % (url, name, ids[key][-12:]), **rest}
servers = [server("sid", "demo", url="https://example.com/mcp", profiles=[ids["pid"]], signedIn=False, favicon="/v1/icons/missing.example.com?v=1"),
           server("did", "docs", transport="skills", dir="~/docs", profiles=[ids["wid"]], unavailable="folder ~/docs not found"),
           server("lid", "relay", url="https://example.com/relay", profiles=[ids["wid"]], signedIn=True, favicon=png),
           {**server("oid", "solo", url="https://solo.example.com/mcp", profiles=[], signedIn=True), "icon": "🐙"}]
profiles = [{"id": ids["pid"], "name": "example", "icon": "🧭", "servers": [ids["sid"]]},
            {"id": ids["rid"], "name": "research", "icon": "🧪", "servers": []},
            {"id": ids["wid"], "name": "work", "icon": "💼", "servers": [ids["did"], ids["lid"]]}]
print(json.dumps({"listen": url[7:], "admin": url + "/v1/admin/mcp", "config": "/home/me/.config/coatcheck/config.toml", "state": "/home/me/.local/state/coatcheck",
                  "profiles": profiles, "servers": servers}))' "$url" $pid $wid $rid $sid $did $oid $lid)
# Three stdio servers in no profile: memory runs, broken keeps exiting, slow is being checked;
# and team, a skills folder that skips two skills.
stdio=$(python3 -c 'import json, sys
status = json.loads(sys.argv[1])
def server(n, name, **rest):
    sid = "01900000-0000-7000-8000-00000000c%03d" % n
    return {"id": sid, "name": name, "icon": "auto", "transport": "stdio", "profiles": [], "signedIn": False,
            "endpoint": "%s/v1/mcp/%s-%s" % (sys.argv[2], name, sid[-12:]), **rest}
status["servers"] += [server(1, "memory", command="npx -y @modelcontextprotocol/server-memory", env={"DEBUG": "1", "TOKEN": "x"}, cwd="~/work", available=True),
                      server(2, "broken", command="uvx broken-mcp --config /Users/someone/.config/broken.toml", unavailable="keeps exiting: exit status 1: Error: TOKEN is not set",
                             stderr=["Starting", "Error: TOKEN is not set"]),
                      server(3, "slow", command="uvx slow-mcp", checking=True),
                      server(4, "team", dir="~/team", transport="skills", available=True,
                             skipped=["old: unexpected frontmatter field version", "draft: no description"])]
print(json.dumps(status))' "$fixture" "$url")
# URL servers in no profile at each sign-in state: gmail needs a client ID, legacy needs sign-in metadata and keyed an
# API key; vault's key is set; acme signs in as its own client, its secret set; drive is ready and offers a sign-in.
signin=$(python3 -c 'import json, sys
status = json.loads(sys.argv[1])
def server(n, name, **rest):
    sid = "01900000-0000-7000-8000-00000000d%03d" % n
    return {"id": sid, "name": name, "icon": "auto", "url": "https://%s.example.com/mcp" % name, "profiles": [], "signedIn": False,
            "endpoint": "%s/v1/mcp/%s-%s" % (sys.argv[2], name, sid[-12:]), **rest}
def failed(cause, name, flag):
    return {"cause": cause, "detail": "next: coatcheck server edit --server %s %s" % (name, flag)}
status["servers"] += [server(1, "gmail", signInState="needs client ID", signInNeeds="client_id", signInError=failed("server needs a client ID", "gmail", "--client-id ID")),
                      server(2, "legacy", signInState="needs sign-in metadata", signInNeeds="authorization_server", signInError=failed("publishes no sign-in metadata", "legacy", "--authorization-server URL")),
                      server(3, "keyed", apiKeyHeader="Authorization", signInMethod="API key", signInState="needs an API key", signInNeeds="api_key_value", next="coatcheck server edit --server keyed --api-key"),
                      server(4, "vault", apiKeyHeader="X-API-Key", apiKeySet=True, signInMethod="API key", signInState="key set"),
                      server(5, "acme", clientId="acme-client", clientSecretSet=True, scopes=["files.read"], signedIn=True, signInMethod="pre-registered", signInState="signed in"),
                      server(6, "drive", available=True, signInOffered=True)]
print(json.dumps(status))' "$fixture" "$url")
# The sign-in fixture with a config file that does not load.
locked=$(python3 -c 'import json, sys
status = json.loads(sys.argv[1])
status["configError"] = "config.toml is missing; restore it first"
print(json.dumps(status))' "$signin")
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
for i, profile in enumerate(status["profiles"]):
    # At least one label of eight or more characters.
    profile["icon"] = "".join(rng.choice(pieces) for _ in range(rng.randint(1, 5))) + ("WWWWWWWWW" if i == 0 else "")
print(json.dumps(status))' "$fixture" "$seed")
# Each sidebar profile: its height, where its name starts, and whether the label's visible ink stays in its tile.
layout='JSON.stringify({boundary: Boolean(document.querySelector("[data-error=grid]")), overflow: document.scrollingElement.scrollWidth - innerWidth,
  groups: [...document.querySelectorAll("[data-profile]")].map(row => {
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
    return {name: row.dataset.profile, height: row.getBoundingClientRect().height, nameLeft: tile.nextElementSibling.getBoundingClientRect().left, inside}
  })})'
# On a phone the sidebar is a sheet: open it before reading it.
sheet='(async () => { const t = document.querySelector("[data-sidebar=trigger]"); if (t && !document.querySelector("[data-slot=resizable-panel-group]")) { t.click();
  for (let i = 0; i < 120 && !document.querySelector("[data-mobile=true] [data-profile]"); i++) await new Promise(requestAnimationFrame) }
  await new Promise(requestAnimationFrame); await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {}))) })()'
# Text fields that a password manager would still fill: each must carry every opt-out.
unguarded='JSON.stringify([...document.querySelectorAll("input:not([type=hidden], [type=radio], [type=checkbox]), textarea")].filter(el =>
  el.getAttribute("autocomplete") !== "off" || !el.hasAttribute("data-1p-ignore") || !el.hasAttribute("data-lpignore") ||
  !el.hasAttribute("data-bwignore") || el.getAttribute("data-form-type") !== "other").map(el => el.id || el.getAttribute("aria-label") || el.placeholder))'
for mode in normal reduced; do
  session="coatcheck-ui-$$-$mode"
  ab() { agent-browser --session "$session" --executable-path "$chrome" --headed false --init-script "$checks/mock-mcp.js" "$@"; }
  # Install the mocked status before the first application navigation.
  ab open >/dev/null
  ab network route "$url/fixture/status" --body "$fixture" >/dev/null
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
  # Sign-in: the rows at each state and the server dialog's sign-in fields, on a laptop and on a phone, then at 320 px;
  # each run ends with Edit acme unfolded, for the accessibility rules. Then real keys through the fields.
  ab network unroute "$url/fixture/status" >/dev/null
  ab network route "$url/fixture/status" --body "$signin" >/dev/null
  if [[ $mode == reduced ]]; then widths='390 320'; else widths=1100; fi
  for width in $widths; do
    [[ $width != 320 ]] || ab set viewport 320 700 >/dev/null
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab mouse move 2 2 >/dev/null
    ab eval --stdin < "$checks/check-auth.js" > "$scratch/auth-$width.json"
    ab a11y --json --selector '[role=dialog]' > "$scratch/auth-$width-axe.json"
    if [[ -n ${UI_SHOTS:-} ]]; then ab screenshot "$UI_SHOTS/auth-$width.png" >/dev/null; fi
    # Real keys: Sign in on gmail, legacy and keyed opens the dialog at the field it needs; Enter saves the field and
    # the need ends. Focus comes back to Sign in, or, where the row has none left (keyed's key is set), to the row's
    # next control. Then gmail's plain Sign in: focus stays on its Waiting… and comes back to Sign in when the try
    # fails, whose toast and reason never show the CLI's next step; once one succeeds, it goes to the row's next control.
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab mouse move 2 2 >/dev/null
    ab eval --stdin < "$checks/check-return.js" >/dev/null
    : > "$scratch/return-$width.txt"
    for need in "gmail client_id {clientId: 'typed-value', signInState: 'not signed in', signInNeeds: '', signInError: null}" \
        "legacy authorization_server {authorizationServer: 'typed-value', signInState: 'not signed in', signInNeeds: '', signInError: null}" \
        "keyed api_key_value {apiKeySet: true, signInNeeds: '', signInState: 'key set'}"; do
      read -r name field fields <<< "$need"
      ab eval "__return.focus('$name')" >/dev/null
      ab press Enter >/dev/null
      ab eval "__return.fill('$name', '$field', $fields)" >/dev/null
      ab press Enter >/dev/null
      ab eval "__return.read('$name', row => row && !row.querySelector('[aria-label=\"Sign in to $name\"][aria-description^=\"Needs\"]'))" >> "$scratch/return-$width.txt"
    done
    next='; next: coatcheck server edit --server gmail --client-secret'
    ab eval "window.__mcp.fail = {text: 'sign-in failed: token request refused$next', cause: 'token request refused', detail: 'invalid_client: bad secret$next'}
      __return.hold('gmail', {signInError: {cause: 'token request refused', detail: 'invalid_client: bad secret$next'}})" >/dev/null
    ab eval "__return.focus('gmail')" >/dev/null
    ab press Enter >/dev/null
    ab eval '__return.done()' >> "$scratch/return-$width.txt"
    ab eval "__return.read('gmail', row => row?.querySelector('[aria-label=\"Sign in to gmail\"][aria-description^=\"Last try\"]'))" >> "$scratch/return-$width.txt"
    ab eval "window.__mcp.fail = null; __return.hold('gmail', {signedIn: true, signInError: null, signInState: 'signed in'})" >/dev/null
    ab eval "__return.focus('gmail')" >/dev/null
    ab press Enter >/dev/null
    ab eval '__return.done()' >> "$scratch/return-$width.txt"
    ab eval "__return.read('gmail', row => row?.querySelector('[data-status=\"signedIn\"]'))" >> "$scratch/return-$width.txt"
    # drive offers a sign-in it does not need: its Sign in starts one as on any server, Waiting… holds focus, and the
    # row's next control takes it once drive is signed in.
    ab eval "__return.hold('drive', {available: false, signInOffered: false, signedIn: true, signInState: 'signed in'})" >/dev/null
    ab eval "__return.focus('drive')" >/dev/null
    ab press Enter >/dev/null
    ab eval '__return.done()' >> "$scratch/return-$width.txt"
    ab eval "__return.read('drive', row => row?.querySelector('[data-status=\"signedIn\"]'))" >> "$scratch/return-$width.txt"
    # In No profile, the save in the dialog gmail's Sign in opened gives gmail a profile: the row leaves the list, and
    # focus goes to the next row's status control (keyed's Sign in), never to the page.
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab mouse move 2 2 >/dev/null
    ab eval --stdin < "$checks/check-return.js" >/dev/null
    ab eval "__return.view('No profile')" >> "$scratch/return-$width.txt"
    ab eval "__return.focus('gmail')" >/dev/null
    ab press Enter >/dev/null
    ab eval "__return.fill('gmail', 'client_id', {clientId: 'typed-value', signInState: 'not signed in', signInNeeds: '', signInError: null, profiles: ['$pid']})" >/dev/null
    ab press Enter >/dev/null
    ab eval "__return.read('gmail', row => !row)" >> "$scratch/return-$width.txt"
    # The same with the status answering only once the dialog has gone: focus is back on gmail's Sign in when the row
    # leaves, and goes on to keyed's.
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab mouse move 2 2 >/dev/null
    ab eval --stdin < "$checks/check-return.js" >/dev/null
    ab eval "__return.view('No profile')" >> "$scratch/return-$width.txt"
    ab eval "__return.focus('gmail')" >/dev/null
    ab press Enter >/dev/null
    ab eval "__return.fill('gmail', 'client_id', {clientId: 'typed-value', signInState: 'not signed in', signInNeeds: '', signInError: null, profiles: ['$pid']})" >/dev/null
    ab eval '__return.late()' >/dev/null
    ab press Enter >/dev/null
    ab eval "__return.read('gmail', row => !row)" >> "$scratch/return-$width.txt"
  done
  ab open "$url" >/dev/null
  ab wait --text 'Sign in' >/dev/null
  ab eval '(async () => { document.querySelector("header [aria-label=\"Add server\"]").click()
    for (let i = 0; i < 120 && !document.querySelector("[data-signin]"); i++) await new Promise(requestAnimationFrame)
    await new Promise(requestAnimationFrame); await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {})))
    document.querySelector("[data-signin] > [data-slot=collapsible-trigger]")?.focus() })()' >/dev/null
  # Where focus is and what the section shows, after each key. An arrow key moves focus in a zero-delay timer, and
  # timers of one delay run in order: one set after the key runs once focus has moved.
  keyed='(async () => { await new Promise(requestAnimationFrame); await new Promise(resolve => setTimeout(resolve))
    return JSON.stringify({focus: (el => el.id || `${el.getAttribute("role") ?? el.tagName} ${el.textContent.trim()}`)(document.activeElement),
    open: document.querySelector("[data-signin] > [data-slot=collapsible-trigger]")?.getAttribute("aria-expanded") ?? null,
    method: document.querySelector("[data-signin] [role=radio][aria-checked=true]")?.textContent.trim() ?? null}) })()'
  : > "$scratch/auth-keys-$mode.txt"
  for key in Enter Tab ArrowRight Tab Tab Shift+Tab Shift+Tab ArrowLeft Tab Enter Tab; do
    ab press "$key" >/dev/null
    ab eval "$keyed" >> "$scratch/auth-keys-$mode.txt"
  done
  ab network unroute "$url/fixture/status" >/dev/null
  ab network route "$url/fixture/status" --body "$fixture" >/dev/null
  if [[ $mode == reduced ]]; then ab set device 'iPhone 14' >/dev/null; fi
  ab open "$url" >/dev/null
  ab wait --text 'Sign in' >/dev/null
  ab eval "$sheet" >/dev/null
  ab eval "$layout" > "$scratch/$mode-layout.json"
  # Accessibility rules on the open profile picker of Add server, from a fresh page.
  # Each reading waits for the menu's and dialog's animations, then for a closed one to unmount.
  settle='await new Promise(requestAnimationFrame); await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {})))
    for (let i = 0; i < 60 && document.querySelector(":is([data-slot=popover-content], [data-slot=dialog-content])[data-state=closed]"); i++) await new Promise(requestAnimationFrame)'
  # Marks the grid's scroller so check-focus.js tells a grid resized in place from a new one; window.__resized
  # resolves on the scroller's first resize after this. keep returns only once the observer has seen the old size,
  # so the resize that follows is always a later observation, and keeps that size.
  keep='(async () => { const box = document.querySelector("[data-slot=table-container]"); box.__kept = true
    await new Promise(observed => { window.__resized = new Promise(resolve => { let seen = 0; new ResizeObserver(([entry]) => {
      if (seen++) resolve(); else { box.__size = `${entry.contentRect.width}x${entry.contentRect.height}`; observed() } }).observe(box) }) }) })()'
  # After the step, a new observer's first observation reports the scroller's size now. Only when it differs from the
  # kept size is a resize on its way to window.__resized; else the step left the grid as it was (a sidebar toggle that
  # does nothing) and this says so rather than waiting for a resize that never comes.
  resized='(async () => { const box = document.querySelector("[data-slot=table-container]")
    const size = await new Promise(seen => { const now = new ResizeObserver(([entry]) => { now.disconnect(); seen(`${entry.contentRect.width}x${entry.contentRect.height}`) }); now.observe(box) })
    if (size === box.__size) return false
    await window.__resized'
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
  # The action bar with demo and relay selected, and the colour contrast of the page around it.
  ab open "$url" >/dev/null
  ab wait --text 'Sign in' >/dev/null
  ab eval --stdin < "$checks/check-bar.js" > "$scratch/$mode-bar.json"
  ab a11y --json > "$scratch/$mode-bar-axe.json"
  if [[ -n ${UI_SHOTS:-} ]]; then ab screenshot "$UI_SHOTS/$mode-bar.png" >/dev/null; fi
  # The action bar over a list taller than the window, and an empty list's message (check-cover.js);
  # then focus through the grid, never under its sticky cells.
  ab open "$url" >/dev/null
  ab wait --text 'Sign in' >/dev/null
  ab eval --stdin < "$checks/check-cover.js" > "$scratch/$mode-cover.json"
  ab open "$url" >/dev/null
  ab wait --text 'Sign in' >/dev/null
  ab eval --stdin < "$checks/check-focus.js" > "$scratch/$mode-focus.json"
  # Focus again once the grid has resized in place: on the laptop a narrower window within one breakpoint, then
  # the sidebar hidden where the table still scrolls; on the phone, 320 px wide.
  if [[ $mode == normal ]]; then resizes='1050 sidebar'; else resizes=320; fi
  for resize in $resizes; do
    [[ $resize != sidebar ]] || ab set viewport 800 850 >/dev/null
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval "$keep" >/dev/null
    case $resize in
      sidebar) ab click 'header [data-sidebar="trigger"]' >/dev/null ;;
      320) ab set viewport 320 700 >/dev/null ;;
      *) ab set viewport "$resize" 850 >/dev/null ;;
    esac
    ab eval "$resized; $settle; return true })()" > "$scratch/resized-$resize.json"
    ab eval --stdin < "$checks/check-focus.js" > "$scratch/resize-focus-$resize.json"
  done
  if [[ $mode == reduced ]]; then ab set device 'iPhone 14' >/dev/null; else ab set viewport 1100 850 >/dev/null; fi
  # On the phone, the table scrolled sideways: what names a row and its actions stay put.
  if [[ $mode == reduced ]]; then
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-sticky.js" > "$scratch/sticky.json"
    # 320 px wide, as 1280 px at 400 % zoom.
    ab set viewport 320 700 >/dev/null
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-focus.js" > "$scratch/320-focus.json"
    # With the stdio servers too, every status word is whole.
    ab network unroute "$url/fixture/status" >/dev/null
    ab network route "$url/fixture/status" --body "$stdio" >/dev/null
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-words.js" > "$scratch/320-words.json"
    ab network unroute "$url/fixture/status" >/dev/null
    ab network route "$url/fixture/status" --body "$fixture" >/dev/null
    ab set device 'iPhone 14' >/dev/null
  fi
  if [[ $mode == normal ]]; then
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-undo.js" > "$scratch/undo.json"
    ab eval --stdin < "$checks/check-profile.js" > "$scratch/profile.json"
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-signin.js" > "$scratch/signin.json"
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-tags.js" > "$scratch/tags.json"
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-hold.js" > "$scratch/hold.json"
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-select.js" > "$scratch/select.json"
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-grid.js" > "$scratch/grid.json"
    if [[ -n ${UI_SHOTS:-} ]]; then ab screenshot "$UI_SHOTS/grid.png" >/dev/null; fi
    # How far the grid scrolls sideways beside the sidebar on a laptop and a wider screen.
    for width in 1280 1500; do
      ab set viewport "$width" 850 >/dev/null
      ab open "$url" >/dev/null
      ab wait --text 'Sign in' >/dev/null
      ab eval 'JSON.stringify((box => box && box.scrollWidth - box.clientWidth)(document.querySelector("[data-slot=table-container]")))' > "$scratch/fits-$width.json"
    done
    ab set viewport 1100 850 >/dev/null
    # Real pointer drags of relay: onto research adds the tag, from All and from work alike;
    # with demo selected too, both go.
    for drag in add profile multi; do
      ab open "$url" >/dev/null
      ab wait --text 'Sign in' >/dev/null
      if [[ $drag == profile ]]; then ab click '[data-profile="work"] [data-sidebar="menu-button"]' >/dev/null; ab wait '[data-title]' >/dev/null; fi
      if [[ $drag == multi ]]; then ab click '[aria-label="Select demo"]' >/dev/null; ab click '[aria-label="Select relay"]' >/dev/null; ab wait '[data-bar]' >/dev/null; fi
      ab eval --stdin < "$checks/check-drag.js" > "$scratch/drag-$drag-setup.json"
      ab mouse move $(python3 -c 'import json,sys; b=json.loads(json.load(open(sys.argv[1])))["from"]; print(b[0], b[1])' "$scratch/drag-$drag-setup.json") >/dev/null
      ab mouse down >/dev/null
      for step in 1 2 3 4 5 6 7 8; do
        ab mouse move $(python3 -c 'import json,sys; d=json.loads(json.load(open(sys.argv[1]))); a,b=d["from"],d["to"]; t=int(sys.argv[2])/8; print(round(a[0]+(b[0]-a[0])*t), round(a[1]+(b[1]-a[1])*t))' "$scratch/drag-$drag-setup.json" "$step") >/dev/null
      done
      ab eval 'JSON.stringify({lifted: document.querySelector("[data-lifted]")?.getBoundingClientRect(), count: document.querySelector("[data-lifted] [data-count]")?.textContent ?? null,
        dim: [...document.querySelectorAll("[data-dragging]")].map(row => getComputedStyle(row).opacity),
        over: [...document.querySelectorAll("[data-over]")].map(el => el.dataset.profile)})' > "$scratch/drag-$drag-over.json"
      if [[ -n ${UI_SHOTS:-} ]]; then ab screenshot "$UI_SHOTS/drag-$drag.png" >/dev/null; fi
      ab mouse up >/dev/null
      ab eval "(async () => { $settle; await new Promise(r => setTimeout(r, 300)); return JSON.stringify(window.__mcp.sent) })()" > "$scratch/drag-$drag.json"
    done
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-icon.js" > "$scratch/icon.json"
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-copy.js" > "$scratch/copy.json"
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-dialogs.js" > "$scratch/dialogs.json"
    # Edit… on work in a fresh page, then the icon tile and at once real keys: they search, they never rename.
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval '(async () => { const t = document.querySelector("[aria-label=\"Actions for work\"]"); t.focus()
      t.dispatchEvent(new KeyboardEvent("keydown", {key: "Enter", bubbles: true, cancelable: true}))
      for (let i = 0; i < 120 && !document.querySelector("[data-slot=dropdown-menu-content][data-state=open]"); i++) await new Promise(requestAnimationFrame)
      ;[...document.querySelectorAll("[role=menuitem]")].find(el => el.textContent.trim() === "Edit…")?.click() })()' >/dev/null
    # A variant without the dialog or the picker fails on the reading below, not here.
    ab wait '#profile-icon' >/dev/null || true
    # The picker's code loads with the dialog, before its tile is pressed.
    ab eval '(async () => { const loaded = () => performance.getEntriesByType("resource").some(e => /emoji-picker/.test(e.name))
      for (let i = 0; i < 120 && !loaded(); i++) await new Promise(requestAnimationFrame)
      return JSON.stringify(loaded()) })()' > "$scratch/emoji-preload.json"
    # Keys typed while the picker loads land in the field standing in for its search. Once the picker has
    # replaced that field, its own search has focus, so keys typed then reach it too.
    ab click '#profile-icon' >/dev/null || true
    for key in p i z; do ab press "$key" >/dev/null; done
    ab wait '[frimousse-root] [aria-label="Search emoji"]' >/dev/null || true
    for key in z a; do ab press "$key" >/dev/null; done
    ab eval 'JSON.stringify({name: document.querySelector("#profile-name")?.value ?? null, search: document.querySelector("[frimousse-root] [aria-label=\"Search emoji\"]")?.value ?? null})' > "$scratch/emoji.json"
    # Delete research, then hold the pointer on its toast for 8 s: nothing is sent. Off the toast, the undo window runs out.
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval '(async () => { window.__mcp.sent = []; const b = document.querySelector("[data-profile=research] [data-sidebar=menu-button]"), {left, top} = b.getBoundingClientRect()
      b.dispatchEvent(new MouseEvent("contextmenu", {bubbles: true, cancelable: true, clientX: left + 20, clientY: top + 10, button: 2}))
      for (let i = 0; i < 120 && !document.querySelector("[data-slot=context-menu-content][data-state=open]"); i++) await new Promise(requestAnimationFrame)
      ;[...document.querySelectorAll("[data-slot=context-menu-item]")].find(el => el.textContent.trim() === "Delete")?.click()
      for (let i = 0; i < 120 && !document.querySelector("[data-sonner-toast][data-mounted=true]"); i++) await new Promise(requestAnimationFrame)
      await new Promise(requestAnimationFrame); await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {}))) })()' >/dev/null
    # The toast has stopped moving, so the pointer lands on it.
    ab hover '[data-sonner-toast]' >/dev/null || true
    ab eval '(async () => { await new Promise(r => setTimeout(r, 8000))
      return JSON.stringify({sent: window.__mcp.sent, toast: Boolean(document.querySelector("[data-sonner-toast]")), hidden: !document.querySelector("[data-profile=research]")}) })()' > "$scratch/undo-hover.json"
    ab mouse move 2 2 >/dev/null
    ab eval '(async () => { const start = performance.now(); while (performance.now() - start < 9000 && !window.__mcp.sent.length) await new Promise(r => setTimeout(r, 50))
      return JSON.stringify({sent: window.__mcp.sent, ms: Math.round(performance.now() - start)}) })()' > "$scratch/undo-leave.json"
    # Delete research, then ⌥T to its toast and Tab away: the undo window runs out as it does for a pointer.
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab mouse move 2 2 >/dev/null
    ab eval '(async () => { window.__mcp.sent = []; const b = document.querySelector("[data-profile=research] [data-sidebar=menu-button]"), {left, top} = b.getBoundingClientRect()
      b.dispatchEvent(new MouseEvent("contextmenu", {bubbles: true, cancelable: true, clientX: left + 20, clientY: top + 10, button: 2}))
      for (let i = 0; i < 120 && !document.querySelector("[data-slot=context-menu-content][data-state=open]"); i++) await new Promise(requestAnimationFrame)
      ;[...document.querySelectorAll("[data-slot=context-menu-item]")].find(el => el.textContent.trim() === "Delete")?.click()
      for (let i = 0; i < 120 && !document.querySelector("[data-sonner-toast][data-mounted=true]"); i++) await new Promise(requestAnimationFrame)
      for (let i = 0; i < 120 && document.querySelector("[data-slot=context-menu-content]"); i++) await new Promise(requestAnimationFrame) })()' >/dev/null
    ab press Alt+t >/dev/null
    ab eval 'JSON.stringify(Boolean(document.activeElement?.closest("[data-sonner-toaster]")))' > "$scratch/undo-keys-in.json"
    for _ in 1 2 3; do
      [[ $(ab eval 'Boolean(document.activeElement?.closest("[data-sonner-toaster]"))') == true ]] || break
      ab press Tab >/dev/null
    done
    ab eval '(async () => { const start = performance.now(); while (performance.now() - start < 9000 && !window.__mcp.sent.length) await new Promise(r => setTimeout(r, 50))
      return JSON.stringify({sent: window.__mcp.sent, ms: Math.round(performance.now() - start)}) })()' > "$scratch/undo-keys.json"
    # Accessibility rules on Settings.
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval '[...document.querySelectorAll("[data-sidebar=menu-button]")].find(b => b.textContent.trim() === "Settings")?.click()' >/dev/null
    ab wait '[role="dialog"]' >/dev/null || true
    ab eval "(async () => { $settle })()" >/dev/null
    ab a11y --json --selector '[role=dialog]' > "$scratch/settings-axe.json"
    # Sidebar rows at rest with work chosen, with the pointer on example's ⋯, then on work's.
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab click '[data-profile="work"] [data-sidebar="menu-button"]' >/dev/null
    ab hover '[data-title]' >/dev/null
    ab eval "(async () => { $settle })()" >/dev/null
    ab eval --stdin < "$checks/check-hover.js" > "$scratch/hover-0.json"
    ab hover '[aria-label="Actions for example"]' >/dev/null
    ab eval "(async () => { $settle })()" >/dev/null
    ab eval --stdin < "$checks/check-hover.js" > "$scratch/hover-1.json"
    if [[ -n ${UI_SHOTS:-} ]]; then ab screenshot "$UI_SHOTS/hover.png" >/dev/null; fi
    ab hover '[aria-label="Actions for work"]' >/dev/null
    ab eval "(async () => { $settle })()" >/dev/null
    ab eval --stdin < "$checks/check-hover.js" > "$scratch/hover-2.json"
    # Drag the sidebar's edge 80 px right with a real pointer, reload, hide it, reload, hide and show it.
    # Each step reads the sidebar's width and whether it can take focus.
    sidebar='JSON.stringify({width: document.querySelector("[data-slot=resizable-panel]#sidebar")?.getBoundingClientRect().width,
      inert: document.querySelector("[data-slot=resizable-panel]#sidebar")?.inert, handle: (r => r && [Math.round(r.left + r.width / 2), Math.round(r.top + r.height / 2)])(document.querySelector("[data-slot=resizable-handle]")?.getBoundingClientRect())})'
    # A toggle resizes the panel first; the sidebar turns inert on the render after.
    agree='for (let i = 0, p = document.querySelector("#sidebar"); i < 60 && (p.getBoundingClientRect().width === 0) !== p.inert; i++) await new Promise(requestAnimationFrame)'
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval "$sidebar" > "$scratch/resize-0.json"
    read -r x y < <(python3 -c 'import json,sys; print(*json.loads(json.load(open(sys.argv[1])))["handle"])' "$scratch/resize-0.json")
    ab mouse move "$x" "$y" >/dev/null
    ab mouse down >/dev/null
    for step in 1 2 3 4; do ab mouse move "$((x + step * 20))" "$y" >/dev/null; done
    ab mouse up >/dev/null
    ab eval "$sidebar" > "$scratch/resize-1.json"
    if [[ -n ${UI_SHOTS:-} ]]; then ab screenshot "$UI_SHOTS/resized.png" >/dev/null; fi
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval "$sidebar" > "$scratch/resize-2.json"
    # A wider window shows the sidebar as wide in pixels.
    ab set viewport 1500 850 >/dev/null
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval "$sidebar" > "$scratch/resize-wide.json"
    ab set viewport 1100 850 >/dev/null
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab click 'header [data-sidebar="trigger"]' >/dev/null
    ab eval "(async () => { $settle; $agree; return $sidebar })()" > "$scratch/resize-3.json"
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval "$sidebar" > "$scratch/resize-4.json"
    ab click 'header [data-sidebar="trigger"]' >/dev/null
    ab eval "(async () => { $settle; $agree; return $sidebar })()" > "$scratch/resize-5.json"
    if [[ -n ${UI_SHOTS:-} ]]; then ab screenshot "$UI_SHOTS/hidden.png" >/dev/null; fi
    ab click 'header [data-sidebar="trigger"]' >/dev/null
    ab eval "(async () => { $settle; $agree; return $sidebar })()" > "$scratch/resize-6.json"
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab click '[aria-label="New profile"]' >/dev/null
    ab wait '#profile-icon' >/dev/null
    ab eval "(async () => { $settle })()" >/dev/null
    ab click '#profile-icon' >/dev/null
    # The picker's own search, not the field that stands in while it loads.
    ab wait '[frimousse-root] [aria-label="Search emoji"]' >/dev/null
    ab eval "$unguarded" > "$scratch/autofill-profile.json"
    ab press Escape >/dev/null
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-delete.js" > "$scratch/delete.json"
    ab eval 'JSON.stringify(Boolean(document.querySelector("[data-config-error]")))' > "$scratch/unlocked.json"
    # stdio servers: their rows, then Add server and Edit on stdio; the Add dialog stays open for its rules,
    # then for how it fits a laptop and a phone.
    ab network unroute "$url/fixture/status" >/dev/null
    ab network route "$url/fixture/status" --body "$stdio" >/dev/null
    ab set viewport 1280 800 >/dev/null
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-stdio.js" > "$scratch/stdio.json"
    ab eval "(async () => { $settle })()" >/dev/null
    ab a11y --json --selector '[role=dialog]' > "$scratch/stdio-axe.json"
    if [[ -n ${UI_SHOTS:-} ]]; then ab screenshot "$UI_SHOTS/stdio.png" >/dev/null; fi
    for size in '1280 800' '390 844' '390 500'; do
      ab set viewport $size >/dev/null
      ab eval --stdin < "$checks/check-stdio-fit.js" > "$scratch/stdio-fit-${size// /x}.json"
      if [[ -n ${UI_SHOTS:-} ]]; then ab screenshot "$UI_SHOTS/stdio-fit-${size// /x}.png" >/dev/null; fi
    done
    ab set viewport 1100 850 >/dev/null
    # A real Tab from broken's checkbox, then from team's, lands on its status dot and opens its tooltip.
    for name in broken team; do
      ab open "$url" >/dev/null
      ab wait --text 'Sign in' >/dev/null
      ab mouse move 2 2 >/dev/null
      ab eval "document.querySelector('[aria-label=\"Select $name\"]')?.focus()" >/dev/null
      ab press Tab >/dev/null
      ab eval --stdin < "$checks/check-status.js" > "$scratch/status-$name.json"
    done
    # The reason a real Tab opens on broken's dot stays until the user moves on: a new reason shows in it, focus kept;
    # Escape, a press outside it and Tab away close it; a dot that loses its reason loses the bubble too. demo's
    # Sign in, after a failed try, shows that reason the same way. A press on team's dot closes the reason hover opened.
    tab() { ab eval "document.querySelector('[aria-label=\"Select $1\"]')?.focus()" >/dev/null; ab press Tab >/dev/null; }
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab mouse move 2 2 >/dev/null
    ab eval --stdin < "$checks/check-reason.js" >/dev/null
    tab broken
    ab eval '__reason.read(true)' > "$scratch/reason-open.json"
    ab eval "__reason.change('broken', {unavailable: 'keeps exiting: exit status 5: zap'},
      row => row.querySelector('[data-status]')?.getAttribute('aria-description')?.includes('zap'))" >/dev/null
    ab eval '__reason.read(true)' > "$scratch/reason-change.json"
    ab press Escape >/dev/null
    ab eval '__reason.read()' > "$scratch/reason-escape.json"
    tab broken
    ab eval '__reason.read(true)' >/dev/null
    # A press beside the grid that keeps focus where it is: only the press closes the reason.
    ab eval "document.addEventListener('mousedown', (event) => event.preventDefault(), {once: true, capture: true})" >/dev/null
    ab mouse move 1050 820 >/dev/null
    ab mouse down >/dev/null
    ab mouse up >/dev/null
    ab eval '__reason.read()' > "$scratch/reason-outside.json"
    tab broken
    ab eval '__reason.read(true)' >/dev/null
    ab press Tab >/dev/null
    ab eval '__reason.read()' > "$scratch/reason-blur.json"
    tab broken
    ab eval '__reason.read(true)' >/dev/null
    ab eval "__reason.change('broken', {unavailable: '', available: true}, row => row.querySelector('[data-status]')?.dataset.status === 'available')" >/dev/null
    ab eval '__reason.read()' > "$scratch/reason-ready.json"
    ab eval "__reason.change('demo', {signInError: {cause: 'the browser closed', detail: 'no answer'}}, row => row.querySelector('[aria-description]'))" >/dev/null
    tab demo
    ab eval '__reason.read(true)' > "$scratch/reason-signin.json"
    ab press Escape >/dev/null
    ab eval '__reason.read()' > "$scratch/reason-signin-escape.json"
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-reason.js" >/dev/null
    ab hover 'tr:has([aria-label="Actions for team"]) [data-status]' >/dev/null
    ab eval '__reason.read(true)' > "$scratch/reason-hover.json"
    ab mouse down >/dev/null
    ab mouse up >/dev/null
    ab eval '__reason.read()' > "$scratch/reason-press.json"
    # At 320 px the Tab to broken's dot scrolls the grid sideways, from its start and from its end: the reason stays.
    ab set viewport 320 568 >/dev/null
    for at in start end; do
      ab open "$url" >/dev/null
      ab wait --text 'Sign in' >/dev/null
      ab mouse move 2 2 >/dev/null
      ab eval --stdin < "$checks/check-reason.js" >/dev/null
      ab eval "__reason.arm('broken', '$at' === 'end')" >/dev/null
      ab press Tab >/dev/null
      ab eval '__reason.held()' > "$scratch/status-held-$at.json"
    done
    ab set viewport 1100 850 >/dev/null
    # A slow save keeps every dialog's buttons where they are while it shows its spinner.
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-pending.js" > "$scratch/pending.json"
    # A config file that does not load: its reason shows and no control offers a change.
    ab network unroute "$url/fixture/status" >/dev/null
    ab network route "$url/fixture/status" --body "$locked" >/dev/null
    ab open "$url" >/dev/null
    ab wait --text 'Sign in' >/dev/null
    ab eval --stdin < "$checks/check-locked.js" > "$scratch/locked.json"
    # Off, gmail's Sign in still says why: under the pointer, and it takes focus.
    # A variant whose Sign in opened a dialog over it fails on the reading below, not here.
    ab hover '[aria-label="Sign in to gmail"]' >/dev/null || true
    ab eval '(async () => { for (let i = 0; i < 120 && !document.querySelector("[data-reason]"); i++) await new Promise(requestAnimationFrame)
      const el = document.querySelector("[aria-label=\"Sign in to gmail\"]"); el?.focus()
      return JSON.stringify({reason: document.querySelector("[data-reason]")?.textContent ?? null, focus: document.activeElement === el}) })()' > "$scratch/locked-reason.json"
    if [[ -n ${UI_SHOTS:-} ]]; then ab screenshot "$UI_SHOTS/locked.png" >/dev/null; fi
  fi
  # The page must survive odd icon labels in the status JSON.
  ab network unroute "$url/fixture/status" >/dev/null
  ab network route "$url/fixture/status" --body "$fuzz" >/dev/null
  ab open "$url" >/dev/null
  ab wait '[data-row], [data-error=grid]' >/dev/null || true
  ab eval "$sheet" >/dev/null
  ab eval "$layout" > "$scratch/$mode-fuzz.json"
  ab close >/dev/null
  session=
done
python3 "$checks/assert-ui.py" "$scratch" "$port"
printf 'UI check completed in %ss\n' "$((SECONDS - start))"
