#!/usr/bin/env bash
set -euo pipefail
checks=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$checks/../.." && pwd)
port=${1:-17990}
# Cases run in this many lanes at once, each lane on its own port from PORT up.
lanes=${UI_DOCTOR_LANES:-5}
cases=()
scratch=$(mktemp -d "${TMPDIR:-/tmp}/coatcheck-ui-doctor.XXXXXX")
trap 'rm -rf "$scratch"' EXIT
trap 'exit 1' HUP INT TERM
start=$SECONDS
for case_name in baseline hit-area reduced-motion transition menu-hit toggle-hit sub-hit \
    existing-name existing-name-api origin-warning origin-warning-api profile-hit \
    grid-grouping header-menu row-menu one-profile icon-clip undo-cancel undo-hide \
    move-keyboard move-optimistic drag drag-a11y duplicate icon-field icon-open icon-stays-open \
    focus-return radio touch-dialog touch-edit regroup-motion regroup-pop regroup-reduced \
    phone-header profile-order profile-empty icon-label \
    nested-interactive folder-status pager-focus autofill fixed; do
  # UI_DOCTOR_CASES="a b" runs only those cases.
  [[ -z ${UI_DOCTOR_CASES:-} || " $UI_DOCTOR_CASES " == *" $case_name "* ]] || continue
  cases+=("$case_name")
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
src = pathlib.Path(sys.argv[1]) / 'web/src'
case = sys.argv[2]

def mutate(name, old, new):
    path = src / name
    text = path.read_text()
    assert text.count(old) == 1, (name, old)
    path.write_text(text.replace(old, new))

if case == 'existing-name':
    # Saving over the existing server instead of stopping.
    mutate('ServerDialog.tsx', "else setProblem(plan.kind === 'exists' ? { field: 'exists', server: plan.server } : plan)",
           "else if (plan.kind === 'exists') save.mutate({ target: plan.server.id, spec: { url: address, profile } })\n"
           "        else setProblem(plan)")
elif case == 'existing-name-api':
    mutate('api.ts', 'status.servers.find((s) => s.name === form.name &&', 'status.servers.find((s) => s.id === form.name &&')
elif case == 'origin-warning':
    mutate('ServerDialog.tsx', '&& clearsSignIn(editing, spec)', '&& clearsSignIn(editing, spec) && false')
elif case == 'origin-warning-api':
    mutate('api.ts', "origin(server.url) !== origin(spec.url ?? '')", "server.url !== spec.url")
elif case == 'profile-hit':
    mutate('ProfileDialog.tsx', 'className="size-10 p-0"', 'className="size-6 min-w-6 p-0"')
elif case == 'grid-grouping':
    # The grid stays grouped by profile whatever the Group menu says.
    mutate('Grid.tsx', "    grouping === 'profile'\n      ? // Profile groups", "    true\n      ? // Profile groups")
elif case == 'header-menu':
    # A profile's menu has no Delete.
    mutate('Grid.tsx', "          <DropdownMenuSeparator />\n          <DropdownMenuItem variant=\"destructive\" onSelect={() => defer('deleteProfile', profile.id, profile.name)}>\n"
           "            <Trash2Icon aria-hidden /> Delete\n          </DropdownMenuItem>\n", '')
elif case == 'row-menu':
    # A row's menu has no Duplicate.
    mutate('Grid.tsx', "          <DropdownMenuItem onSelect={() => duplicate(server)}>\n            <CopyPlusIcon aria-hidden /> Duplicate\n          </DropdownMenuItem>\n", '')
    mutate('Grid.tsx', '  CopyPlusIcon,\n', '')
    mutate('Grid.tsx', 'import { defer, duplicate, isDeleting', 'import { defer, isDeleting')
elif case == 'one-profile':
    # The dialog's profile ignores the pick.
    mutate('ServerDialog.tsx', '<DropdownMenuRadioGroup value={value} onValueChange={onChange}>', '<DropdownMenuRadioGroup value={value} onValueChange={() => onChange(value)}>')
