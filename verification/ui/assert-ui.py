#!/usr/bin/env python3
"""Assert the measurements collected by the adopted browser probe."""
import json
import pathlib
import sys

failed = 0


def check(condition, message):
    global failed
    if not condition:
        print(f"FAIL {message}")
        failed += 1


# Each surface must expose at least these controls, so a probe that no longer sees
# a control (renamed, hidden, not rendered) fails instead of passing vacuously.
REQUIRED = {
    'page': {'Add server', 'Sign in to demo', 'Actions for demo', 'Actions for relay', 'Actions for docs'},
    'sidebar': {'All servers', 'No profile', 'example', 'research', 'work', 'New profile', 'Actions for work', 'Settings'},
    'menu': {'Edit…', 'Profiles', 'Duplicate', 'Sign out', 'Delete'},
    'tags': {'example', 'research', 'work'},
    'profile-menu': {'Edit…', 'Copy MCP JSON', 'Delete'},
    'context-menu': {'Edit…', 'Copy MCP JSON', 'Delete'},
    'dialog': {'name', 'address', 'HTTP', 'stdio', 'Skills', 'Cancel', 'Add', 'Close'},
    'picker': {'example', 'research', 'work'},
    'exists': {'name', 'Edit', 'Add'},
    'edit': {'address', 'Save', 'Close'},
    'profile': {'profile-name', 'Choose icon', 'Cancel', 'Create', 'Close'},
    'settings': {'Copy address', 'Copy admin', 'Copy config', 'Copy state', 'settings-listen', 'Save', 'Close'},
}

