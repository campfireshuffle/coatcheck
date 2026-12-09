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
for case_name in baseline hit-area reduced-motion transition menu-hit toggle-hit picker-hit \
    existing-name existing-name-api origin-warning origin-warning-api profile-hit \
    grid-grouping header-menu multiselect keyboard icon-clip drop-warning undo-keep undo-defer \
    focus-return radio touch-dialog touch-edit touch-picker regroup-motion regroup-pop regroup-reduced \
    phone-header phone-group profile-order profile-empty icon-label picker-name search-name \
    nested-interactive folder-status pager-focus autofill no-profile fixed; do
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
           "else if (plan.kind === 'exists') save.mutate({ target: plan.server.id, spec: { url: address, profiles: chosen } })\n"
           "        else setProblem(plan)")
elif case == 'existing-name-api':
    mutate('api.ts', 'status.servers.find((s) => s.name === form.name &&', 'status.servers.find((s) => s.id === form.name &&')
elif case == 'origin-warning':
    mutate('ServerDialog.tsx', '&& clearsSignIns(editing, spec)', '&& clearsSignIns(editing, spec) && false')
elif case == 'origin-warning-api':
    mutate('api.ts', "origin(server.url) !== origin(spec.url ?? '')", "server.url !== spec.url")
elif case == 'profile-hit':
    mutate('ProfileDialog.tsx', 'className="w-14 text-center"', 'className="w-6 min-w-6 text-center"')
elif case == 'grid-grouping':
    # The grid stays grouped by profile whatever the Group menu says.
    mutate('Grid.tsx', "state: { grouping: grouping === 'none' ? [] : [grouping], sorting }", "state: { grouping: grouping === 'none' ? [] : ['profile'], sorting }")
elif case == 'header-menu':
    # A profile's menu has no Delete.
    mutate('Grid.tsx', "          <DropdownMenuSeparator />\n          <DropdownMenuItem variant=\"destructive\" onSelect={() => defer('deleteProfile', { profile: profile.id, label: profile.name })}>\n"
           "            <Trash2Icon aria-hidden /> Delete\n          </DropdownMenuItem>\n", '')
elif case == 'no-profile':
    # Picking a profile keeps No profile alongside it.
    mutate('ServerDialog.tsx', "const next = id === fallback ? [] : chosen.includes(id) ? chosen.filter((c) => c !== id) : [...chosen.filter((c) => c !== fallback), id]",
           "const next = chosen.includes(id) ? chosen.filter((c) => c !== id) : [...chosen, id]")
elif case == 'multiselect':
    mutate('ServerDialog.tsx', 'onSelect={() => toggle(p.id)}', "onSelect={() => toggle('')}")
elif case == 'keyboard':
    # The search only for long lists: with three profiles focus lands on the bare list.
    mutate('ServerDialog.tsx', '<CommandInput placeholder="Find a profile" value={search} onValueChange={setSearch} {...noAutofill} />',
           '{profiles.length > 6 && <CommandInput placeholder="Find a profile" value={search} onValueChange={setSearch} {...noAutofill} />}')
elif case == 'icon-clip':
    # The label is drawn unclipped, so a long one spills over the profile's name.
    mutate('shared.tsx', 'place-items-center overflow-hidden rounded-lg', 'place-items-center rounded-lg')
elif case == 'drop-warning':
    mutate('ServerDialog.tsx', 'filter((m) => m.signedIn && !chosen.includes(m.id) && !isFallback(m))', 'filter(() => false)')
elif case == 'undo-keep':
    # The PUT drops the signed-in profile at once, so Undo has nothing to restore.
    mutate('ServerDialog.tsx', "save.mutate({ ...plan, spec: { ...plan.spec, profiles: [...plan.spec.profiles, ...deferred.map((m) => m.id)] } })",
           'save.mutate(plan)')
