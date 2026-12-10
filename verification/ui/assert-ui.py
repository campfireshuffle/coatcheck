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
    'menu': {'Edit', 'Profiles', 'Duplicate', 'Sign out', 'Delete server'},
    'tags': {'example', 'research', 'work'},
    'profile-menu': {'Rename', 'Icon', 'Delete'},
    'context-menu': {'Rename', 'Icon', 'Delete'},
    'dialog': {'name', 'address', 'Remote', 'Skills', 'Cancel', 'Add', 'Close'},
    'picker': {'example', 'research', 'work'},
    'exists': {'name', 'Edit', 'Add'},
    'edit': {'address', 'Save', 'Close'},
    'profile': {'profile-name', 'Choose icon', 'Cancel', 'Create', 'Close'},
    'settings': {'Copy MCP JSON', 'Copy address', 'Copy config', 'Copy state', 'Close'},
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
    check(result["originWarning"], f"origin-warning {mode}: a new origin showed no sign-in warning before Save")
    check(result["sidebar"][:2] == ['All servers', 'No profile'] and result["sidebar"][2:5] == ['example', 'research', 'work'] and result["sidebar"][-1] == 'Settings',
          f"sidebar {mode}: the sidebar lists {result['sidebar']}")
    want = {'all': ['demo', 'docs', 'relay', 'solo'], 'work': ['docs', 'relay'], 'none': ['solo'], 'research': []}
    check(result["listed"] == want, f"selection {mode}: listed {result['listed']}, want {want}")
    check('Folder unavailable | folder ~/docs not found' in result["statuses"] and
          not any("sign-in" in status for status in result["statuses"]),
          f"status {mode}: an unavailable folder showed {result['statuses']}")
    check(result["profileItems"] == ['Rename', 'Icon', 'Delete'] and result["contextItems"] == ['Rename', 'Icon', 'Delete'],
          f"profile-menu {mode}: ⋯ holds {result['profileItems']}, right-click {result['contextItems']}")
    check(result["rowItems"][-5:] == ['Edit', 'Profiles', 'Duplicate', 'Sign out', 'Delete server'],
          f"row-menu {mode}: a row's menu holds {result['rowItems']}")
    check(result["tagItems"] == ['example', 'research', 'work ✓'], f"tag-menu {mode}: Profiles offers {result['tagItems']}")
    check(result["preselected"] == 'research' and result["picked"] == 'research work' and result["stays"] and result["editProfiles"] == 'work',
          f"tag-picker {mode}: opened on {result['preselected']!r}, then {result['picked']!r} (stayed open {result['stays']}); edit relay shows {result['editProfiles']!r}")
    check(result["settingsText"] == ['http://' + result_listen, '/home/me/.config/coatcheck/config.toml', '/home/me/.local/state/coatcheck',
                                     'http://' + result_listen + '/v1/admin/mcp'],
          f"settings {mode}: shows {result['settingsText']}")
    check(result["rowStops"] == 0, f"drag-a11y {mode}: {result['rowStops']} rows became focusable controls")
    check(result["iconControls"] == 1, f"icon-control {mode}: the profile dialog has {result['iconControls']} icon controls")
    check(result["arrowKind"], f"radio {mode}: an arrow key did not select the server type")
    check(result["returned"] == ['Add server', 'New profile'] and result["renameReturned"] == 'Actions for work',
          f"focus-return {mode}: closing the dialogs left focus on {result['returned']}, then {result['renameReturned']}")
    want = ['dialog', 'dialog', 'dialog'] if coarse else ['name', 'address', 'profile-name']
    got = [result["openFocus"], result["editFocus"], result["profileFocus"]]
    check(got == want, f"autofocus {mode}: Add server, Edit, New profile focused {got}, want {want}")
    check(result["iconLabel"] == 'Icon' and result["emptyName"] == 'name: Enter a name.',
          f"profile-fields {mode}: icon label {result['iconLabel']!r}, empty name {result['emptyName']!r}")
    header = {k: v for k, v in result["header"].items() if k != 'Toggle Sidebar'}
    check(list(header) == ['Add server'] and header['Add server']['text'] == 'Server',
          f"header {mode}: the top bar shows {result['header']}")
    check(result["phone"] == coarse, f"phone {mode}: the sidebar is a sheet: {result['phone']}")
    check(result["sheetFocus"] == (['Escape', 'choice'] if coarse else []),
          f"sheet-focus {mode}: closing the sheet left focus on {result['sheetFocus']}")
    # Rows rest within 300 ms of a choice; under reduced motion nothing outlasts a frame or two.
    limit = 50 if coarse else 300
    check(len(result["selectMs"]) == 5 and max(result["selectMs"]) <= limit,
          f"select-motion {mode}: rows rested after {result['selectMs']} ms, limit {limit}")
    check(not result["overlaps"], f"hit-area {mode}: overlapping targets {result['overlaps']}")
    check(result["overflow"]["page"] <= 0 and result["overflow"]["table"] <= 0,
          f"overflow {mode}: sideways scroll needed {result['overflow']}")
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
# Delete server relay: hidden at once; remove_server waits out the undo window; Undo sends nothing.
undo = json.loads(json.loads((scratch / "undo.json").read_text()))
check(undo["toast"] and undo["hidden"] and undo["waited"] == [f'remove_server {{"server":"{IDS["lid"]}"}}'],
      f"undo-remove: without Undo sent {undo['waited']}, hidden {undo['hidden']}")