elif case == 'icon-clip':
    # The label is drawn unclipped, so a long one spills over the profile's name.
    mutate('shared.tsx', 'place-items-center overflow-hidden rounded-lg', 'place-items-center rounded-lg')
elif case == 'undo-cancel':
    # Undo hides the toast but the Remove is still sent.
    mutate('store.ts', "        window.clearTimeout(p.timer)\n        pending = pending.filter((q) => q !== p)", "        pending = pending.filter((q) => q !== p)")
elif case == 'undo-hide':
    # The row stays on screen while its Remove waits.
    mutate('Grid.tsx', '.filter((s) => !isRemoving(pending, s.id))', '.filter(() => isRemoving !== undefined)')
elif case == 'move-keyboard':
    # Move to closes without moving.
    mutate('Grid.tsx', 'if (to && id !== server.profile) move(server, to)', 'if (to && id === "") move(server, to)')
elif case == 'move-optimistic':
    # The row waits for the daemon before it moves.
    mutate('store.ts', '(s.id === server.id ? { ...s, profile: to.id } : s)', '(s)')
elif case == 'drag':
    # A drop onto another group does nothing.
    mutate('Grid.tsx', 'if (!canceled && server && to && to.id !== server.profile) move(server, to)', 'if (!canceled && server && to && to.id === "") move(server, to)')
elif case == 'drag-a11y':
    # dnd-kit's own accessibility makes every row a focusable button around its controls.
    mutate('Grid.tsx', '      plugins={(defaults) => defaults.filter((plugin) => plugin !== Accessibility)}\n', '')
    mutate('Grid.tsx', 'import { Accessibility, PointerSensor }', 'import { PointerSensor }')
elif case == 'duplicate':
    # Duplicate reuses the name, which replaces the server instead of copying it.
    mutate('store.ts', 'const name = status ? freeName(status, server.name) : `${server.name}-2`', 'const name = status ? server.name : freeName(status!, server.name)')
elif case == 'icon-field':
    # A second icon control: the text field beside the tile is back.
    mutate('ProfileDialog.tsx', '            <IconPicker\n', '            <Input id="icon-text" aria-label="Icon text" value={icon} onChange={(e) => setIcon(e.target.value)} placeholder="🙂" {...noAutofill} className="w-14" />\n            <IconPicker\n')
elif case == 'icon-open':
    # A group's Icon opens the dialog but not the picker.
    mutate('ProfileDialog.tsx', 'last?.icon ? openPicker(e)', 'false ? openPicker(e)')
elif case == 'icon-stays-open':
    # The group menu hands focus back to its trigger behind the dialog, which closes the picker.
    mutate('Grid.tsx', ' onCloseAutoFocus={(e) => profileDialog.isOpen() && e.preventDefault()}', '')
elif case == 'folder-status':
    # A folder that cannot load shows the sign-in text and no reason.
    mutate('shared.tsx', "(server.dir ? 'Folder unavailable' : 'Unavailable')", "'Unavailable'")
    mutate('shared.tsx', 'aria-description={reason || undefined}', '')
elif case == 'autofill':
    # The emoji search is left open to password managers.
    mutate('components/ui/emoji-picker.tsx', '          {...noAutofill}\n', '          {...noAutofill}\n          autoComplete="on"\n')
elif case == 'pager-focus':
    # The pager leaves focus on the button it disables.
    mutate('Grid.tsx', '    handoff.current?.current?.focus()\n', '')
elif case == 'focus-return':
    # Focus goes back to the menu item that opened the dialog, which is gone by then.
    mutate('dialogs.ts', "active?.closest('[role=\"menu\"]')", "active?.closest('[role=\"none\"]')")
elif case == 'radio':
    # Only Radix selects on arrow keys, which needs the key still down when focus moves.
    mutate('components/ui/segmented-control.tsx', 'e.currentTarget.contains(from)) to.click()', 'false) to.click()')
