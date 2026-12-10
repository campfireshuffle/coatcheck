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
    selection sidebar profile-menu context-menu row-menu tag-menu tag-keyboard tag-optimistic tag-quick \
    tag-picker tag-picker-closes icon-clip undo-cancel undo-hide undo-delete drag-add drag-move \
    drag-follow drag-a11y drag-multi select-all bar-profiles bar-sign-out bar-delete resize hide duplicate icon-field icon-open icon-stays-open settings \
    focus-return sheet-focus radio touch-dialog touch-edit select-motion select-reduced \
    phone-header profile-order profile-empty icon-label \
    nested-interactive folder-status autofill fixed; do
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
           "else if (plan.kind === 'exists') save.mutate({ target: plan.server.id, spec: { url: address } })\n"
           "        else setProblem(plan)")
elif case == 'existing-name-api':
    mutate('api.ts', 'status.servers.find((s) => s.name === form.name &&', 'status.servers.find((s) => s.id === form.name &&')
elif case == 'origin-warning':
    mutate('ServerDialog.tsx', '&& clearsSignIn(editing, spec)', '&& clearsSignIn(editing, spec) && false')
elif case == 'origin-warning-api':
    mutate('api.ts', "origin(server.url) !== origin(spec.url ?? '')", "server.url !== spec.url")
elif case == 'profile-hit':
    mutate('ProfileDialog.tsx', 'className="size-10 p-0"', 'className="size-6 min-w-6 p-0"')
elif case == 'selection':
    # A profile lists every server.
    mutate('App.tsx', ": s.profiles.includes(shown))", ": true)")
elif case == 'sidebar':
    # No profile is gone from the sidebar.
    path = src / 'AppSidebar.tsx'
    text = path.read_text()
    start = text.index("              <SidebarMenuItem>\n                <SidebarMenuButton className={item} isActive={selected === 'none'}")
    end = text.index('</SidebarMenuItem>\n', start) + len('</SidebarMenuItem>\n')
    path.write_text(text[:start] + text[end:])
    mutate('AppSidebar.tsx', 'import { CircleDashedIcon, LayersIcon,', 'import { LayersIcon,')
elif case == 'profile-menu':
    # A profile's menu has no Delete.
    mutate('AppSidebar.tsx', "      <Item variant=\"destructive\" onSelect={() => defer('deleteProfile', profile.id, profile.name)}>\n        <Trash2Icon aria-hidden /> Delete\n      </Item>\n", '')
    mutate('AppSidebar.tsx', 'SmileIcon, Trash2Icon }', 'SmileIcon }')
    mutate('AppSidebar.tsx', "import { defer } from '@/store'\n", '')
elif case == 'context-menu':
    # A right-click on a profile opens an empty menu.
    mutate('AppSidebar.tsx', '          <ProfileActions profile={profile} Item={ContextMenuItem} Separator={ContextMenuSeparator} />\n', '')
    mutate('AppSidebar.tsx', 'ContextMenuContent, ContextMenuItem, ContextMenuSeparator, ContextMenuTrigger', 'ContextMenuContent, ContextMenuTrigger')
elif case == 'row-menu':
    # A row's menu has no Duplicate.
    mutate('Grid.tsx', "          <DropdownMenuItem onSelect={() => duplicate(server)}>\n            <CopyPlusIcon aria-hidden /> Duplicate\n          </DropdownMenuItem>\n", '')
    mutate('Grid.tsx', '  CopyPlusIcon,\n', '')
    mutate('Grid.tsx', 'import { defer, duplicate, setProfiles }', 'import { defer, setProfiles }')
elif case == 'tag-menu':
    # Profiles ticks none.
    mutate('Grid.tsx', 'checked={server.profiles.includes(p.id)}', 'checked={false}')
elif case == 'tag-keyboard':
    # Ticking a profile does nothing.
    mutate('Grid.tsx', 'onCheckedChange={(on) => void toggle(p, on === true)}', 'onCheckedChange={() => toggle !== undefined}')