for mode in ("normal", "reduced"):
    scratch = pathlib.Path(sys.argv[1])
    result = json.loads((scratch / f"{mode}.json").read_text())
    coarse = mode == "reduced"
    # Random icon labels: every row renders, keeps the fixture's height and name position, and clips its label.
    layout = json.loads(json.loads((scratch / f"{mode}-layout.json").read_text()))
    fuzz = json.loads(json.loads((scratch / f"{mode}-fuzz.json").read_text()))
    rows = {row['name']: row for row in layout['groups']}
    result_listen = '127.0.0.1:' + sys.argv[2]
    names = [row['name'] for row in fuzz['groups']]
    check(not fuzz['boundary'] and sorted(names) == sorted(list(rows) + [f'fuzz-{i}' for i in range(9)]),
          f"icon-fuzz {mode}: rendered groups {names}, boundary={fuzz['boundary']}")
    check(fuzz['overflow'] <= 0, f"icon-fuzz {mode}: sideways scroll needed {fuzz['overflow']}")
    for row in fuzz['groups']:
        want = rows.get(row['name'], rows['research'])
        check(row['inside'], f"icon-clip {mode}/{row['name']}: the label draws outside its tile")
        check(abs(row['height'] - want['height']) < .5 and abs(row['nameLeft'] - want['nameLeft']) < .5,
              f"icon-fuzz {mode}/{row['name']}: height {row['height']}, name at {row['nameLeft']}; want {want['height']}, {want['nameLeft']}")
    for popover in ("picker",):
        axe = json.loads((scratch / f"{mode}-{popover}-axe.json").read_text())["data"]
        rules = {v["id"]: [n["html"] for n in v["nodes"]] for v in axe["violations"]}
        check(axe["counts"]["passes"] > 0 and not rules, f"axe {mode}/{popover}: violations {rules}")
    check(result["coarse"] == result["reduced"] == coarse, f"{mode}: media emulation")
    surfaces = {}
    for control in result["controls"]:
        surfaces.setdefault(control["surface"], set()).add(control["name"])
    for surface, names in REQUIRED.items():
        missing = names - surfaces.get(surface, set())
        check(not missing, f"coverage {mode}/{surface}: missing {sorted(missing)}")
    floor = 44 if coarse else 40
    for control in result["controls"]:
        name = f"{mode}/{control['surface']}/{control['name']}"
        check(control["hits"] and round(min(control["width"], control["height"]), 2) >= floor,
              f"hit-area {name}: {control['width']}x{control['height']}, floor {floor}, hits={control['hits']}")
        if control["transition"] is not None:
            check("all" not in control["transition"].split(", "),
                  f"transition {name}: transition {control['transition']}")
    check(result["exists"], f"existing-name {mode}: adding a taken name showed no inline error with Edit")
    check(result["sidebar"][:2] == ['All servers', 'No profile'] and result["sidebar"][2:5] == ['example', 'research', 'work'] and result["sidebar"][-1] == 'Settings',
          f"sidebar {mode}: the sidebar lists {result['sidebar']}")
    want = {'all': ['demo', 'docs', 'relay', 'solo'], 'work': ['docs', 'relay'], 'none': ['solo'], 'research': []}
    check(result["listed"] == want, f"selection {mode}: listed {result['listed']}, want {want}")
    check('Folder unavailable | folder ~/docs not found' in result["statuses"] and
          not any("sign-in" in status for status in result["statuses"]),
          f"status {mode}: an unavailable folder showed {result['statuses']}")
    check(result["profileItems"] == ['Edit…', 'Copy MCP JSON', 'Delete'] and result["contextItems"] == ['Edit…', 'Copy MCP JSON', 'Delete'],
          f"profile-menu {mode}: ⋯ holds {result['profileItems']}, right-click {result['contextItems']}")
    check(result["rowItems"][-5:] == ['Edit…', 'Profiles', 'Duplicate', 'Sign out', 'Delete'],
          f"row-menu {mode}: a row's menu holds {result['rowItems']}")
    check(result["tagItems"] == ['example', 'research', 'work ✓'], f"tag-menu {mode}: Profiles offers {result['tagItems']}")
    check(result["preselected"] == 'research' and result["picked"] == 'research work' and result["stays"] and result["editProfiles"] == 'work',
          f"tag-picker {mode}: opened on {result['preselected']!r}, then {result['picked']!r} (stayed open {result['stays']}); edit relay shows {result['editProfiles']!r}")
    check(result["settingsText"] == ['http://' + result_listen, '/home/me/.config/coatcheck/config.toml', '/home/me/.local/state/coatcheck',
                                     'http://' + result_listen + '/v1/admin/mcp'],
          f"settings {mode}: shows {result['settingsText']}")
    check('Copy MCP JSON' not in surfaces.get('settings', set()), f"settings {mode}: offers {sorted(surfaces.get('settings', set()))}")
    check(result["listenShown"] == result_listen
          and result["listenRefused"] == 'error: Couldn\'t save: listen must be localhost or an IP address, with port 1-65535'
          and result["listenSaved"] == 'restart: Restart CoatCheck to apply.'
          and result["listenSent"] == ['set_settings {"listen":"example.com:7777"}', 'set_settings {"listen":"0.0.0.0:7777"}'],
          f"settings-listen {mode}: shows {result['listenShown']!r}, refused {result['listenRefused']!r}, saved {result['listenSaved']!r}, sent {result['listenSent']}")
    check(result["listenReopened"] == ['0.0.0.0:7777', 'restart: Restart CoatCheck to apply.', 'http://' + result_listen + '/v1/admin/mcp'],
          f"settings-pending {mode}: reopened shows {result['listenReopened']}")
    # The action bar with a signed-in row selected: inside the viewport, every button whole and at the floor;
    # each divider as tall as the buttons, centred on them, with even space on each side.
    bar = json.loads(json.loads((scratch / f"{mode}-bar.json").read_text()))
    width, height = bar["viewport"]
    inside = lambda b: b["left"] >= 0 and b["right"] <= width and b["top"] >= 0 and b["bottom"] <= height
    check(inside(bar["bar"]) and all(inside(b) and min(b["width"], b["height"]) >= floor for b in bar["buttons"])
          and [b["name"] for b in bar["buttons"]] == ['Profiles', 'Copy MCP JSON', 'Sign out', 'Delete', 'Clear selection'],
          f"bar-fit {mode}: bar {bar['bar']}, buttons {bar['buttons']}, viewport {bar['viewport']}")
    check(len(bar["dividers"]) == 2 and all(abs(d["height"] - bar["button"]["height"]) < .5 and abs(d["middle"] - bar["button"]["middle"]) < .5
                                            and abs(d["before"] - d["after"]) < .5 for d in bar["dividers"]),
          f"bar-dividers {mode}: {bar['dividers']}, buttons {bar['button']}")
    # With 48 rows and one selected, the bar and its controls are on top of every row at each page and table scroll.
    cover = json.loads(json.loads((scratch / f"{mode}-cover.json").read_text()))
    check(cover["rows"] >= 48 and cover["bar"] and cover["tall"] > 0 and not cover["covered"],
          f"bar-cover {mode}: {cover['rows']} rows, page scrolls {cover['tall']}, bar {cover['bar']}, covered {cover['covered']}")
    # No servers: the message lies inside the part of the table on screen, at its start and its end.
    check(len(cover["empty"]) == 2 and all(e and e["inside"] for e in cover["empty"]), f"empty-view {mode}: {cover['empty']}")
    axe = json.loads((scratch / f"{mode}-bar-axe.json").read_text())["data"]
    contrast = [n["html"] for v in axe["violations"] if v["id"] == "color-contrast" for n in v["nodes"]]
    check(axe["counts"]["passes"] > 0 and not contrast, f"axe {mode}/bar: color-contrast {contrast}")
    rules = {v["id"]: [n["html"][:120] for n in v["nodes"]] for v in axe["violations"] if v["id"] != "color-contrast"}
    check(not rules, f"axe {mode}/page: violations {rules}")
    check(result["rowStops"] == 0, f"drag-a11y {mode}: {result['rowStops']} rows became focusable controls")
    check(result["iconControls"] == 1, f"icon-control {mode}: the profile dialog has {result['iconControls']} icon controls")
    check(result["arrowKind"], f"radio {mode}: an arrow key did not select the server type")
    check(result["returned"] == ['Add server', 'New profile'] and result["renameReturned"] == 'Actions for work',
          f"focus-return {mode}: closing the dialogs left focus on {result['returned']}, then {result['renameReturned']}")
    want = ['dialog', 'dialog', 'dialog'] if coarse else ['name', 'address', 'profile-name']
    got = [result["openFocus"], result["editFocus"], result["profileFocus"]]
    check(got == want, f"autofocus {mode}: Add server, Edit, New profile focused {got}, want {want}")
    check(result["iconLabel"] == 'Icon' and result["emptyName"] == 'name: a new profile needs a name',
          f"profile-fields {mode}: icon label {result['iconLabel']!r}, empty name {result['emptyName']!r}")
    header = result["header"]
    check(sorted(header) == ['Add server', 'Copy MCP JSON', 'Toggle sidebar'] and header['Add server']['text'] == 'Server'
          and header['Toggle sidebar']['expanded'] == ('false' if coarse else 'true'),
          f"header {mode}: the top bar shows {result['header']}")
    check(header['Toggle sidebar']['fill'] == 'rgba(0, 0, 0, 0)', f"sidebar-toggle {mode}: the toggle at rest is filled {header['Toggle sidebar']['fill']}")
    check(result["phone"] == coarse, f"phone {mode}: the sidebar is a sheet: {result['phone']}")
    check(result["sheetFocus"] == (['Escape', 'choice'] if coarse else []),
          f"sheet-focus {mode}: closing the sheet left focus on {result['sheetFocus']}")
    # Rows rest within 300 ms of a choice; under reduced motion nothing outlasts a frame or two.
    limit = 50 if coarse else 300
    check(len(result["selectMs"]) == 5 and max(result["selectMs"]) <= limit,
          f"select-motion {mode}: rows rested after {result['selectMs']} ms, limit {limit}")
    check(not result["overlaps"], f"hit-area {mode}: overlapping targets {result['overlaps']}")
    check(result["overflow"]["page"] <= 0, f"overflow {mode}: the page scrolls sideways {result['overflow']}")
    expected_scale = ["1", "1"] if coarse else [".95", ".95"]
    check(result["scale"] == expected_scale and all(value == "0" for value in result["motionTranslation"]),
          f"reduced-motion {mode}: animation scale={result['scale']}, translation={result['motionTranslation']}")
    print(f"{mode}: {len(result['controls'])} controls on {sorted(surfaces)}; floor {floor}; "
          f"overlaps={len(result['overlaps'])}; overflow={result['overflow']}; "
          f"scale={result['scale']}; translation={result['motionTranslation']}; select={result['selectMs']} ms")