elif case == 'touch-dialog':
    mutate('dialogs.ts', 'if (!touch()) return', 'if (touch() || !touch()) return')
elif case == 'touch-edit':
    mutate('ServerDialog.tsx', 'autoFocus={editing !== undefined && !touch()}', 'autoFocus={editing !== undefined}')
elif case == 'regroup-motion':
    mutate('App.tsx', '{ duration: 0.2, ease: [0.23, 1, 0.32, 1] }', "{ type: 'spring', duration: 0.5, bounce: 0 }")
elif case == 'regroup-pop':
    # Leaving rows fade out in place, so the rest wait for them before they move.
    mutate('Grid.tsx', "import { motion } from 'motion/react'", "import { AnimatePresence, motion } from 'motion/react'")
    mutate('Grid.tsx', 'animate: { opacity: 1 } }', 'animate: { opacity: 1 }, exit: { opacity: 0 } }')
    mutate('Grid.tsx', '<Arrivals>{body}</Arrivals>', '<Arrivals><AnimatePresence initial={false}>{body}</AnimatePresence></Arrivals>')
elif case == 'regroup-reduced':
    mutate('App.tsx', 'transition={reduced ? { duration: 0 } :', 'transition={reduced ? { duration: 0.2 } :')
elif case == 'phone-header':
    mutate('App.tsx', '              Server\n', '              <span className="max-sm:sr-only">Server</span>\n')
elif case == 'profile-order':
    # The icon field comes first again, under the Name label.
    path = src / 'ProfileDialog.tsx'
    text = path.read_text()
    name_start = text.index("          <Field data-invalid={problem?.field === 'name'")
    icon_start = text.index("          <Field data-invalid={problem?.field === 'icon'")
    icon_end = text.index('          </Field>\n', icon_start) + len('          </Field>\n')
    path.write_text(text[:name_start] + text[icon_start:icon_end] + text[name_start:icon_start] + text[icon_end:])
elif case == 'profile-empty':
    mutate('ProfileDialog.tsx', "if (!next) setProblem({ field: 'name', message: 'Enter a name.' })\n        else if", 'if')
elif case == 'icon-label':
    mutate('ProfileDialog.tsx', '<FieldLabel htmlFor="profile-icon">', '<FieldLabel htmlFor="profile-icon" className="sr-only">')
elif case == 'nested-interactive':
    # A real control inside each profile option.
    mutate('ServerDialog.tsx', '              {profileName(p)}\n            </DropdownMenuRadioItem>',
           '              <button type="button" tabIndex={-1}>x</button>\n              {profileName(p)}\n            </DropdownMenuRadioItem>')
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
elif case == 'menu-hit':
    path = root / 'dropdown-menu.tsx'
    text = path.read_text()
    old = 'group/dropdown-menu-item relative flex min-h-10 pointer-coarse:min-h-11 '
    assert text.count(old) == 1
    path.write_text(text.replace(old, 'group/dropdown-menu-item relative flex '))
elif case == 'sub-hit':
    path = root / 'dropdown-menu.tsx'
    text = path.read_text()
    old = '"flex min-h-10 pointer-coarse:min-h-11 cursor-default'
    assert text.count(old) == 1
    path.write_text(text.replace(old, '"flex cursor-default'))
elif case == 'toggle-hit':
    path = root / 'toggle.tsx'
    text = path.read_text()
    old = 'min-h-10 min-w-10 pointer-coarse:min-h-11 pointer-coarse:min-w-11 '
    assert text.count(old) == 1
    path.write_text(text.replace(old, ''))
elif case == 'transition':
    path = root / 'button.tsx'
    text = path.read_text()
    old = 'transition-[color,background-color,border-color,box-shadow,opacity,translate]'
    assert text.count(old) == 1
    path.write_text(text.replace(old, 'transition-all'))