elif case == 'tag-optimistic':
    # The sidebar waits for the daemon before it counts the tag.
    mutate('store.ts', "queryClient.setQueryData<Status>(['status'], (status) =>", "queryClient.setQueryData<Status>(['later'], (status) =>")
elif case == 'tag-quick':
    # Each tick starts from the profiles the row was drawn with, so a second quick tick drops the first.
    mutate('store.ts', 'change(shown?.find((s) => s.id === server.id)?.profiles ?? server.profiles)', 'change(server.profiles ?? shown?.find((s) => s.id === server.id)?.profiles)')
elif case == 'tag-picker':
    # The dialog's picker ignores ticks.
    mutate('ServerDialog.tsx', 'onCheckedChange={(on) => onChange(on ? [...value, p.id] : value.filter((id) => id !== p.id))}', 'onCheckedChange={() => onChange(value)}')
elif case == 'tag-picker-closes':
    # The picker closes on every tick.
    mutate('ServerDialog.tsx', '            onSelect={(e) => e.preventDefault()}\n', '')
elif case == 'icon-clip':
    # The label is drawn unclipped, so a long one spills over the profile's name.
    mutate('shared.tsx', 'place-items-center overflow-hidden rounded-lg', 'place-items-center rounded-lg')
elif case == 'undo-cancel':
    # Undo hides the toast but the Remove is still sent.
    mutate('store.ts', "        window.clearTimeout(p.timer)\n        pending = pending.filter((q) => q !== p)", "        pending = pending.filter((q) => q !== p)")
elif case == 'undo-hide':
    # The row stays on screen while its removal waits.
    mutate('App.tsx', '.filter((s) => !isRemoving(pending, s.id))', '.filter(() => isRemoving !== undefined)')
elif case == 'undo-delete':
    # The profile stays in the sidebar while its deletion waits.
    mutate('App.tsx', 'status.profiles.filter((p) => !isDeleting(pending, p.id))', 'status.profiles.filter(() => isDeleting !== undefined)')
elif case == 'drag-add':
    # A drop onto a profile does nothing.
    mutate('App.tsx', 'if (changed.length > 0) void tag(changed, to, from)', 'if (from === to) void tag(changed, to, from)')
elif case == 'drag-move':
    # Option is ignored: every drop adds.
    mutate('App.tsx', 'const from = alt.current ? profile : undefined', 'const from = alt.current && !alt ? profile : undefined')
elif case == 'drag-follow':
    # The lifted card keeps its place in the row, so a row grabbed mid-way drags a card the pointer has left.
    mutate('App.tsx', 'modifiers={[FollowPointer]}', 'modifiers={[FollowPointer].slice(1)}')
elif case == 'drag-a11y':
    # dnd-kit's own accessibility makes every row a focusable button around its controls.
    mutate('App.tsx', '      plugins={(defaults) => defaults.filter((plugin) => plugin !== Accessibility)}\n', '')
    mutate('App.tsx', 'import { Accessibility, PointerSensor }', 'import { PointerSensor }')
elif case == 'drag-multi':
    # Dragging a selected row takes only that row.
    mutate('App.tsx', 'setDrag({ servers: picked[server.id] ? chosen : [server] })', 'setDrag({ servers: picked[server.id] && !chosen ? chosen : [server] })')
elif case == 'select-all':
    # The header checkbox only ever clears.
    mutate('Grid.tsx', 'onCheckedChange={(on) => table.toggleAllPageRowsSelected(on === true)}', 'onCheckedChange={() => table.toggleAllPageRowsSelected(false)}')
elif case == 'bar-profiles':
    # The bar's Profiles changes only the first selected server.
    mutate('Grid.tsx', '    setProfiles(\n      servers,\n', '    setProfiles(\n      servers.slice(0, 1),\n')
