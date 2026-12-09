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
    'page': {'Group by Profile', 'More', 'Add server', 'Sign in to demo', 'Actions for demo', 'Actions for relay',
             'Actions for docs', 'Actions for example', 'Actions for work', 'Add server to research'},
    'group-menu': {'Profile', 'None'},
    'ungrouped': {'Group by None', 'Actions for demo', 'Actions for relay'},
    'table-menu': {'New profile'},
    'menu': {'Edit', 'Duplicate', 'Move to', 'Sign out', 'Remove'},
    'move-menu': {'No profile', 'example', 'research', 'work'},
    'header-menu': {'Copy all', 'Rename', 'Icon', 'Delete'},
    'dialog': {'name', 'address', 'Remote', 'Skills', 'Cancel', 'Add', 'Close'},
    'picker': {'No profile', 'example', 'research', 'work'},
    'exists': {'name', 'Edit', 'Add'},
    'edit': {'address', 'Save', 'Close'},
    'profile': {'profile-name', 'Choose icon', 'Cancel', 'Create', 'Close'},
}

for mode in ("normal", "reduced"):
    scratch = pathlib.Path(sys.argv[1])
    result = json.loads((scratch / f"{mode}.json").read_text())
    coarse = mode == "reduced"
    # Random icon labels: every row renders, keeps the fixture's height and name position, and clips its label.
    layout = json.loads(json.loads((scratch / f"{mode}-layout.json").read_text()))
    fuzz = json.loads(json.loads((scratch / f"{mode}-fuzz.json").read_text()))
    rows = {row['name']: row for row in layout['groups']}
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
    check(result["profileGroups"] == ['example', 'research', 'work'] and result["ungrouped"] == [],
          f"grid-grouping {mode}: groups by profile {result['profileGroups']}, ungrouped {result['ungrouped']}")
    check('Folder unavailable | folder ~/docs not found' in result["statuses"] and
          not any("sign-in" in status for status in result["statuses"]),
          f"status {mode}: an unavailable folder showed {result['statuses']}")
    check(result["headerItems"] == ['Copy all', 'Rename', 'Icon', 'Delete'],
          f"header-menu {mode}: a profile's menu holds {result['headerItems']}")
    check(result["rowItems"][-5:] == ['Edit', 'Duplicate', 'Move to', 'Sign out', 'Remove'],
          f"row-menu {mode}: a row's menu holds {result['rowItems']}")
    check(result["moveItems"] == ['No profile', 'example', 'research', 'work ✓'],
          f"move-menu {mode}: Move to offers {result['moveItems']}")
    check(result["preselected"] == 'research' and result["picked"] == 'work',
          f"one-profile {mode}: the dialog opened on {result['preselected']!r}, then picked {result['picked']!r}")
    check(result["rowStops"] == 0, f"drag-a11y {mode}: {result['rowStops']} rows became focusable controls")
    check(result["iconControls"] == 1, f"icon-control {mode}: the profile dialog has {result['iconControls']} icon controls")
    check(result["arrowKind"], f"radio {mode}: an arrow key did not select the server type")
    check(result["returned"] == ['Add server to research', 'More'],
          f"focus-return {mode}: closing the dialogs left focus on {result['returned']}")
    want = ['dialog', 'dialog', 'dialog'] if coarse else ['name', 'address', 'profile-name']
    got = [result["openFocus"], result["editFocus"], result["profileFocus"]]
    check(got == want, f"autofocus {mode}: Add server, Edit, New profile focused {got}, want {want}")
    check(result["iconLabel"] == 'Icon' and result["emptyName"] == 'name: Enter a name.',
          f"profile-fields {mode}: icon label {result['iconLabel']!r}, empty name {result['emptyName']!r}")
    header = result["header"]
    group = next((v for k, v in header.items() if k.startswith('Group by')), {'text': '', 'icons': 0})
    check(list(header) == ['Add server'] and header['Add server']['text'] == 'Server',
          f"header {mode}: the top bar shows {header}")
    # Regroup motion settles within 300 ms; under reduced motion nothing outlasts a frame or two.
    limit = 50 if coarse else 300
    check(len(result["regroupMs"]) == 2 and max(result["regroupMs"]) <= limit,
          f"regroup-motion {mode}: rows rested after {result['regroupMs']} ms, limit {limit}")
    check(not result["overlaps"], f"hit-area {mode}: overlapping targets {result['overlaps']}")
    check(result["overflow"]["page"] <= 0 and result["overflow"]["table"] <= 0,
          f"overflow {mode}: sideways scroll needed {result['overflow']}")
    expected_scale = ["1", "1"] if coarse else [".95", ".95"]
    check(result["scale"] == expected_scale and all(value == "0" for value in result["motionTranslation"]),
          f"reduced-motion {mode}: animation scale={result['scale']}, translation={result['motionTranslation']}")
    print(f"{mode}: {len(result['controls'])} controls on {sorted(surfaces)}; floor {floor}; "
          f"overlaps={len(result['overlaps'])}; overflow={result['overflow']}; "
          f"scale={result['scale']}; translation={result['motionTranslation']}; regroup={result['regroupMs']} ms")