# Add server with its profile search open, and Add profile with its emoji search open.
for name in ("normal-autofill-server", "reduced-autofill-server", "autofill-profile"):
    fields = json.loads(json.loads((scratch / f"{name}.json").read_text()))
    check(not fields, f"autofill {name}: password managers may fill {fields}")
IDS = {'sid': '01900000-0000-7000-8000-00000000b001', 'lid': '01900000-0000-7000-8000-00000000b004',
       'pid': '01900000-0000-7000-8000-00000000a001', 'wid': '01900000-0000-7000-8000-00000000a002',
       'rid': '01900000-0000-7000-8000-00000000a003'}
body = lambda call: json.loads(call.split(" ", 1)[1])
# Delete relay from its row: hidden at once; remove_server waits out the undo window; Undo sends nothing.
undo = json.loads(json.loads((scratch / "undo.json").read_text()))
check(undo["toast"] and undo["hidden"] and undo["waited"] == [f'remove_server {{"server":"{IDS["lid"]}"}}'],
      f"undo-remove: without Undo sent {undo['waited']}, hidden {undo['hidden']}")
check(undo["warned"] == 'The old sign-in could not be removed', f"warning: the removal's warning showed {undo['warned']!r}")
check(undo["focus"] == 'Actions for solo', f"delete-focus: after Delete in relay's menu focus is on {undo['focus']}")
check(undo["undo"] and undo["back"] and undo["undone"] == [], f"undo-remove: after Undo sent {undo['undone']}, back {undo['back']}")
# Profiles by keyboard: the count changes at once and one link sends that one tag, never a list of profiles,
# so a tag made elsewhere meanwhile stays.
tags = json.loads(json.loads((scratch / "tags.json").read_text()))
link = lambda server, profile, on=True: f'link {json.dumps({"server": server, "profile": profile, **({} if on else {"unlink": True})}, separators=(",", ":"))}'
check(tags["before"] == '0' and tags["after"] == '1' and tags["checked"] == 'true' and tags["toast"]
      and tags["sent"] == [link(IDS['sid'], IDS['rid'])],
      f"tag-keyboard: {tags}")
hold = json.loads(json.loads((scratch / "hold.json").read_text()))
check(hold["shown"] and hold["saved"] and hold["ms"] >= 6000 and hold["counts"] == ['1'], f"tag-hold: a status read mid-save changed the count: {hold}")
check(tags["duplicated"] == [f'duplicate_server {{"server":"{IDS["sid"]}"}}'], f"duplicate: sent {tags['duplicated']}")
check(tags["quick"] == [link(IDS['sid'], IDS['rid']), link(IDS['sid'], IDS['wid'])],
      f"tag-quick: two ticks at once sent {tags['quick']}")
# Real pointer drags of relay onto research: a lifted card, research lit, one link to research, from work too;
# with demo selected too, a card counting two and one link for each.
for drag, want in (('add', [IDS['lid']]), ('profile', [IDS['lid']]), ('multi', [IDS['lid'], IDS['sid']])):
    over = json.loads(json.loads((scratch / f"drag-{drag}-over.json").read_text()))
    sent = json.loads(json.loads((scratch / f"drag-{drag}.json").read_text()))
    check(over["dim"] and all(float(o) <= .5 for o in over["dim"]), f"drag-dim {drag}: the dragged row's opacity {over['dim']}")
    check(over["lifted"] and over["over"] == ['research'] and over["count"] == ('2' if drag == 'multi' else None), f"drag-{drag}: during the drag {over}")
    pointer, card = json.loads(json.loads((scratch / f"drag-{drag}-setup.json").read_text()))['to'], over["lifted"] or {}
    check(card.get('left', 1e9) <= pointer[0] <= card.get('right', -1) and card.get('top', 1e9) <= pointer[1] <= card.get('bottom', -1),
          f"drag-follow {drag}: the lifted card {card} is not under the pointer at {pointer}")
    check(sent == [link(s, IDS['rid']) for s in want], f"drag-{drag}: dropped and sent {sent}")
# Select all, a Shift range, and the action bar on demo, relay and solo.
select = json.loads(json.loads((scratch / "select.json").read_text()))
check(select["selectAll"] == {'rows': ['demo', 'docs', 'relay', 'solo'], 'header': 'true', 'bar': '4 selected', 'some': 'mixed', 'none': True},
      f"select-all: {select['selectAll']}")
check(select["range"] == ['demo', 'docs', 'relay'] and select["picked"] == ['demo', 'relay', 'solo'], f"select-range: {select['range']}, then {select['picked']}")
oid = '01900000-0000-7000-8000-00000000b003'
check(select["ticks"] == {'example': 'mixed', 'research': 'false', 'work': 'mixed'}
      and select["tagged"] == [link(s, IDS['rid']) for s in (IDS['sid'], IDS['lid'], oid)],
      f"bar-profiles: offered {select['ticks']}, sent {select['tagged']}")
check(select["signOutOff"], "bar-sign-out-off: Sign out stayed on in the bar during its own undo window")
check(select["steady"], "bar-steady: the bar's buttons moved when Sign out turned off")
check(select["hidden"] and select["cleared"] and select["after"] == sorted(
          [f'remove_server {{"server":"{s}"}}' for s in (IDS['sid'], IDS['lid'], oid)] +
          [f'sign_out {{"server":"{s}"}}' for s in (IDS['lid'], oid)]),
      f"bar-actions: hidden {select['hidden']}, bar gone {select['cleared']}, then sent {select['after']}")
