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


for mode in ("normal", "reduced"):
    result = json.loads((pathlib.Path(sys.argv[1]) / f"{mode}.json").read_text())
    coarse = mode == "reduced"
    check(result["coarse"] == result["reduced"] == coarse, f"{mode}: media emulation")
    check(len(result["controls"]) == 8, f"{mode}: expected eight shared controls")
    floor = 44 if coarse else 40
    for control in result["controls"]:
        name = f"{mode}/{control['name']}"
        check(control["hits"] and min(control["width"], control["height"]) >= floor,
              f"hit-area {name}: {control['width']}x{control['height']}, floor {floor}, hits={control['hits']}")
        if control["transition"] is not None:
            check("all" not in control["transition"].split(", "),
                  f"transition {name}: transition {control['transition']}")
    check(not result["overlaps"], f"hit-area {mode}: overlapping targets {result['overlaps']}")
    expected_scale = ["1", "1"] if coarse else [".95", ".95"]
    check(result["scale"] == expected_scale and all(value == "0" for value in result["motionTranslation"]),
          f"reduced-motion {mode}: animation scale={result['scale']}, translation={result['motionTranslation']}")
    print(f"{mode}: {len(result['controls'])} controls; floor {floor}; "
          f"overlaps={len(result['overlaps'])}; scale={result['scale']}; translation={result['motionTranslation']}")
print(f"{'FAIL' if failed else 'PASS'}: {failed} violated assertions")
sys.exit(bool(failed))