elif case == 'bar-sign-out':
    # Sign out reaches one of the signed-in servers.
    mutate('Grid.tsx', "defer('signOut', signedIn.map((s) => s.id), named(signedIn))", "defer('signOut', signedIn.slice(1).map((s) => s.id), named(signedIn))")
elif case == 'bar-delete':
    # Delete leaves the last selected server.
    mutate('Grid.tsx', "defer('remove', servers.map((s) => s.id), label)", "defer('remove', servers.slice(0, -1).map((s) => s.id), label)")
elif case == 'resize':
    # The saved widths are never read back.
    mutate('App.tsx', 'defaultLayout={layout.defaultLayout}', 'defaultLayout={undefined}')
elif case == 'hide':
    # The trigger only ever shows the sidebar.
    mutate('App.tsx', 'onOpenChange={(show) => (show ? panel.current?.expand() : panel.current?.collapse())}', 'onOpenChange={() => panel.current?.expand()}')
elif case == 'duplicate':
    # Duplicate sends the server as a new one under its own name instead of copying it.
    mutate('store.ts', 'const copy = await api.duplicateServer(server.id)', 'const copy = await api.setServer(undefined, { name: server.name, url: server.url })')
elif case == 'icon-field':
    # A second icon control: the text field beside the tile is back.
    mutate('ProfileDialog.tsx', '            <IconPicker\n', '            <Input id="icon-text" aria-label="Icon text" value={icon} onChange={(e) => setIcon(e.target.value)} placeholder="🙂" {...noAutofill} className="w-14" />\n            <IconPicker\n')
elif case == 'icon-open':
    # A profile's Icon opens the dialog but not the picker.
    mutate('ProfileDialog.tsx', 'last?.icon ? openPicker(e)', 'false ? openPicker(e)')
elif case == 'icon-stays-open':
    # The profile menu hands focus back to its trigger behind the dialog, which closes the picker.
    mutate('AppSidebar.tsx', '<DropdownMenuContent align="start" className="min-w-44" onCloseAutoFocus={(e) => profileDialog.isOpen() && e.preventDefault()}>', '<DropdownMenuContent align="start" className="min-w-44">')
elif case == 'settings':
    # Settings show the address where the admin MCP should be.
    mutate('SettingsDialog.tsx', 'value={`http://${status.listen}/v1/admin/mcp`}', 'value={`http://${status.listen}`}')
elif case == 'folder-status':
    # A folder that cannot load shows the sign-in text and no reason.
    mutate('shared.tsx', "(server.dir ? 'Folder unavailable' : 'Unavailable')", "'Unavailable'")
    mutate('shared.tsx', 'aria-description={reason || undefined}', '')
elif case == 'autofill':
    # The emoji search is left open to password managers.
    mutate('components/ui/emoji-picker.tsx', '          {...noAutofill}\n', '          {...noAutofill}\n          autoComplete="on"\n')
elif case == 'focus-return':
    # Focus goes back to the menu item that opened the dialog, which is gone by then.
    mutate('dialogs.ts', "active?.closest('[role=\"menu\"]')", "active?.closest('[role=\"none\"]')")
elif case == 'sheet-focus':
    # The sheet drops focus on the page when it closes.
    mutate('components/ui/sidebar.tsx', 'opener.current.focus()', 'opener.current.blur()')
elif case == 'radio':
    # Only Radix selects on arrow keys, which needs the key still down when focus moves.
    mutate('components/ui/segmented-control.tsx', 'e.currentTarget.contains(from)) to.click()', 'false) to.click()')
elif case == 'touch-dialog':
    mutate('dialogs.ts', 'if (!touch()) return', 'if (touch() || !touch()) return')
elif case == 'touch-edit':
    mutate('ServerDialog.tsx', 'autoFocus={editing !== undefined && !touch()}', 'autoFocus={editing !== undefined}')
elif case == 'select-motion':
    mutate('App.tsx', '{ duration: 0.2, ease: [0.23, 1, 0.32, 1] }', "{ type: 'spring', duration: 0.5, bounce: 0 }")
