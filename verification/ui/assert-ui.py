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
    'page': {'Group by Profile', 'Add profile', 'Add server', 'Sign in to demo (example)',
             'Actions for demo (example)', 'Actions for demo (work)', 'Actions for example', 'Actions for work',
             'Actions for docs (work)', 'Copy all example endpoints', 'Copy all work endpoints',
             'Add server to research'},
    'group-menu': {'Profile', 'Server', 'None'},
    'by-server': {'Group by Server', 'Edit demo', 'Edit docs', 'Actions for demo (example)', 'Actions for demo (work)'},
    'menu': {'Edit', 'Remove'},
    'header-menu': {'Add server', 'Edit', 'Delete'},
    'dialog': {'name', 'address', 'Remote', 'Skills', 'Cancel', 'Add', 'Close'},
    'picker': {'example', 'research', 'work'},
    'exists': {'name', 'Edit', 'Add'},
    'edit': {'address', 'Save', 'Close'},
    'profile': {'profile-name', 'profile-icon', 'Cancel', 'Create', 'Close'},
}

# Real key presses on Add server's profile picker: (key, focus, popover open, chips).
KEYS = [
    ('Enter', 'command-input', True, []),
    ('ArrowDown', 'command-input', True, []),
    ('ArrowDown', 'command-input', True, []),
    ('Enter', 'command-input', True, ['work']),
    ('ArrowUp', 'command-input', True, ['work']),
    ('Space', 'command-input', True, ['research', 'work']),
    ('Backspace', 'command-input', True, ['research']),
    ('Escape', 'profiles', False, ['research']),
    ('ArrowDown', 'command-input', True, ['research']),
    ('Tab', 'profiles', False, ['research']),
    ('Backspace', 'profiles', False, []),
    ('Tab', 'Cancel', False, []),
]

for mode in ("normal", "reduced"):
    scratch = pathlib.Path(sys.argv[1])
    result = json.loads((scratch / f"{mode}.json").read_text())
    pressed = [line.split('\t') for line in (scratch / f"{mode}-keys.tsv").read_text().splitlines()]
    coarse = mode == "reduced"
    for want, (key, raw) in zip(KEYS, pressed):
        # On touch the picker opens with focus on its list, so no keyboard covers it.
        if coarse and want[1] == 'command-input':
            want = (key, 'command-list', *want[2:])
        got = json.loads(json.loads(raw))
        state = (key, got['focus'], got['open'], got['chips'])
        check(state == want and got['dialog'], f"keyboard {mode}: after {key} got {state[1:]}, want {want[1:]}")
    check(len(pressed) == len(KEYS) + 1, f"keyboard {mode}: {len(pressed)} presses recorded")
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
    check(result["searchName"] == 'Profiles', f"search-name {mode}: the profile search is named {result['searchName']!r}")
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
    check(result["dropWarning"] == ['drop: Removing work signs out demo/work.'],
          f"drop-warning {mode}: unchecking signed-in work showed {result['dropWarning']}")
    check(result["profileGroups"] == ['example', 'research', 'work'] and result["serverGroups"] == ['demo', 'docs'],
          f"grid-grouping {mode}: groups by profile {result['profileGroups']}, by server {result['serverGroups']}")
    check('Folder unavailable | folder ~/docs not found' in result["statuses"] and
          not any("sign-in" in status for status in result["statuses"]),
          f"status {mode}: an unavailable folder showed {result['statuses']}")
    check('Delete' in result["headerItems"],
          f"header-menu {mode}: a profile cannot be deleted: {result['headerItems']}")
    check(result["preselected"] == ['example'] and result["picked"] == ['example', 'work'],
          f"multiselect {mode}: chips {result['preselected']} then {result['picked']}")
    check(result["arrowKind"], f"radio {mode}: an arrow key did not select the server type")
    check(result["returned"] == ['Actions for example', 'Add profile'],
          f"focus-return {mode}: closing the dialogs left focus on {result['returned']}")
    want = ['dialog', 'command-list', 'dialog', 'dialog'] if coarse else ['name', 'command-input', 'address', 'profile-name']
    got = [result["openFocus"], result["pickerFocus"], result["editFocus"], result["profileFocus"]]
    check(got == want, f"autofocus {mode}: Add server, picker, Edit, New profile focused {got}, want {want}")
    check(result["iconLabel"] == 'Icon' and result["emptyName"] == 'name: Enter a name.',
          f"profile-fields {mode}: icon label {result['iconLabel']!r}, empty name {result['emptyName']!r}")
    header = result["header"]
    group = next((v for k, v in header.items() if k.startswith('Group by')), {'text': '', 'icons': 0})
    check(header.get('Add profile', {}).get('text') == 'Profile' and header.get('Add server', {}).get('text') == 'Server'
          and (group['text'].startswith('Group:') or group['icons'] >= 2),
          f"header {mode}: controls show {header}")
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
# Edit drops work from demo: the PUT keeps it until the Remove's undo window ends.
SID, PID, WID = '01900000-0000-7000-8000-00000000b001', '01900000-0000-7000-8000-00000000a001', '01900000-0000-7000-8000-00000000a002'
PUT = f'PUT /v1/servers/{SID} {{"url":"https://example.com/mcp","icon":"auto","profiles":["{PID}","{WID}"]}}'
undo = json.loads(json.loads((scratch / "undo.json").read_text()))
check(undo["toast"] and undo["waited"] == [PUT, f"DELETE /v1/servers/{SID}?profile={WID}"],
      f"undo-drop: without Undo sent {undo['waited']}, want the PUT keeping work, then its deferred DELETE")
check(undo["undo"] and undo["undone"] == [PUT],
      f"undo-drop: after Undo sent {undo['undone']}, want only the PUT keeping work")
# Servers with no profile come first, without a header; deleting work waits for its undo window.
fallback = json.loads(json.loads((scratch / "fallback.json").read_text()))
layout = ['row', 'group work', 'row']
check(fallback["layout"] == layout and fallback["fallbackLabel"] and not fallback["saysDefault"],
      f"no-profile: rows {fallback['layout']}, want {layout}; plain label {fallback['fallbackLabel']}; says default {fallback['saysDefault']}")
check(fallback["hidden"] and fallback["restored"] == layout and fallback["undone"] == [],
      f"undo-delete: hidden {fallback['hidden']}, after Undo rows {fallback['restored']} and sent {fallback['undone']}")
check(fallback["waited"] == [f"DELETE /v1/profiles/{WID}"], f"undo-delete: without Undo sent {fallback['waited']}")
picker = json.loads(json.loads((scratch / "picker.json").read_text()))
check(picker["opened"] == ["No profile"] and picker["picked"] == ["work"] and picker["cleared"] == ["No profile"],
      f"no-profile picker: opened {picker['opened']}, after work {picker['picked']}, after clearing {picker['cleared']}")
put = [call for call in picker["sent"] if call.startswith("PUT /v1/servers/fresh ")]
check(len(put) == 1 and json.loads(put[0].split(" ", 2)[2])["profiles"] == [WID], f"no-profile picker: sent {picker['sent']}")
FID = '00000000-0000-7000-8000-000000000000'
moved = [json.loads(call.split(" ", 2)[2])["profiles"] if call.startswith("PUT ") else call for call in picker["moved"]]
check(moved == [[FID]], f"move to no profile: sent {picker['moved']}, want one PUT of No profile alone")
print(f"{'FAIL' if failed else 'PASS'}: {failed} violated assertions")
sys.exit(bool(failed))
