#!/usr/bin/env bash
# Usage: doctor.sh PORT
# Shows the motion check rejects jank: one mutant per kind of motion must fail on its own
# assertion, and the committed product must pass.
set -euo pipefail
checks=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$checks/../.." && pwd)
port=${1:-17991}
scratch=$(mktemp -d "${TMPDIR:-/tmp}/coatcheck-motion-doctor.XXXXXX")
trap 'rm -rf "$scratch"' EXIT
trap 'exit 1' HUP INT TERM
start=$SECONDS
# The assertion each mutant must fail.
expect() {
  case $1 in
    height) echo 'property add row' ;;
    glide) echo 'row-motion select' ;;
    status-shift) echo 'row-motion sign-in state' ;;
    filter) echo 'property add row' ;;
    slow-colour) echo 'colour-duration remove and undo' ;;
    theme-fade) echo 'transitions theme switch' ;;
    load-jank) echo 'long-frame first-load' ;;
    bar-height) echo 'property select rows' ;;
    dialog-centre) echo 'dialog-anchor' ;;
  esac
}
cases=(fixed height glide status-shift filter slow-colour theme-fade load-jank bar-height dialog-centre)
for case_name in "${cases[@]}"; do
  mkdir "$scratch/$case_name"
  git -C "$root" archive HEAD web | tar -x -C "$scratch/$case_name"
  python3 - "$scratch/$case_name/web/src" "$case_name" <<'PY'
import pathlib, sys
src, case = pathlib.Path(sys.argv[1]), sys.argv[2]

def mutate(name, old, new):
    path = src / name
    text = path.read_text()
    assert text.count(old) == 1, (name, old)
    path.write_text(text.replace(old, new))

if case == 'height':
    # Rows grow open instead of fading in.
    mutate('Grid.tsx', "animate={{ opacity: drag.isDragging ? 0.4 : 1 }}", "animate={{ opacity: drag.isDragging ? 0.4 : 1, height: drag.isDragging ? 40 : 56 }}")
    mutate('Grid.tsx', "? { opacity: 0 } : false", "? { opacity: 0, height: 0 } : false")
elif case == 'glide':
    # Choosing another sidebar item keeps the rows both lists share, and they glide across the new ones.
    mutate('Grid.tsx', '<Arrivals key={list}>', '<Arrivals key={list && 0}>')
elif case == 'status-shift':
    # A ready row's status is taller than a Sign in button, so signing in pushes the rows below.
    mutate('shared.tsx', 'inline-flex h-10 max-w-[min(100%,var(--room,100%))]', 'inline-flex h-16 max-w-[min(100%,var(--room,100%))]')
elif case == 'filter':
    # Rows come into focus from a blur.
    mutate('Grid.tsx', "animate={{ opacity: drag.isDragging ? 0.4 : 1 }}", "animate={{ opacity: drag.isDragging ? 0.4 : 1, filter: drag.isDragging ? 'blur(1px)' : 'blur(0px)' }}")
    mutate('Grid.tsx', "? { opacity: 0 } : false", "? { opacity: 0, filter: 'blur(4px)' } : false")
elif case == 'slow-colour':
    # A row's open-menu highlight fades in over 300 ms instead of at once.
    mutate('components/ui/table.tsx', 'border-b transition-colors hover:bg-muted/50', 'border-b transition-colors duration-300 hover:bg-muted/50')
elif case == 'load-jank':
    # The first status blocks the page for 120 ms.
    mutate('App.tsx', '  const reduced = useReducedMotion()\n',
           '  const reduced = useReducedMotion()\n'
           '  useMemo(() => { for (const end = performance.now() + 120; data && performance.now() < end; ); }, [data])\n')
elif case == 'bar-height':
    # The action bar grows open instead of rising into place.
    mutate('App.tsx', 'initial={{ opacity: 0, y: 8 }}', 'initial={{ opacity: 0, height: 0 }}')
    mutate('App.tsx', 'animate={{ opacity: 1, y: 0 }}', "animate={{ opacity: 1, height: 'auto' }}")
elif case == 'dialog-centre':
    # The server dialog is centred again, so it moves up as its content grows.
    mutate('ServerDialog.tsx', 'top-[10dvh] flex max-h-[80dvh] translate-y-0 flex-col', 'flex max-h-[calc(100dvh-2rem)] flex-col')
elif case == 'theme-fade':
    # A system theme switch cross-fades every colour to the new theme.
    mutate('index.css', '    transition-duration: 0s;\n', '')
PY
done
run() {
  local status=0
  COATCHECK_UI_SOURCE="$scratch/$1" "$checks/run.sh" "$2" > "$scratch/$1.log" 2>&1 || status=$?
  echo "$status" > "$scratch/$1.status"
}
# One at a time: frame timing is the thing measured, so no case may load the machine for another.
for case_name in "${cases[@]}"; do run "$case_name" "$port"; done
for case_name in "${cases[@]}"; do
  status=$(cat "$scratch/$case_name.status")
  echo "=== $case_name: exit $status ==="
  grep -E '^(FAIL|PASS)' "$scratch/$case_name.log" || true
  if [[ $case_name == fixed ]]; then
    if [[ $status != 0 ]]; then cat "$scratch/$case_name.log"; exit 1; fi
  elif [[ $status != 1 ]] || ! grep -q "^FAIL $(expect "$case_name")" "$scratch/$case_name.log"; then
    cat "$scratch/$case_name.log"
    echo "Doctor expected a '$(expect "$case_name")' failure, not an infrastructure failure" >&2
    exit 1
  fi
done
printf 'PASS motion doctor: %s mutants rejected; current product accepted (%ss)\n' "$((${#cases[@]} - 1))" "$((SECONDS - start))"