PY
done
# Lane i runs every lanes-th case, one after another, on port PORT+i.
lane() {
  local i=$1 n=0 case_name status
  for case_name in "${cases[@]}"; do
    if ((n++ % lanes == i)); then
      status=0
      COATCHECK_UI_SOURCE="$scratch/$case_name" "$checks/run.sh" "$((port + i))" > "$scratch/$case_name.log" 2>&1 || status=$?
      echo "$status" > "$scratch/$case_name.status"
    fi
  done
}
pids=()
for ((i = 0; i < lanes; i++)); do lane "$i" & pids+=($!); done
trap 'kill "${pids[@]}" 2>/dev/null; exit 1' HUP INT TERM
wait "${pids[@]}"
for case_name in "${cases[@]}"; do
  status=$(cat "$scratch/$case_name.status")
  echo "=== $case_name: exit $status ==="
  grep -E '^(FAIL|PASS|normal:|reduced:|UI check)' "$scratch/$case_name.log" || true
  if [[ $case_name == fixed ]]; then
    if [[ $status != 0 ]]; then cat "$scratch/$case_name.log"; exit 1; fi
  else
    property=hit-area
    [[ $case_name != reduced-motion ]] || property=reduced-motion
    [[ $case_name != transition ]] || property=transition
    # Each control mutant must fail on its own control, not on a neighbour.
    [[ $case_name != menu-hit ]] || property='hit-area [a-z]*/menu/'
    [[ $case_name != toggle-hit ]] || property='hit-area [a-z]*/dialog/Remote:'
    [[ $case_name != sub-hit ]] || property='hit-area [a-z]*/menu/Move to:'
    [[ $case_name != existing-name* ]] || property=existing-name
    [[ $case_name != origin-warning* ]] || property=origin-warning
    [[ $case_name != profile-hit ]] || property='hit-area [a-z]*/profile/Choose icon:'
    [[ $case_name != focus-return ]] || property=focus-return
    [[ $case_name != pager-focus ]] || property=pager-focus
    [[ $case_name != autofill ]] || property='autofill autofill-profile'
    [[ $case_name != radio ]] || property=radio
    [[ $case_name != touch-* ]] || property='autofocus reduced'
    [[ $case_name != regroup-motion ]] || property='regroup-motion normal'
    # Group headers that fade out in place are still there once the grid has regrouped.
    [[ $case_name != regroup-pop ]] || property=grid-grouping
    [[ $case_name != regroup-reduced ]] || property='regroup-motion reduced'
    [[ $case_name != phone-header ]] || property='header reduced'
    [[ $case_name != profile-order ]] || property='autofocus normal'
    [[ $case_name != profile-empty && $case_name != icon-label ]] || property=profile-fields
    [[ $case_name != nested-interactive ]] || property='axe [a-z]*/picker'
    [[ $case_name != grid-grouping ]] || property=grid-grouping
    [[ $case_name != header-menu ]] || property=header-menu
    [[ $case_name != row-menu ]] || property=row-menu
    [[ $case_name != one-profile ]] || property=one-profile
    [[ $case_name != folder-status ]] || property=status
    [[ $case_name != icon-clip ]] || property='icon-clip [a-z]*/'
    [[ $case_name != undo-* ]] || property=undo-remove
    [[ $case_name != move-* ]] || property=move-keyboard
    [[ $case_name != drag ]] || property=drag
    [[ $case_name != drag-a11y ]] || property=drag-a11y
    [[ $case_name != duplicate ]] || property=duplicate
    [[ $case_name != icon-field && $case_name != icon-open && $case_name != icon-stays-open ]] || property=icon-control
    if [[ $status != 1 ]] || ! grep -q "FAIL $property" "$scratch/$case_name.log"; then
      cat "$scratch/$case_name.log"
      echo "Doctor expected a $property assertion failure, not an infrastructure failure" >&2
      exit 1
    fi
  fi
done
printf 'PASS doctor: %s cases (fixed is the product) passed as expected (%ss)\n' "${#cases[@]}" "$((SECONDS - start))"