# The sidebar's width survives a reload. Hidden, it takes no focus; it hides for the visit, and comes back at its width.
resize = [json.loads(json.loads((scratch / f"resize-{step}.json").read_text())) for step in range(7)]
widths = [round(r['width'] or 0) for r in resize]
check(widths[1] - widths[0] >= 60 and abs(widths[2] - widths[1]) <= 1, f"resize: widths {widths}")
wide = json.loads(json.loads((scratch / "resize-wide.json").read_text()))
check(abs(wide["width"] - widths[1]) <= 1, f"resize-px: {widths[1]} px wide, then {wide['width']} px in a wider window")
shown = [r['width'] > 0 and not r['inert'] for r in resize]
check(widths[3] == widths[5] == 0 and resize[3]['inert'] and resize[5]['inert'] and abs(widths[4] - widths[1]) <= 1
      and abs(widths[6] - widths[1]) <= 1 and shown[4] and shown[6], f"hide: widths {widths}, inert {[r['inert'] for r in resize]}")
# The grid's Type column sorts by type; relay shows its site icon and demo, whose icon fails, its type's glyph.
grid = json.loads(json.loads((scratch / "grid.json").read_text()))
check(grid["types"] == {'demo': 'HTTP', 'docs': 'Skills', 'relay': 'HTTP', 'solo': 'HTTP'}, f"type-column: {grid['types']}")
check(grid["ascending"] == {'sort': 'ascending', 'rows': ['demo', 'relay', 'solo', 'docs']} and grid["descending"] == {'sort': 'descending', 'rows': ['docs', 'demo', 'relay', 'solo']},
      f"type-sort: first click {grid['ascending']}, second {grid['descending']}")
check(grid["icons"] == {'demo': 'glyph', 'relay': 'site', 'docs': 'glyph'}, f"favicon: {grid['icons']}")
# Profiles as pills; none reads "No profile". In nine profiles, demo's pills scroll in their cell and no row grows.
check(grid["one"] == ['work'] and grid["none"] == {'shown': '—', 'read': 'No profile', 'pills': 0}, f"profiles-column: relay {grid['one']}, solo {grid['none']}")
several = grid["several"]
check(len(several["pills"]) == 9 and several["pills"] == several["order"] and several["scrolls"] and several["oneLine"] and several["scrolled"]
      and several["table"] and several["cell"] and several["inside"] and several["focusable"] and several["label"] == 'Profiles of demo',
      f"profiles-scroll: {several}")
check(grid["after"] == grid["before"] and len(set(grid["after"].values())) == 1, f"profiles-height: rows {grid['before']}, then {grid['after']}")
# A list fades at an edge only while pills are hidden past it: as it scrolls, as pills come and go, as it narrows.
check(grid["fit"] == {'relay': [], 'demo': [], 'squeezed': ['right']} and grid["edges"] == {'start': ['right'], 'middle': ['left', 'right'],
      'end': ['left'], 'added': ['left', 'right'], 'gone': []}, f"profiles-more: fitting {grid['fit']}, overflowing {grid['edges']}")
# At 1280 px and wider the grid fits beside the sidebar; only narrower windows scroll it sideways.
for width in (1280, 1500):
    fits = json.loads(json.loads((scratch / f"fits-{width}.json").read_text()))
    check(fits is not None and fits <= 0, f"grid-fits {width}: the table scrolls sideways {fits}")
# Focus on each control of the grid, forwards then back: none lies under its row's sticky cells,
# on a laptop, a phone and at 320 px, where the table scrolls sideways.
for size in ("normal", "reduced", "320"):
    focus = json.loads(json.loads((scratch / f"{size}-focus.json").read_text()))
    check(focus["stops"] >= 4 and (size == "normal" or focus["overflow"] > 0) and not focus["covered"],
          f"focus-cover {size}: {focus['stops']} controls at {focus['width']} px, table scrolls {focus['overflow']}, covered {focus['covered']}, "
          f"outside a cell {focus['outside']}")
# The same once the grid has resized in place, never remounted: from 1100 to 1050 px, the sidebar hidden at 800 px,
# and from a phone to 320 px.
for step in ("1050", "sidebar", "320"):
    focus = json.loads(json.loads((scratch / f"resize-focus-{step}.json").read_text()))
    resized = json.loads((scratch / f"resized-{step}.json").read_text())
    check(resized and focus["kept"] and focus["stops"] >= 4 and focus["overflow"] > 0 and not focus["covered"],
          f"focus-resize {step}: grid resized {resized}, {focus['stops']} controls at {focus['width']} px, same grid {focus['kept']}, table scrolls {focus['overflow']}, "
          f"covered {focus['covered']}, outside a cell {focus['outside']}")
# At 320 px every status shows its whole word, the two longest among them.
words = json.loads(json.loads((scratch / "320-words.json").read_text()))
check({'Folder unavailable', 'Unavailable'} <= {text for text, _ in words} and not any(cut for _, cut in words), f"status-word 320: {words}")
# On a phone the table scrolls, not the page; demo's checkbox, name and ⋯ stay in view, on top, opaque and in their cells;
# a line marks each edge with columns behind it.
sticky = json.loads(json.loads((scratch / "sticky.json").read_text()))
check(sticky["overflow"]["page"] <= 0 and sticky["overflow"]["table"] > 0, f"sticky-scroll: {sticky['overflow']}")
check(sticky["status"] == {'inView': True, 'onTop': True}, f"status-column: unscrolled, demo's Sign in {sticky['status']}")
for step, edges in (('start', (False, True)), ('middle', (True, True)), ('end', (True, False))):
    got = sticky["steps"][step]
    check((got["start"], got["end"]) == edges and (got["nameLine"], got["actionsLine"]) == edges, f"sticky-edges {step}: {got}")
    check(all(p and p["inView"] and p["onTop"] and p["opaque"] for p in got["parts"].values()), f"sticky {step}: {got['parts']}")
    check(all(p and p["inCell"] for p in got["parts"].values()), f"sticky-inside {step}: {got['parts']}")
# A real Tab reaches broken's and team's status dots, which show their reasons; a dot with nothing to add is no tab stop.
# team, a folder that skipped two skills, says so beside an amber dot.
for name, focus, tooltip in (('broken', 'broken unavailable', ['Keeps exiting: exit status 1: Error: TOKEN is not set']),
                             ('team', 'team available', ['Ready', 'Skipped old: unexpected frontmatter field version', 'Skipped draft: no description'])):
    status = json.loads(json.loads((scratch / f"status-{name}.json").read_text()))
    check(status["focus"] == focus and status["tooltip"] == tooltip, f"status-keyboard {name}: focus on {status['focus']!r}, tooltip {status['tooltip']}")