elif case == 'select-reduced':
    mutate('App.tsx', 'transition={reduced ? { duration: 0 } :', 'transition={reduced ? { duration: 0.2 } :')
elif case == 'phone-header':
    mutate('App.tsx', '            Server\n', '            <span className="max-sm:sr-only">Server</span>\n')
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
    mutate('ServerDialog.tsx', '            <span className="truncate">{p.name}</span>\n          </DropdownMenuCheckboxItem>',
           '            <button type="button" tabIndex={-1}>x</button>\n            <span className="truncate">{p.name}</span>\n          </DropdownMenuCheckboxItem>')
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
    [[ $case_name != sub-hit ]] || property='hit-area [a-z]*/menu/Profiles:'
    [[ $case_name != existing-name* ]] || property=existing-name
    [[ $case_name != origin-warning* ]] || property=origin-warning
    [[ $case_name != profile-hit ]] || property='hit-area [a-z]*/profile/Choose icon:'
    [[ $case_name != selection ]] || property=selection
    [[ $case_name != sidebar ]] || property=sidebar
    [[ $case_name != profile-menu && $case_name != context-menu ]] || property=profile-menu
    [[ $case_name != row-menu ]] || property=row-menu
    [[ $case_name != tag-menu ]] || property=tag-menu
    [[ $case_name != tag-keyboard && $case_name != tag-optimistic ]] || property=tag-keyboard
    [[ $case_name != tag-quick ]] || property=tag-quick
    [[ $case_name != tag-picker* ]] || property=tag-picker
    [[ $case_name != icon-clip ]] || property='icon-clip [a-z]*/'
    [[ $case_name != undo-cancel && $case_name != undo-hide ]] || property=undo-remove
    [[ $case_name != undo-delete ]] || property=undo-delete
    [[ $case_name != drag-add ]] || property=drag-add
    [[ $case_name != drag-move ]] || property=drag-move
    [[ $case_name != drag-follow ]] || property=drag-follow
    [[ $case_name != drag-a11y ]] || property=drag-a11y
    [[ $case_name != drag-multi ]] || property=drag-multi
    [[ $case_name != select-all ]] || property=select-all
    [[ $case_name != bar-profiles ]] || property=bar-profiles
    [[ $case_name != bar-sign-out && $case_name != bar-delete ]] || property=bar-actions
    [[ $case_name != resize ]] || property=resize
    [[ $case_name != hide ]] || property=hide
    [[ $case_name != duplicate ]] || property=duplicate
    [[ $case_name != icon-field && $case_name != icon-open && $case_name != icon-stays-open ]] || property=icon-control
    [[ $case_name != settings ]] || property=settings
    [[ $case_name != focus-return ]] || property=focus-return
    [[ $case_name != sheet-focus ]] || property='sheet-focus reduced'
    [[ $case_name != autofill ]] || property='autofill autofill-profile'
    [[ $case_name != radio ]] || property=radio
    [[ $case_name != touch-* ]] || property='autofocus reduced'
    [[ $case_name != select-motion ]] || property='select-motion normal'
    [[ $case_name != select-reduced ]] || property='select-motion reduced'
    [[ $case_name != phone-header ]] || property='header reduced'
    [[ $case_name != profile-order ]] || property='autofocus normal'
    [[ $case_name != profile-empty && $case_name != icon-label ]] || property=profile-fields
    [[ $case_name != nested-interactive ]] || property='axe [a-z]*/picker'
    [[ $case_name != folder-status ]] || property=status
    if [[ $status != 1 ]] || ! grep -q "FAIL $property" "$scratch/$case_name.log"; then
      cat "$scratch/$case_name.log"
      echo "Doctor expected a $property assertion failure, not an infrastructure failure" >&2
      exit 1
    fi
  fi
done
printf 'PASS doctor: %s cases (fixed is the product) passed as expected (%ss)\n' "${#cases[@]}" "$((SECONDS - start))"
