#!/usr/bin/env bash
set -euo pipefail
checks=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$checks/../.." && pwd)
port=${1:-17990}
scratch=$(mktemp -d "${TMPDIR:-/tmp}/coatcheck-ui-doctor.XXXXXX")
trap 'rm -rf "$scratch"' EXIT
trap 'exit 1' HUP INT TERM
start=$SECONDS
for case_name in baseline hit-area reduced-motion transition fixed; do
  mkdir "$scratch/$case_name"
  git -C "$root" archive HEAD | tar -x -C "$scratch/$case_name"
  if [[ $case_name == baseline ]]; then
    for component in button input dialog; do
      git -C "$root" show "6567ea5:web/src/components/ui/$component.tsx" > "$scratch/$case_name/web/src/components/ui/$component.tsx"
    done
  fi
  python3 - "$scratch/$case_name" "$case_name" <<'PY'
import pathlib, sys
root = pathlib.Path(sys.argv[1]) / 'web/src/components/ui'
case = sys.argv[2]
if case == 'hit-area':
    for name in ('button.tsx', 'input.tsx'):
        path = root / name
        text = path.read_text()
        old = 'pointer-coarse:min-h-11 pointer-coarse:min-w-11 '
        assert text.count(old) == 1
        path.write_text(text.replace(old, ''))
elif case == 'reduced-motion':
    path = root / 'dialog.tsx'
    text = path.read_text()
    assert text.count('motion-safe:') == 2
    path.write_text(text.replace('motion-safe:', ''))
elif case == 'transition':
    path = root / 'button.tsx'
    text = path.read_text()
    old = 'transition-[color,background-color,border-color,box-shadow,opacity,translate]'
    assert text.count(old) == 1
    path.write_text(text.replace(old, 'transition-all'))
PY
  status=0
  COATCHECK_UI_SOURCE="$scratch/$case_name" "$checks/run.sh" "$port" > "$scratch/$case_name.log" 2>&1 || status=$?
  echo "=== $case_name: exit $status ==="
  grep -E '^(FAIL|PASS|normal:|reduced:|UI check)' "$scratch/$case_name.log" || true
  if [[ $case_name == fixed ]]; then
    if [[ $status != 0 ]]; then cat "$scratch/$case_name.log"; exit 1; fi
  else
    property=hit-area
    [[ $case_name != reduced-motion ]] || property=reduced-motion
    [[ $case_name != transition ]] || property=transition
    if [[ $status != 1 ]] || ! grep -q "FAIL $property" "$scratch/$case_name.log"; then
      cat "$scratch/$case_name.log"
      echo "Doctor expected a $property assertion failure, not an infrastructure failure" >&2
      exit 1
    fi
  fi
done
printf 'PASS doctor: baseline and three property mutants rejected; current product accepted (%ss)\n' "$((SECONDS - start))"