check(status["stops"] == {'memory': -1, 'broken': 0, 'slow': -1, 'team': 0}, f"status-stops: {status['stops']}")
check(status["team"] == {'text': '2 skipped', 'amber': True} and status["memory"] == {'text': '', 'amber': False},
      f"skipped-dot: team {status['team']}, memory {status['memory']}")
# The reason a real Tab opens stays until the user moves on. A new reason shows in it, focus kept; Escape (after that
# change), a press outside it and Tab away close it; a dot that loses its reason loses the bubble with it. demo's Sign in
# after a failed try shows that reason the same way; a press on the dot closes the reason hover opened, and keeps it closed.
reason = {step: json.loads(json.loads((scratch / f"reason-{step}.json").read_text()))
          for step in ('open', 'change', 'escape', 'outside', 'blur', 'ready', 'signin', 'signin-escape', 'hover', 'press')}
broken = 'broken unavailable'
check(reason['open'] == {'focus': broken, 'reason': ['Keeps exiting: exit status 1: Error: TOKEN is not set']} and
      reason['change'] == {'focus': broken, 'reason': ['Keeps exiting: exit status 5: zap']}, f"status-reason-change: {reason['open']} then {reason['change']}")
check(reason['escape'] == {'focus': broken, 'reason': []}, f"status-escape: after a new reason {reason['escape']}")
check(reason['outside'] == {'focus': broken, 'reason': []}, f"status-outside: {reason['outside']}")
check(reason['blur']['focus'] != broken and reason['blur']['reason'] == [], f"status-blur: {reason['blur']}")
check(reason['ready']['focus'] != broken and reason['ready']['reason'] == [], f"status-ready: {reason['ready']}")
check(reason['signin'] == {'focus': 'Sign in to demo', 'reason': ['the browser closed: no answer']} and
      reason['signin-escape'] == {'focus': 'Sign in to demo', 'reason': []}, f"signin-reason: {reason['signin']} then {reason['signin-escape']}")
check(reason['hover']['reason'] == ['Ready', 'Skipped old: unexpected frontmatter field version', 'Skipped draft: no description'] and
      reason['press'] == {'focus': 'team available', 'reason': []}, f"status-press: {reason['hover']} then {reason['press']}")
# At 320 px that Tab scrolls the grid sideways, from its start and from its end: the reason stays open, never closing.
for at in ('start', 'end'):
    held = json.loads(json.loads((scratch / f"status-held-{at}.json").read_text()))
    check(held["focus"] == broken and held["scrolls"] > 0 and 'closed' not in held["states"] and
          held["reason"] == ['Keeps exiting: exit status 1: Error: TOKEN is not set'], f"status-held 320 {at}: {held}")
# Icon in work's menu opens the picker, which stays open with focus inside; the pick shows on the one control and is saved.
icon = json.loads(json.loads((scratch / "icon.json").read_text()))
check(icon["opened"] and icon["held"] >= 1000 and icon["escaped"] is None and icon["pick"] and icon["shows"] == icon["pick"] and icon["fields"] == ['profile-name']
      and len(icon["sent"]) == 1 and body(icon["sent"][0]).get("icon") == icon["pick"],
      f"icon-control: {icon}")
# Copy MCP JSON: every server from the header, work's from both its menus, the selection from the bar;
# then Delete in the bar hands focus to Select all.
copy = json.loads(json.loads((scratch / "copy.json").read_text()))
check(copy["copied"] == [['demo', 'docs', 'relay', 'solo'], ['docs', 'relay'], ['docs', 'relay'], ['demo', 'relay']],
      f"export: copied {copy['copied']}")
check(copy["focus"] == 'Select all', f"bar-focus: after Delete focus is on {copy['focus']}")
# Sidebar rows: 4 px apart; hovering example's ⋯ shows it and lights the whole row, less than the
# chosen work; hovering work's ⋯ leaves work as it was.
hover = [json.loads(json.loads((scratch / f"hover-{step}.json").read_text())) for step in range(3)]
rest, over, active = hover
order = sorted(rest.values(), key=lambda row: row["top"])
gaps = [round(b["top"] - a["bottom"], 1) for a, b in zip(order, order[1:]) if b["top"] - a["bottom"] < 20]
check(gaps and all(g >= 4 for g in gaps), f"row-gap: gaps {gaps}")
lit = lambda row: sum(abs(a - b) for a, b in zip(row["color"], rest["research"]["color"]))
check(over["example"]["action"] == '1' and rest["example"]["action"] == '0' and 0 < lit(over["example"]) < lit(rest["work"]),
      f"hover-row: at rest {rest['example']}, hovered {over['example']}, chosen {rest['work']}")
check(active["work"]["color"] == rest["work"]["color"], f"hover-active: chosen {rest['work']['color']}, hovered {active['work']['color']}")
# Deleting the chosen profile from its right-click menu: gone at once, the list falls back to all,
# its servers count as in no profile; Undo sends nothing; without Undo remove_profile follows.
delete = json.loads(json.loads((scratch / "delete.json").read_text()))
check(delete["items"] == ['Edit…', 'Copy MCP JSON', 'Delete'] and delete["hidden"] and delete["fellBack"] == 'All servers'
      and delete["before"] == '1' and delete["orphans"] == '3' and delete["back"] and delete["undone"] == [],
      f"undo-delete: {delete}")
check(delete["focus"] == 'research', f"delete-focus: after Delete in work's menu focus is on {delete['focus']}")
check(delete["waited"] == [f'remove_profile {{"profile":"{IDS["wid"]}"}}'], f"undo-delete: without Undo sent {delete['waited']}")
# The server dialog: Edit starts at the address, a server gone elsewhere closes its dialog without ever offering Add,
# and the daemon's reason shows under the field it names.
dialogs = json.loads(json.loads((scratch / "dialogs.json").read_text()))
check(dialogs["editFocus"] == 'address', f"edit-focus: Edit from a row focused {dialogs['editFocus']}")
check(dialogs["closedOnGone"] and not dialogs["offeredAdd"] and dialogs["toast"] == 'relay was deleted',
      f"edit-gone: closed {dialogs['closedOnGone']}, offered Add {dialogs['offeredAdd']}, toast {dialogs['toast']!r}")