check(undo["undo"] and undo["back"] and undo["undone"] == [], f"undo-remove: after Undo sent {undo['undone']}, back {undo['back']}")
# Profiles by keyboard: the count changes at once and one set_server sends the server's two profiles.
tags = json.loads(json.loads((scratch / "tags.json").read_text()))
want = {'server': IDS['sid'], 'profiles': [IDS['pid'], IDS['rid']]}
check(tags["before"] == '0' and tags["after"] == '1' and tags["checked"] == 'true' and tags["toast"] and len(tags["sent"]) == 1
      and tags["sent"][0].startswith("set_server ") and body(tags["sent"][0]) == want,
      f"tag-keyboard: {tags}")
check(tags["duplicated"] == [f'duplicate_server {{"server":"{IDS["sid"]}"}}'], f"duplicate: sent {tags['duplicated']}")
check(len(tags["quick"]) == 2 and sorted(body(tags["quick"][-1])["profiles"]) == sorted([IDS['pid'], IDS['rid'], IDS['wid']]),
      f"tag-quick: two ticks at once sent {tags['quick']}")
# Real pointer drags of relay onto research: a lifted card, research lit, one set_server that adds research; with ⌥ from work,
# one that moves it; with demo selected too, a card counting two and one set_server for each.
for drag, want in (('add', [(IDS['lid'], [IDS['wid'], IDS['rid']])]), ('move', [(IDS['lid'], [IDS['rid']])]),
                   ('multi', [(IDS['sid'], [IDS['pid'], IDS['rid']]), (IDS['lid'], [IDS['wid'], IDS['rid']])])):
    over = json.loads(json.loads((scratch / f"drag-{drag}-over.json").read_text()))
    sent = json.loads(json.loads((scratch / f"drag-{drag}.json").read_text()))
    check(over["lifted"] and over["over"] == ['research'] and over["count"] == ('2' if drag == 'multi' else None), f"drag-{drag}: during the drag {over}")
    pointer, card = json.loads(json.loads((scratch / f"drag-{drag}-setup.json").read_text()))['to'], over["lifted"] or {}
    check(card.get('left', 1e9) <= pointer[0] <= card.get('right', -1) and card.get('top', 1e9) <= pointer[1] <= card.get('bottom', -1),
          f"drag-follow {drag}: the lifted card {card} is not under the pointer at {pointer}")
    check(all(call.startswith("set_server ") for call in sent)
          and [body(call) for call in sent] == [{'server': s, 'profiles': p} for s, p in want], f"drag-{drag}: dropped and sent {sent}")