elif case == 'undo-defer':
    # The dropped profile silently stays: no deferred Remove follows the undo window.
    mutate('ServerDialog.tsx', "for (const m of deferred) defer(", "for (const m of deferred.filter(() => false)) defer(")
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
elif case == 'touch-picker':
    mutate('ServerDialog.tsx', 'if (!touch()) return', 'if (touch() || !touch()) return')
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
    mutate('App.tsx', '      {label}\n', '      <span className="max-sm:sr-only">{label}</span>\n')
elif case == 'phone-group':
    mutate('App.tsx', '<ListTreeIcon aria-hidden className="text-muted-foreground sm:hidden" />', '')
    mutate('App.tsx', ' ListTreeIcon,', '')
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
elif case == 'picker-name':
    mutate('ServerDialog.tsx', 'aria-labelledby="profiles-label"\n        onOpenAutoFocus', 'onOpenAutoFocus')
elif case == 'search-name':
    mutate('ServerDialog.tsx', 'label="Profiles"\n', '')
elif case == 'nested-interactive':
    # A real control inside each option, as a hidden checkbox button was.
    mutate('ServerDialog.tsx', '<ProfileIcon profile={p} className="size-5 rounded-md text-xs" />}',
           '<>\n                    <button type="button" tabIndex={-1} aria-hidden />\n                    <ProfileIcon profile={p} className="size-5 rounded-md text-xs" />\n                  </>}')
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
elif case == 'picker-hit':
    path = root / 'command.tsx'
    text = path.read_text()
    old = 'min-h-10 pointer-coarse:min-h-11 '
    assert text.count(old) == 1
    path.write_text(text.replace(old, ''))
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
    [[ $case_name != picker-hit ]] || property='hit-area [a-z]*/picker/'
    [[ $case_name != existing-name* ]] || property=existing-name
    [[ $case_name != origin-warning* ]] || property=origin-warning
    [[ $case_name != profile-hit ]] || property='hit-area [a-z]*/profile/profile-icon:'
    [[ $case_name != focus-return ]] || property=focus-return
    [[ $case_name != pager-focus ]] || property=pager-focus
    [[ $case_name != autofill ]] || property='autofill autofill-profile'
    [[ $case_name != radio ]] || property=radio
    [[ $case_name != touch-* ]] || property='autofocus reduced'
    [[ $case_name != regroup-motion && $case_name != regroup-pop ]] || property='regroup-motion normal'
    [[ $case_name != regroup-reduced ]] || property='regroup-motion reduced'
    [[ $case_name != phone-* ]] || property='header reduced'
    [[ $case_name != profile-order ]] || property='autofocus normal'
    [[ $case_name != profile-empty && $case_name != icon-label ]] || property=profile-fields
    [[ $case_name != picker-name && $case_name != nested-interactive ]] || property='axe [a-z]*/picker'
    [[ $case_name != search-name ]] || property=search-name
    [[ $case_name != grid-grouping ]] || property=grid-grouping
    [[ $case_name != header-menu ]] || property=header-menu
    [[ $case_name != multiselect ]] || property=multiselect
    [[ $case_name != no-profile ]] || property='no-profile picker'
    [[ $case_name != folder-status ]] || property=status
    [[ $case_name != keyboard ]] || property=keyboard
    [[ $case_name != icon-clip ]] || property='icon-clip [a-z]*/'
    [[ $case_name != drop-warning ]] || property=drop-warning
    [[ $case_name != undo-* ]] || property=undo-drop
    if [[ $status != 1 ]] || ! grep -q "FAIL $property" "$scratch/$case_name.log"; then
      cat "$scratch/$case_name.log"
      echo "Doctor expected a $property assertion failure, not an infrastructure failure" >&2
      exit 1
    fi
  fi
done
printf 'PASS doctor: baseline and %s property mutants rejected; current product accepted (%ss)\n' "$((${#cases[@]} - 2))" "$((SECONDS - start))"