check(dialogs["renamed"] == 'work is now job', f"profile-gone: work renamed elsewhere left {dialogs['renamed']!r}")
check(dialogs["emptyName"] == 'Enter a name.' and dialogs["emptyAddress"] == 'Enter a folder.' and dialogs["emptySent"] == [],
      f"server-empty: an empty name says {dialogs['emptyName']!r}, an empty folder {dialogs['emptyAddress']!r}, sent {dialogs['emptySent']}")
check(dialogs["refusedName"] == {'name': 'server names: use lowercase letters, digits and dashes', 'address': None},
      f"server-error: a refused name shows {dialogs['refusedName']}")
check(dialogs["refused"] == {'address': 'no valid skill in ~/hello (hello: frontmatter name other does not match the folder)', 'name': None},
      f"server-error: a refused folder shows {dialogs['refused']}")
check(dialogs["gone"] == "Couldn't add q1: it no longer exists.", f"server-gone: a save whose target is gone says {dialogs['gone']!r}")
check(dialogs["signedOut"] == 'Saved relay. It\'s signed out now.', f"signed-out: a save that cost the sign-in said {dialogs['signedOut']!r}")
check(dialogs["statusSort"] == 'ascending', f"status-sort: the first click on Status sorts {dialogs['statusSort']}")
check(dialogs["emptyCopy"] is True, f"empty-copy: an empty profile's Copy MCP JSON is off: {dialogs['emptyCopy']}")
check(json.loads((scratch / "emoji-preload.json").read_text()) == "true", "emoji-preload: the picker's code had not loaded when its tile was pressed")
# Typing at once after the icon tile opens the picker on a fresh page searches, and never renames.
emoji = json.loads(json.loads((scratch / "emoji.json").read_text()))
check(emoji == {'name': 'work', 'search': 'pizza'}, f"emoji-focus: typed into the picker, got {emoji}")
# Signing in during a sign-out's undo window keeps the sign-in: the sign-out is never sent.
signin = json.loads(json.loads((scratch / "signin.json").read_text()))
check(signin == {'offered': True, 'sent': [f'sign_in {{"server":"{IDS["lid"]}"}}'], 'shown': 'signedIn'}, f"signin-undo: {signin}")
# ⌥T takes focus to the toast; once focus leaves it, the undo window runs out.
keys = json.loads(json.loads((scratch / "undo-keys.json").read_text()))
check(json.loads((scratch / "undo-keys-in.json").read_text()) == "true" and keys["sent"] == [f'remove_profile {{"profile":"{IDS["rid"]}"}}'] and keys["ms"] < 6000,
      f"undo-keys: after Tab left the toast {keys}")
# The undo window holds while the pointer is on the toast, and runs out once it leaves.
held = json.loads(json.loads((scratch / "undo-hover.json").read_text()))
leave = json.loads(json.loads((scratch / "undo-leave.json").read_text()))
check(held == {'sent': [], 'toast': True, 'hidden': True}, f"undo-hover: after 8 s on the toast {held}")
check(leave["sent"] == [f'remove_profile {{"profile":"{IDS["rid"]}"}}'], f"undo-hover: after the pointer left {leave}")
axe = json.loads((scratch / "settings-axe.json").read_text())["data"]
rules = {v["id"]: [n["html"] for n in v["nodes"]] for v in axe["violations"]}
check(axe["counts"]["passes"] > 0 and not rules, f"axe settings: violations {rules}")
# A config file that does not load: a calm banner with the reason; every change to the config is
# off and sends nothing, while Copy, Sign in and Sign out stay. Without the error there is no banner.
check(json.loads((scratch / "unlocked.json").read_text()) == "false", "config-error: banner without an error")
locked = json.loads(json.loads((scratch / "locked.json").read_text()))
check(locked.get("role") == "status" and "config.toml is missing; restore it first" in (locked.get("banner") or ""), f"config-error: banner {locked.get('banner')!r} ({locked.get('role')})")
check(locked["add"] and locked["newProfile"] and not locked["signIn"] and not locked["dialog"] and locked["sent"] == [],
      f"config-error: add {locked['add']}, new profile {locked['newProfile']}, sign in {locked['signIn']}, dialog {locked['dialog']}, sent {locked['sent']}")
# Sign in on a row whose sign-in needs a change opens Edit, so it is off as Edit is.
check(locked["needs"] == {"gmail": True, "legacy": True, "keyed": True}, f"config-error: Sign in that opens Edit, off {locked['needs']}")
check(locked["row"] == {"Edit…": True, "Profiles": True, "Duplicate": True, "Sign out": False, "Delete": True}, f"config-error: row menu {locked['row']}")
check(locked["profile"] == {"Edit…": True, "Copy MCP JSON": False, "Delete": True}, f"config-error: profile menu {locked['profile']}")
check(locked["bar"] == {"Profiles": True, "Copy MCP JSON": False, "Sign out": False, "Delete": True, "Clear selection": False}, f"config-error: bar {locked['bar']}")
# stdio servers: rows show the command, home folders as ~, and the same states as any server; each refusal shows under its field
# and sends the command, its variables and folder; Edit starts from them; Duplicate names the server alone.
stdio = json.loads(json.loads((scratch / "stdio.json").read_text()))
check(stdio["rows"] == {'memory': {'type': 'stdio', 'icon': 'glyph', 'source': 'npx -y @modelcontextprotocol/server-memory', 'status': 'available | Ready | '},
                        'broken': {'type': 'stdio', 'icon': 'glyph', 'source': 'uvx broken-mcp --config ~/.config/broken.toml',
                                   'status': 'unavailable | Unavailable | keeps exiting: exit status 1: Error: TOKEN is not set'},
                        'slow': {'type': 'stdio', 'icon': 'glyph', 'source': 'uvx slow-mcp', 'status': 'checking | Checking | '},
                        'solo': {'type': 'HTTP', 'icon': '🐙', 'source': 'solo.example.com', 'status': 'signedIn | Signed in | '}},
      f"stdio-rows: {stdio['rows']}")