# Select all, a Shift range, and the action bar on demo, relay and solo.
select = json.loads(json.loads((scratch / "select.json").read_text()))
check(select["selectAll"] == {'rows': ['demo', 'docs', 'relay', 'solo'], 'header': 'true', 'bar': '4 selected', 'some': 'mixed', 'none': True},
      f"select-all: {select['selectAll']}")
check(select["range"] == ['demo', 'docs', 'relay'] and select["picked"] == ['demo', 'relay', 'solo'], f"select-range: {select['range']}, then {select['picked']}")
oid = '01900000-0000-7000-8000-00000000b003'
check(select["ticks"] == {'example': 'mixed', 'research': 'false', 'work': 'mixed'}
      and [body(call) for call in select["tagged"]] == [{'server': IDS['sid'], 'profiles': [IDS['pid'], IDS['rid']]},
                                                       {'server': IDS['lid'], 'profiles': [IDS['wid'], IDS['rid']]},
                                                       {'server': oid, 'profiles': [IDS['rid']]}],
      f"bar-profiles: offered {select['ticks']}, sent {select['tagged']}")
check(select["hidden"] and select["cleared"] and select["after"] == sorted(
          [f'remove_server {{"server":"{s}"}}' for s in (IDS['sid'], IDS['lid'], oid)] +
          [f'sign_out {{"server":"{s}"}}' for s in (IDS['lid'], oid)]),
      f"bar-actions: hidden {select['hidden']}, bar gone {select['cleared']}, then sent {select['after']}")
# The sidebar's width survives a reload. Hidden, it takes no focus; it hides for the visit, and comes back at its width.
resize = [json.loads(json.loads((scratch / f"resize-{step}.json").read_text())) for step in range(7)]
widths = [round(r['width'] or 0) for r in resize]
check(widths[1] - widths[0] >= 60 and abs(widths[2] - widths[1]) <= 1, f"resize: widths {widths}")
shown = [r['width'] > 0 and not r['inert'] for r in resize]
check(widths[3] == widths[5] == 0 and resize[3]['inert'] and resize[5]['inert'] and abs(widths[4] - widths[1]) <= 1
      and abs(widths[6] - widths[1]) <= 1 and shown[4] and shown[6], f"hide: widths {widths}, inert {[r['inert'] for r in resize]}")
# Icon in work's menu opens the picker, which stays open with focus inside; the pick shows on the one control and is saved.
icon = json.loads(json.loads((scratch / "icon.json").read_text()))
check(icon["opened"] and icon["held"] >= 1000 and icon["escaped"] is None and icon["pick"] and icon["shows"] == icon["pick"] and icon["fields"] == ['profile-name']
      and len(icon["sent"]) == 1 and body(icon["sent"][0]).get("icon") == icon["pick"],
      f"icon-control: {icon}")
# Deleting the chosen profile from its right-click menu: gone at once, the list falls back to all,
# its servers count as in no profile; Undo sends nothing; without Undo remove_profile follows.
delete = json.loads(json.loads((scratch / "delete.json").read_text()))
check(delete["items"] == ['Rename', 'Icon', 'Delete'] and delete["hidden"] and delete["fellBack"] == 'All servers'
      and delete["before"] == '1' and delete["orphans"] == '3' and delete["back"] and delete["undone"] == [],
      f"undo-delete: {delete}")
check(delete["waited"] == [f'remove_profile {{"profile":"{IDS["wid"]}"}}'], f"undo-delete: without Undo sent {delete['waited']}")
print(f"{'FAIL' if failed else 'PASS'}: {failed} violated assertions")
sys.exit(bool(failed))
