#!/usr/bin/env python3
"""Assert the motion probe's measurements: smooth frames, no layout shift, compositor-only motion."""
import json
import pathlib
import sys
import urllib.parse

scratch, url = pathlib.Path(sys.argv[1]), sys.argv[2]
failed = 0


def check(condition, message):
    global failed
    if not condition:
        print(f"FAIL {message}")
        failed += 1


def read(name):
    value = json.loads((scratch / name).read_text())
    return json.loads(value) if isinstance(value, str) else value


INTERACTIONS = ['select example', 'select All servers', 'select every item', 'sort', 'sort back', 'select rows', 'clear selection',
                'dialog open', 'dialog close', 'add row', 'remove and undo', 'sign-in state', 'untag']
# Movement, enter, exit and scale use only these.
MOTION = {'transform', 'translate', 'scale', 'rotate', 'opacity'}
# Hover and press states may also change paint-only colour, briefly.
PAINT = {'color', 'background-color', 'border-color', 'border-top-color', 'border-right-color',
         'border-bottom-color', 'border-left-color', 'box-shadow'}
PAINT_MS = 150
# Settings an animation carries; nothing moves through them.
SETTINGS = {'transform-origin', 'animation-fill-mode'}

load = read('load.json')
check(not load['shifts'], f"shift first-load: {load['shifts']}")
check(not load['longFrames'], f"long-frame first-load: {load['longFrames']} ms {load.get('detail')}")
print(f"first-load: shifts={load['shifts']} long={load['longFrames']} fonts={sorted(set(load['fonts']))}")

probe = read('probe.json')
for name in INTERACTIONS:
    r = probe.get(name, {'missing': True})
    if 'missing' in r or 'error' in r:
        check(False, f"missing {name}: {r}")
        continue
    check(not r['shifts'], f"shift {name}: {r['shifts']}")
    check(not r['longFrames'] and r['maxFrame'] <= 50, f"long-frame {name}: max {r['maxFrame']} ms, long {r['longFrames']}")
    check(r['p95Frame'] <= 20, f"frame-p95 {name}: {r['p95Frame']} ms")
    # A running animation that names a property moves it, even where the box cannot show it.
    moved = {p: els for found in (r['properties'], r['declared']) for p, els in found.items() if p not in SETTINGS}
    bad = {p: els for p, els in moved.items() if p not in MOTION | PAINT}
    check(not bad, f"property {name}: animates {bad}")
    slow = {p: r['durations'].get(p) for p in moved if p in PAINT and r['durations'].get(p, 0) > PAINT_MS}
    check(not slow, f"colour-duration {name}: {slow} ms, over {PAINT_MS} ms")
    # A status change or a new list reorders nothing: no row glides, which a layout animation would hide from the
    # shift check.
    if name == 'sign-in state' or name.startswith('select'):
        glides = sorted({el for found in (r['properties'], r['declared']) for p in ('transform', 'translate')
                         for el in found.get(p, []) if el.startswith('tr[')})
        check(not glides, f"row-motion {name}: rows moved {glides}")
    # A row that stays through a sort stays the same row; a removed one may come back new.
    if name.startswith('sort'):
        check(not r['replaced'], f"rows-replaced {name}: {r['replaced']} rows rebuilt instead of moved")
    print(f"{name}: {r['ms']} ms, {r['frames']} frames, {r['dropped']} dropped, p95 {r['p95Frame']} ms, max {r['maxFrame']} ms, "
          f"shifts {len(r['shifts'])}, motion on {sorted(r['properties'])}")

# A dialog that grows keeps its top edge, so the control under the pointer stays there.
tops = probe.get('dialog grow', {}).get('tops', [])
check(len(tops) == 3 and max(tops) - min(tops) <= 1, f"dialog-anchor: the dialog's top went {tops}")
print(f"dialog grow: top {tops}")

# A system theme switch applies at once: nothing fades to the new colours.
theme = [read(f'theme-{step}.json') for step in range(3)]
check([t['dark'] for t in theme] == [False, True, False], f"theme-switch: dark per step {[t['dark'] for t in theme]}")
ran = [m for t in theme[1:] for m in t['ran']]
check(not ran, f"transitions theme switch: {len(ran)} ran, {sorted(set(ran))[:6]}")
print(f"theme switch: {len(ran)} transitions or animations ran")

frames = len(list((scratch / 'frames').glob('*.png')))
check(frames > 60, f"screencast: {frames} frames")
host = urllib.parse.urlsplit(url).hostname
requests = read('requests.json')
requests = requests.get('data', requests)
requests = requests.get('requests', requests) if isinstance(requests, dict) else requests
outside = sorted({r['url'] for r in requests if urllib.parse.urlsplit(r['url']).hostname not in (host, None)})
check(requests and not outside, f"network: {len(requests)} requests, outside {host}: {outside}")
print(f"screencast: {frames} frames; network: {len(requests)} requests, all on {host}")
print(f"{'FAIL' if failed else 'PASS'}: {failed} violated assertions")
sys.exit(bool(failed))