# Add server with its profile search open, and Add profile with its emoji search open.
for name in ("normal-autofill-server", "reduced-autofill-server", "autofill-profile"):
    fields = json.loads(json.loads((scratch / f"{name}.json").read_text()))
    check(not fields, f"autofill {name}: password managers may fill {fields}")
# Next to the last page, then Previous back to the first: focus stays on the pager.
pager = [json.loads(line) for line in (scratch / "pager.txt").read_text().splitlines()]
check(pager == ['Previous page', 'Next page'], f"pager-focus: after Enter on Next, then on Previous, focus was on {pager}")
IDS = {'sid': '01900000-0000-7000-8000-00000000b001', 'lid': '01900000-0000-7000-8000-00000000b004',
       'pid': '01900000-0000-7000-8000-00000000a001', 'wid': '01900000-0000-7000-8000-00000000a002',
       'rid': '01900000-0000-7000-8000-00000000a003', 'fid': '00000000-0000-7000-8000-000000000000'}
body = lambda call: json.loads(call.split(" ", 2)[2])
# Remove relay: hidden at once; the DELETE waits out the undo window; Undo sends nothing.
undo = json.loads(json.loads((scratch / "undo.json").read_text()))
check(undo["toast"] and undo["hidden"] and undo["waited"] == [f"DELETE /v1/servers/{IDS['lid']}"],
      f"undo-remove: without Undo sent {undo['waited']}, hidden {undo['hidden']}")
check(undo["undo"] and undo["back"] and undo["undone"] == [], f"undo-remove: after Undo sent {undo['undone']}, back {undo['back']}")
# Move to by keyboard: the row moves at once and one PUT keeps the server as it is, in work.
move = json.loads(json.loads((scratch / "move.json").read_text()))
want = {'url': 'https://example.com/mcp', 'icon': 'auto', 'profile': IDS['wid']}
check(move["before"] == 'example' and move["moved"] == 'work' and move["toast"] and len(move["sent"]) == 1
      and move["sent"][0].startswith(f"PUT /v1/servers/{IDS['sid']} ") and body(move["sent"][0]) == want,
      f"move-keyboard: {move}")
check(len(move["duplicated"]) == 1 and move["duplicated"][0].startswith("PUT /v1/servers/demo-2 ")
      and body(move["duplicated"][0]) == {**want, 'profile': IDS['pid']}, f"duplicate: sent {move['duplicated']}")
# A real pointer drag of relay onto research: a lifted card, research lit, one PUT moving relay.
over = json.loads(json.loads((scratch / "drag-over.json").read_text()))
drag = json.loads(json.loads((scratch / "drag.json").read_text()))
check(over["lifted"] and 'research' in over["over"], f"drag: during the drag {over}")
check(len(drag) == 1 and drag[0].startswith(f"PUT /v1/servers/{IDS['lid']} ")
      and body(drag[0]) == {'url': 'https://example.com/relay', 'icon': 'auto', 'profile': IDS['rid']}, f"drag: dropped and sent {drag}")
# Icon in work's menu opens the picker, which stays open with focus inside; the pick shows on the one control and is saved.
icon = json.loads(json.loads((scratch / "icon.json").read_text()))
check(icon["opened"] and icon["held"] >= 1000 and icon["escaped"] is None and icon["pick"] and icon["shows"] == icon["pick"] and icon["fields"] == ['profile-name']
      and len(icon["sent"]) == 1 and body(icon["sent"][0]).get("icon") == icon["pick"],
      f"icon-control: {icon}")
# Servers with no profile come first, without a header; deleting work moves relay there until Undo.
fallback = json.loads(json.loads((scratch / "fallback.json").read_text()))
layout = ['row', 'group work', 'row']
check(fallback["layout"] == layout and fallback["fallbackLabel"] and not fallback["saysDefault"],
      f"no-profile: rows {fallback['layout']}, want {layout}; plain label {fallback['fallbackLabel']}; says default {fallback['saysDefault']}")
check(fallback["hidden"] and fallback["moved"] == ['row', 'row'] and fallback["restored"] == layout and fallback["undone"] == [],
      f"undo-delete: hidden {fallback['hidden']}, moved {fallback['moved']}, after Undo rows {fallback['restored']} and sent {fallback['undone']}")
check(fallback["waited"] == [f"DELETE /v1/profiles/{IDS['wid']}"], f"undo-delete: without Undo sent {fallback['waited']}")
print(f"{'FAIL' if failed else 'PASS'}: {failed} violated assertions")
sys.exit(bool(failed))