check(stdio["skipped"] == {'lines': ['Ready', 'Skipped old: unexpected frontmatter field version', 'Skipped draft: no description'], 'stacked': True, 'left': True},
      f"skipped-tooltip: {stdio['skipped']}")
check(stdio["types"] == ['HTTP', 'stdio', 'Skills'] and stdio["label"] == 'Command', f"stdio-type: switch {stdio['types']}, field {stdio['label']!r}")
none = {'address': None, 'env': None, 'cwd': None}
check(stdio["noCommand"] == {**none, 'address': 'Enter a command.'} and stdio["noCommandSent"] == [] and stdio["badName"] == {**none, 'env': '"1X" is not a variable name'}
      and stdio["badCwd"] == {**none, 'cwd': 'cwd must be absolute or under ~/'} and stdio["newRowFocus"] == 'Variable name',
      f"stdio-invalid: {stdio['noCommand']} (sent {stdio['noCommandSent']}), {stdio['badName']}, {stdio['badCwd']}, new row focus {stdio['newRowFocus']!r}")
check(stdio["twice"] == {**none, 'env': 'TZ is set twice.'} and not stdio["twiceSent"], f"stdio-invalid: a repeated variable shows {stdio['twice']}, sent {stdio['twiceSent']}")
check(stdio["refused"] == {**none, 'env': '"X-Y" is not a variable name'} and stdio["refusedCommand"] == {**none, 'address': "unquoted |: run it with sh -c '…'"},
      f"stdio-invalid: a refused variable shows {stdio['refused']}, a refused command {stdio['refusedCommand']}")
check(stdio["added"] == {'name': 'time', 'command': 'uvx mcp-server-time', 'env': {'TZ': 'UTC'}, 'cwd': '~/work', 'profiles': []},
      f"stdio-add: sent {stdio['added']}")
check(stdio["opened"] == {'type': 'stdio', 'command': 'npx -y @modelcontextprotocol/server-memory', 'env': ['DEBUG=1', 'TOKEN=x'], 'cwd': '~/work'}
      and stdio["edited"] == {'server': '01900000-0000-7000-8000-00000000c001', 'command': 'npx -y @modelcontextprotocol/server-memory',
                              'env': {'TOKEN': 'y'}, 'cwd': '~/work'} and stdio["editCalls"] == 1,
      f"stdio-edit: opened {stdio['opened']}, sent {stdio['edited']} in {stdio['editCalls']} calls")
check(stdio["duplicated"] == ['duplicate_server {"server":"01900000-0000-7000-8000-00000000c001"}'], f"stdio-duplicate: sent {stdio['duplicated']}")
small = {name: size for name, size in stdio["sizes"].items() if size < 40}
check(len(stdio["sizes"]) >= 8 and not small and stdio["overflow"] <= 0, f"stdio-hit: {small or stdio['sizes']}, overflow {stdio['overflow']}")
for size, least in (('1280x800', 1), ('390x844', .75), ('390x500', .75)):
    fit = json.loads(json.loads((scratch / f"stdio-fit-{size}.json").read_text()))
    check(fit["nameShown"][0] == 'MEMORY_FILE_PATH' and fit["nameShown"][1] >= least, f"stdio-name at {size}: {fit['nameShown']} shows")
    check(fit["dialog"] and fit["scrolls"] and fit["footer"] == ['Cancel shows', 'Add shows'],
          f"stdio-footer at {size}: dialog on screen {fit['dialog']}, fields scroll {fit['scrolls']}, {fit['footer']}")
    # A rejected Add focuses the first wrong field and shows why, however far the fields scrolled.
    check(fit["twice"] == {'reason': 'V4 is set twice.', 'shows': True, 'red': [4, 11], 'focus': 4}
          and fit["refused"] == {'reason': '"X-Y" is not a variable name', 'shows': True, 'red': list(range(12)), 'focus': 0},
          f"stdio-reject at {size}: repeated name {fit['twice']}, refusal {fit['refused']}")
    check(fit["removed"] == {'reason': None, 'red': []}, f"stdio-remove at {size}: after removing a row {fit['removed']}")
axe = json.loads((scratch / "stdio-axe.json").read_text())["data"]
rules = {v["id"]: [n["html"][:120] for n in v["nodes"]] for v in axe["violations"]}
check(axe["counts"]["passes"] > 0 and not rules, f"axe stdio: violations {rules}")
# A pending save moves no button: the spinner shows inside the submit button, which keeps its box.
for pending in json.loads(json.loads((scratch / "pending.json").read_text())):
    check(pending["spinner"] and pending["named"] and pending["boxes"] == [pending["before"]],
          f"pending-box {pending['name']}: spinner {pending['spinner']}, named {pending['named']}, boxes {pending['before']} then {pending['boxes']}")
# Sign-in (decision 004): each row's status word; Sign in where a change is needed opens the server dialog at that field
# with why, and sends nothing; the fields send exactly what set_server takes; a secret is write-only and never lands in
# the page, the URL, storage or the console; keys and focus move through the section; it fits a laptop, a phone and 320 px.
acme = '01900000-0000-7000-8000-00000000d005'
for width in (1100, 390, 320):
    auth = json.loads(json.loads((scratch / f"auth-{width}.json").read_text()))
    at = f"at {width}"
    check(auth["rows"] == {'gmail': 'button | Needs client ID', 'legacy': 'button | Needs sign-in metadata', 'keyed': 'button | Needs an API key',
                           'vault': 'dot | Key set', 'acme': 'dot | Signed in', 'drive': 'dot | Ready, button | Sign-in offered'}
          and auth["reason"] == 'Needs client ID',
          f"signin-words {at}: rows {auth['rows']}, gmail's bubble {auth['reason']!r}")
    # With a mouse the field takes focus; on touch (the phone at 390) the dialog keeps it, so no keyboard comes up, and the
    # field is marked.
    touch = auth["touch"]
    check(touch == (width == 390), f"signin-need {at}: touch {touch}")
    def need(field, why, method):
        return {'focus': 'dialog' if touch else field, 'marked': touch, 'why': why, 'lines': [why], 'shows': True, 'method': method}
    check(auth["needs"] == {'gmail': need('client-id', 'Server needs a client ID.', 'Automatic'),
                            'legacy': need('authorization-server', 'Publishes no sign-in metadata.', 'Automatic'),
                            'keyed': need('api-key', 'Needs an API key.', 'API key')}
          and auth["needSent"] == [],
          f"signin-need {at}: {auth['needs']}, sent {auth['needSent']}")
    check(auth["folded"] == {'sectionOpen': 'false', 'summary': 'Sign-inAutomatic'}
          and auth["fields"] == {'advancedOpen': 'true', 'clientId': 'acme-client', 'scopes': 'files.read', 'issuer': '',
                                 'secret': 'password |  | Set', 'clear': True},
          f"signin-fields {at}: folded {auth['folded']}, fields {auth['fields']}")
    check(auth["typed"] == [] and auth["savedLeaks"] == [] and auth["addLeaks"] == [] and auth["kept"],
          f"signin-secret {at}: typed shows in {auth['typed']}, saved in {auth['savedLeaks']}, added in {auth['addLeaks']}, kept when folded {auth['kept']}")
    check(auth["saveSecret"] == {'server': acme, 'url': 'https://acme.example.com/mcp', 'client_secret': '<typed>'}
          and auth["saveKey"] == {'server': acme, 'url': 'https://acme.example.com/mcp', 'client_id': '', 'scopes': [],
                                  'api_key': 'Authorization', 'api_key_value': '<typed>'} and auth["header"] == 'Authorization'
          and auth["saveAdd"] == {'name': 'fresh', 'url': 'https://fresh.example.com/mcp', 'profiles': [], 'api_key': 'X-API-Key', 'api_key_value': '<typed>'},
          f"signin-spec {at}: secret {auth['saveSecret']}, API key {auth['saveKey']} (header {auth['header']!r}), add {auth['saveAdd']}")
    check(auth["cleared"] == {'focus': 'client-secret', 'placeholder': 'None, for a public client', 'clear': False}
          and auth["saveClear"] == {'server': acme, 'url': 'https://acme.example.com/mcp', 'client_secret': ''},
          f"signin-clear {at}: {auth['cleared']}, sent {auth['saveClear']}")
    check(auth["refused"] == {'sectionOpen': 'true', 'focus': 'client-id', 'error': 'client_id must be printable ASCII', 'shows': True},
          f"signin-refusal {at}: {auth['refused']}")
    fit = auth["fit"]
    check(fit["dialog"] and fit["sideways"] is not None and fit["sideways"] <= 0 and fit["outside"] == [] and fit["small"] == []
          and fit["footer"] == ['Cancel shows', 'Save shows'],
          f"signin-fit {at}: {fit}")
    axe = json.loads((scratch / f"auth-{width}-axe.json").read_text())["data"]
    rules = {v["id"]: [n["html"][:120] for n in v["nodes"]] for v in axe["violations"]}
    check(axe["counts"]["passes"] > 0 and not rules, f"axe signin {at}: violations {rules}")
# Focus after Sign in has done its work, by real keys: a save in the dialog Sign in opened brings it back to Sign in,
# or to the row's next control where the row has none left, or to the next row's where the row has left the list (No
# profile, once it has a profile), whether the status answers before the dialog has gone or after; a sign-in's
# Waiting… holds it, then Sign in again after a failure, the next control after a success, an offered sign-in's as any
# other's. Never the page. The failure's toast and reason say what is wrong
# without the CLI's next step.
for width in (1100, 390, 320):
    lines = [json.loads(line) for line in (scratch / f"return-{width}.txt").read_text().splitlines()]
    steps = [json.loads(line) if line.startswith('{') else line for line in lines]
    reads = [s for s in steps if isinstance(s, dict)]
    # The row's next control after its status: Copy URL where it shows, else the row's actions menu.
    after = (lambda name: f'Copy {name} URL in {name}') if width == 1100 else (lambda name: f'Actions for {name} in {name}')
    check(len(steps) == 13 and all(s["reached"] for s in reads)
          and [s["focus"] if isinstance(s, dict) else s for s in steps] == [
              'Sign in to gmail in gmail', 'Sign in to legacy in legacy', after('keyed'),
              'status in gmail', 'Sign in to gmail in gmail', 'status in gmail', after('gmail'),
              'status in drive', after('drive'), 'No profile', 'Sign in to keyed in keyed', 'No profile', 'Sign in to keyed in keyed']
          and steps[4]["toast"] == ["Couldn't sign in to gmail: token request refused.", 'invalid_client: bad secret']
          and steps[4]["reason"] == 'Last try failed: token request refused: invalid_client: bad secret',
          f"signin-return at {width}: {steps}")
locked_reason = json.loads(json.loads((scratch / "locked-reason.json").read_text()))
check(locked_reason == {'reason': 'Needs client ID', 'focus': True}, f"config-error: off, gmail's Sign in {locked_reason}")
for mode in ("normal", "reduced"):
    steps = [json.loads(json.loads(line)) for line in (scratch / f"auth-keys-{mode}.txt").read_text().splitlines()]
    trigger = 'BUTTON Sign-inAutomatic'
    want = [(trigger, 'true', 'Automatic'), ('radio Automatic', 'true', 'Automatic'), ('radio API key', 'true', 'API key'),
            ('api-key-header', 'true', 'API key'), ('api-key', 'true', 'API key'), ('api-key-header', 'true', 'API key'),
            ('radio API key', 'true', 'API key'), ('radio Automatic', 'true', 'Automatic'), ('BUTTON Advanced', 'true', 'Automatic'),
            ('BUTTON Advanced', 'true', 'Automatic'), ('client-id', 'true', 'Automatic')]
    check([(s["focus"], s["open"], s["method"]) for s in steps] == want, f"signin-keyboard {mode}: {[(s['focus'], s['open'], s['method']) for s in steps]}")
print(f"{'FAIL' if failed else 'PASS'}: {failed} violated assertions")
sys.exit(bool(failed))
