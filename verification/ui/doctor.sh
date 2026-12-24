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
    existing-name existing-name-api signed-out profile-hit \
    selection sidebar profile-menu context-menu row-menu tag-menu tag-keyboard tag-optimistic tag-quick tag-hold \
    tag-picker tag-picker-closes icon-clip undo-cancel undo-hide undo-delete drag-add drag-profile \
    drag-follow drag-a11y drag-multi drag-first select-all bar-profiles bar-sign-out bar-delete bar-fit bar-dividers bar-focus \
    contrast-row contrast-delete export-header export-profile export-bar export-tool settings-export edit-item row-gap hover-row hover-lighter \
    hover-active hover-shows action-hit resize resize-px hide duplicate icon-field icon-stays-open settings \
    focus-return sheet-focus radio touch-dialog touch-edit select-motion select-reduced \
    phone-header profile-order icon-label \
    pending-box \
    nested-interactive folder-status autofill config-banner config-row config-profile config-bar config-signin \
    emoji-focus server-error server-gone api-gone tool-error server-empty edit-focus edit-gone edit-add undo-hover bar-sign-out-off \
    bar-steady signin-undo undo-keys emoji-preload emoji-cold sidebar-toggle \
    delete-focus status-sort drag-dim empty-copy sidebar-expanded settings-list sidebar-region actions-header source \
    stdio-source stdio-env stdio-invalid stdio-edit stdio-type stdio-focus stdio-twice \
    stdio-name stdio-footer stdio-reject stdio-red stdio-group stdio-remove fixed \
    warning server-icon server-icon-api listen-note listen-reason listen-trim listen-reread listen-pending listen-admin \
    server-name address-empty stdio-home type-column type-sort favicon-shown favicon-fallback profiles-none profiles-scroll \
    profiles-wrap sticky-actions sticky-name sticky-opaque sticky-edges sticky-focus focus-resize status-keyboard status-stops skipped-dot status-column grid-fits \
    bar-cover empty-view focus-reveal focus-room focus-narrow actions-narrow actions-inside status-room status-word \
    profiles-more profiles-more-scroll profiles-more-items profiles-more-resize \
    reason-tooltip reason-key reason-lifetime reason-press reason-escape reason-outside reason-blur signin-reason \
    signin-next return-standin return-handoff return-leave return-leave-late offered-hidden offered-unshown offered-demanded offered-start config-signin-reason \
    signin-spec signin-exclusive signin-status signin-words signin-need signin-need-focus signin-need-touch signin-why signin-collapsed \
    signin-secret-attr signin-secret-storage signin-secret-console signin-secret-fold signin-clear signin-refusal \
    signin-refusal-field signin-keyboard signin-fit signin-contrast; do
  # UI_DOCTOR_CASES="a b" runs only those cases.
  [[ -z ${UI_DOCTOR_CASES:-} || " $UI_DOCTOR_CASES " == *" $case_name "* ]] || continue
  cases+=("$case_name")
  mkdir "$scratch/$case_name"
  git -C "$root" archive HEAD | tar -x -C "$scratch/$case_name"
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
           "else if (plan.kind === 'exists') save.mutate({ kind: 'save', target: plan.server.id, spec: { url: address }, link: [], unlink: [] })\n"
           "        else setProblem(plan)")
elif case == 'existing-name-api':
    mutate('api.ts', 'status.servers.find((s) => s.name === form.name &&', 'status.servers.find((s) => s.id === form.name &&')
elif case == 'signed-out':
    # A save that cost the sign-in reads like any other.
    mutate('api.ts', "signedOut: change.signedOut === true", "signedOut: false")
elif case == 'profile-hit':
    mutate('IconPicker.tsx', 'className="size-10 p-0"', 'className="size-6 min-w-6 p-0"')
elif case == 'selection':
    # A profile lists every server.
    mutate('App.tsx', ": s.profiles.includes(shown))", ": true)")
elif case == 'sidebar':
    # No profile is gone from the sidebar.
    path = src / 'AppSidebar.tsx'
    text = path.read_text()
    start = text.index("              <SidebarMenuItem>\n                <SidebarMenuButton isActive={selected === 'none'}")
    end = text.index('</SidebarMenuItem>\n', start) + len('</SidebarMenuItem>\n')
    path.write_text(text[:start] + text[end:])
    mutate('AppSidebar.tsx', 'import { CircleDashedIcon, ', 'import { ')
elif case == 'profile-menu':
    # A profile's menu has no Delete.
    path = src / 'AppSidebar.tsx'
    text = path.read_text()
    start = text.index('      <Item\n        variant="destructive"')
    end = text.index('      </Item>\n', start) + len('      </Item>\n')
    path.write_text(text[:start] + text[end:])
    mutate('AppSidebar.tsx', 'SettingsIcon, Trash2Icon }', 'SettingsIcon }')
    mutate('AppSidebar.tsx', "import { defer } from '@/store'\n", '')
    mutate('AppSidebar.tsx', 'function ProfileActions({ profile, servers, leave, Item', 'function ProfileActions({ profile, servers, Item')
elif case == 'context-menu':
    # A right-click on a profile opens an empty menu.
    mutate('AppSidebar.tsx', '          <ProfileActions profile={profile} servers={servers} leave={focus.leave} Item={ContextMenuItem} Separator={ContextMenuSeparator} />\n', '')
    mutate('AppSidebar.tsx', 'ContextMenuContent, ContextMenuItem, ContextMenuSeparator, ContextMenuTrigger', 'ContextMenuContent, ContextMenuTrigger')
elif case == 'row-menu':
    # A row's menu has no Duplicate.
    mutate('Grid.tsx', "          <DropdownMenuItem disabled={locked} onSelect={() => duplicate(server)}>\n            <CopyPlusIcon aria-hidden /> Duplicate\n          </DropdownMenuItem>\n", '')
    mutate('Grid.tsx', '  CopyPlusIcon,\n', '')
    mutate('Grid.tsx', 'import { defer, duplicate, isSigningOut,', 'import { defer, isSigningOut,')
elif case == 'tag-menu':
    # Profiles ticks none.
    mutate('Grid.tsx', 'checked={server.profiles.includes(p.id)}', 'checked={false}')
elif case == 'tag-keyboard':
    # Ticking a profile does nothing.
    mutate('Grid.tsx', 'onCheckedChange={(on) => void toggle(p, on === true)}', 'onCheckedChange={() => toggle !== undefined}')
elif case == 'tag-optimistic':
    # The sidebar waits for the daemon before it counts the tag.
    mutate('store.ts', '      optimistic((status) => ({', '      ;((status: Status) => ({')
elif case == 'tag-quick':
    # Each tick sends the whole list of profiles the row was drawn with, so a second quick tick drops the first.
    mutate('store.ts', 'await api.link(server.id, profile.id, !on)', 'await api.setServer(server.id, { profiles: edit(server.profiles) })')
elif case == 'tag-hold':
    # The status poll runs while a tag is saving and shows the daemon's profiles without it.
    mutate('App.tsx', 'enabled: !changing', 'enabled: changing || !changing')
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
    mutate('store.ts', "      onClick: () => {\n        pending = pending.filter((q) => q !== p)", "      onClick: () => {\n        void commit(p)\n        pending = pending.filter((q) => q !== p)")
elif case == 'undo-hide':
    # The row stays on screen while its removal waits.
    mutate('App.tsx', '.filter((s) => !isRemoving(pending, s.id))', '.filter(() => isRemoving !== undefined)')
elif case == 'undo-delete':
    # The profile stays in the sidebar while its deletion waits.
    mutate('App.tsx', 'status.profiles.filter((p) => !isDeleting(pending, p.id))', 'status.profiles.filter(() => isDeleting !== undefined)')
elif case == 'drag-add':
    # A drop onto a profile does nothing.
    mutate('App.tsx', 'if (changed.length > 0) void tag(changed, to)', 'if (changed.length < 0) void tag(changed, to)')
elif case == 'drag-profile':
    # A drop from a profile's list moves the server out of that profile.
    mutate('App.tsx', 'refreshStatus, statusQuery, tag,', 'link, refreshStatus, statusQuery, tag,')
    mutate('App.tsx', 'if (changed.length > 0) void tag(changed, to)',
           "if (changed.length > 0) void (profile ? link(changed, profile, false, '').then(() => tag(changed, to)) : tag(changed, to))")
elif case == 'drag-follow':
    # The lifted card keeps its place in the row, so a row grabbed mid-way drags a card the pointer has left.
    mutate('App.tsx', 'modifiers={[FollowPointer]}', 'modifiers={[FollowPointer].slice(1)}')
elif case == 'drag-a11y':
    # dnd-kit's own accessibility makes every row a focusable button around its controls.
    mutate('App.tsx', '      plugins={(defaults) => defaults.filter((plugin) => plugin !== Accessibility)}\n', '')
    mutate('App.tsx', 'import { Accessibility, PointerSensor }', 'import { PointerSensor }')
elif case == 'drag-multi':
    # Dragging a selected row takes only that row.
    mutate('App.tsx', 'setDrag({ servers: picked[server.id] ? [...chosen]', 'setDrag({ servers: picked[server.id] && chosen.length < 0 ? [...chosen]')
elif case == 'drag-first':
    # The card and the changes start from the first selected row, not the one grabbed.
    mutate('App.tsx', '[...chosen].sort((a, b) => Number(b.id === server.id) - Number(a.id === server.id))', 'chosen')
elif case == 'bar-fit':
    # On a phone the bar's Copy MCP JSON keeps its label, so the bar runs off the screen.
    mutate('Grid.tsx', '<span className="max-sm:sr-only">Copy MCP JSON</span>', '<span>Copy MCP JSON</span>')
elif case == 'bar-dividers':
    # Short dividers stretch from the top, not the middle.
    path = src / 'Grid.tsx'
    text = path.read_text()
    assert text.count('<Separator orientation="vertical" />') == 2
    path.write_text(text.replace('<Separator orientation="vertical" />', '<Separator orientation="vertical" className="h-6" />'))
elif case == 'bar-focus':
    # Delete drops focus on the page.
    mutate('Grid.tsx', "    document.querySelector<HTMLElement>('[data-select-all]')?.focus()\n", '')
elif case == 'contrast-row':
    # A selected row's secondary text keeps its colour on the darker row.
    mutate('index.css', '[data-slot="table-row"][data-state="selected"] .text-muted-foreground', '[data-slot="table-row"][data-state="gone"] .text-muted-foreground')
elif case == 'contrast-delete':
    mutate('Grid.tsx', 'variant="ghost"\n        aria-label="Delete"\n        disabled={locked}\n        className="text-destructive hover:bg-destructive/10 hover:text-destructive"', 'variant="destructive"\n        aria-label="Delete"\n        disabled={locked}')
elif case == 'export-header':
    mutate('App.tsx', 'mcpJSON(listed)', 'mcpJSON(listed.slice(1))')
elif case == 'export-profile':
    mutate('AppSidebar.tsx', 'copyMCP(servers)', 'copyMCP(servers.slice(1))')
elif case == 'export-bar':
    mutate('Grid.tsx', 'copyMCP(servers)', 'copyMCP(servers.slice(1))')
elif case == 'settings-export':
    # Settings offer Copy MCP JSON again.
    mutate('SettingsDialog.tsx', '        </dl>\n', '        </dl>\n        <CopyButton text="{}" what="MCP JSON" />\n')
elif case == 'edit-item':
    # Rename stands where Edit… was.
    mutate('AppSidebar.tsx', '<PencilIcon aria-hidden /> Edit…', '<PencilIcon aria-hidden /> Rename')
elif case == 'row-gap':
    mutate('components/ui/sidebar.tsx', '"flex w-full min-w-0 flex-col gap-1"', '"flex w-full min-w-0 flex-col gap-0"')
elif case == 'hover-row':
    # Only the row's own button lights on hover, so the pointer on its ⋯ leaves the row dark.
    mutate('components/ui/sidebar.tsx', 'group-hover/menu-item:bg-sidebar-accent/50 group-hover/menu-item:text-sidebar-accent-foreground', 'hover:bg-sidebar-accent/50 hover:text-sidebar-accent-foreground')
elif case == 'hover-lighter':
    mutate('components/ui/sidebar.tsx', 'data-active:bg-sidebar-accent!', 'data-active:bg-sidebar-accent/50!')
elif case == 'hover-active':
    mutate('components/ui/sidebar.tsx', 'data-active:bg-sidebar-accent!', 'data-active:bg-sidebar-accent')
elif case == 'hover-shows':
    mutate('components/ui/sidebar.tsx', 'group-hover/menu-item:opacity-100 ', '')
elif case == 'action-hit':
    mutate('components/ui/sidebar.tsx', 'flex size-10 items-center', 'flex size-6 items-center')
elif case == 'resize-px':
    # Widths are kept as a share of the window.
    mutate('App.tsx', 'panel.current?.getSize().inPixels', 'panel.current?.getSize().asPercentage')
    mutate('App.tsx', 'defaultSize={`${width}px`}', "defaultSize={localStorage.getItem(widthKey) ? `${width}%` : '256px'}")
elif case == 'select-all':
    # The header checkbox only ever clears.
    mutate('Grid.tsx', 'onCheckedChange={(on) => table.toggleAllPageRowsSelected(on === true)}', 'onCheckedChange={() => table.toggleAllPageRowsSelected(false)}')
elif case == 'config-banner':
    # The reason the config does not load never shows.
    mutate('App.tsx', '{status.configError && <ConfigError', '{false && <ConfigError')
elif case == 'config-row':
    # A row's Delete stays on while the config does not load.
    mutate('Grid.tsx', '            variant="destructive"\n            disabled={locked}\n', '            variant="destructive"\n')
elif case == 'config-signin':
    # Sign in on a row whose sign-in needs a change still opens Edit while the config does not load.
    mutate('shared.tsx', 'const off = locked && need !== null', 'const off = false && locked')
elif case == 'config-profile':
    # A profile's Edit stays on while the config does not load.
    mutate('AppSidebar.tsx', '<Item disabled={locked} onSelect={() => profileDialog', '<Item onSelect={() => profileDialog')
elif case == 'config-bar':
    # The bar's Delete stays on while the config does not load.
    mutate('Grid.tsx', '        aria-label="Delete"\n        disabled={locked}\n', '        aria-label="Delete"\n')
elif case == 'bar-profiles':
    # The bar's Profiles changes only the first selected server.
    mutate('Grid.tsx', 'link(servers, p, on,', 'link(servers.slice(0, 1), p, on,')
elif case == 'bar-sign-out':
    # Sign out reaches one of the signed-in servers.
    mutate('Grid.tsx', "defer('signOut', signedIn.map((s) => s.id), named(signedIn))", "defer('signOut', signedIn.slice(1).map((s) => s.id), named(signedIn))")
elif case == 'bar-delete':
    # Delete leaves the last selected server.
    mutate('Grid.tsx', "defer('remove', servers.map((s) => s.id), label)", "defer('remove', servers.slice(0, -1).map((s) => s.id), label)")
elif case == 'resize':
    # The saved widths are never read back.
    mutate('App.tsx', 'Number(localStorage.getItem(widthKey)) || 256', '256')
elif case == 'hide':
    # The trigger only ever shows the sidebar.
    mutate('App.tsx', 'onOpenChange={(show) => (show ? panel.current?.expand() : panel.current?.collapse())}', 'onOpenChange={() => panel.current?.expand()}')
elif case == 'duplicate':
    # Duplicate sends the server as a new one under its own name instead of copying it.
    mutate('store.ts', 'mutationFn: () => api.duplicateServer(server.id)', 'mutationFn: () => api.setServer(undefined, { name: server.name, url: server.url })')
elif case == 'icon-field':
    # A second icon control: the text field beside the tile is back.
    mutate('ProfileDialog.tsx', '            <IconPicker\n', '            <Input id="icon-text" aria-label="Icon text" value={icon} onChange={(e) => setIcon(e.target.value)} placeholder="🙂" {...noAutofill} className="w-14" />\n            <IconPicker\n')
elif case == 'icon-stays-open':
    # The profile menu hands focus back to its trigger behind the dialog, which closes the picker.
    mutate('AppSidebar.tsx', '<DropdownMenuContent align="start" className="min-w-44" onCloseAutoFocus={keepFocus}>', '<DropdownMenuContent align="start" className="min-w-44">')
elif case == 'settings':
    # Settings show the address where the admin MCP should be.
    mutate('SettingsDialog.tsx', 'value={status.admin}', 'value={`http://${status.listen}`}')
elif case == 'listen-note':
    # A saved address never says it needs a restart.
    mutate('SettingsDialog.tsx', "restart={status.restart !== ''}", 'restart={false}')
elif case == 'listen-reason':
    # A refused address hides the daemon's reason.
    mutate('SettingsDialog.tsx', "describe(e, 'save')", "describe(e instanceof Error ? null : e, 'save')")
elif case == 'listen-reread':
    # A save leaves the status as it was, so it never says a restart applies it.
    mutate('SettingsDialog.tsx', 'mutationKey: changeKey,', "mutationKey: ['settings', changeKey],")
elif case == 'listen-pending':
    # Reopened, the field shows the running address, not the saved one.
    mutate('SettingsDialog.tsx', 'listen={status.restart || status.listen}', 'listen={status.listen}')
elif case == 'listen-admin':
    # On every network, the admin URL names 0.0.0.0.
    mutate('SettingsDialog.tsx', 'value={status.admin}', 'value={`http://${status.listen}/v1/admin/mcp`}')
elif case == 'listen-trim':
    # The address goes out as typed, spaces and all.
    mutate('SettingsDialog.tsx', 'const next = value.trim()', 'const next = value')
elif case == 'folder-status':
    # A folder that cannot load shows the sign-in text and no reason.
    mutate('shared.tsx', "(server.dir ? 'Folder unavailable' : 'Unavailable')", "'Unavailable'")
    mutate('shared.tsx', "aria-description={reason || skipped.join('. ') || undefined}", '')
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
    # Another list's rows fade in, slowly.
    mutate('Grid.tsx', '<Arrivals key={list}>', '<Arrivals key={list && 0}>')
    mutate('App.tsx', '{ duration: 0.2, ease: [0.23, 1, 0.32, 1] }', "{ type: 'spring', duration: 0.5, bounce: 0 }")
elif case == 'select-reduced':
    # Another list's rows fade in under reduced motion.
    mutate('Grid.tsx', '<Arrivals key={list}>', '<Arrivals key={list && 0}>')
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
elif case == 'icon-label':
    mutate('ProfileDialog.tsx', '<FieldLabel htmlFor="profile-icon">', '<FieldLabel htmlFor="profile-icon" className="sr-only">')
elif case == 'nested-interactive':
    # A real control inside each profile option.
    mutate('ServerDialog.tsx', '            <span className="truncate">{p.name}</span>\n          </DropdownMenuCheckboxItem>',
           '            <button type="button" tabIndex={-1}>x</button>\n            <span className="truncate">{p.name}</span>\n          </DropdownMenuCheckboxItem>')
elif case == 'emoji-focus':
    # The search waits for a focus that went to the popover before the picker loaded.
    mutate('components/ui/emoji-picker.tsx', '          autoFocus={!touch()}\n', '')
    mutate('components/ui/emoji-picker.tsx', 'import { touch } from "@/dialogs"\n', '')
elif case == 'server-error':
    # The field is guessed from the refusal's words.
    mutate('ServerDialog.tsx', "field: fields[e.field] ?? 'address'", "field: /\\bnames?\\b/.test(e.message) ? 'name' : fields.url")
elif case == 'server-gone':
    # The dialog shows a gone target's refusal as its own words, under the field.
    mutate('ServerDialog.tsx', "e.kind === 'tool' && !gone(e)", "e.kind === 'tool' && (gone(e) || !gone(e))")
elif case == 'api-gone':
    # A gone target is known by its words, not its field.
    mutate('api.ts', "e.kind === 'tool' && ['server', 'profile', 'profiles'].includes(e.field)", "/^no (server|profile) \"/.test(e.message)")
elif case == 'server-icon':
    # Rows show the type's glyph whatever the server's icon.
    mutate('Grid.tsx', "{server.icon && server.icon !== 'auto' ? (", "{false ? (")
elif case == 'server-icon-api':
    # The form never sends an icon.
    mutate('api.ts', "if (icon !== (editing?.icon || 'auto'))", "if (false)")
elif case == 'warning':
    # A change done only in part reads as done.
    mutate('store.ts', "    onSuccess: (data) => warnings(data).forEach((w) => toast.warning(w.charAt(0).toUpperCase() + w.slice(1))),\n", '')
    mutate('store.ts', 'describe, warnings, type', 'describe, type')
elif case == 'tool-error':
    # A refused change drops the daemon's reason.
    mutate('api.ts', "return e.message ? `Couldn't ${action}: ${e.message}` : `Couldn't ${action}.`", "return `Couldn't ${action}.`")
elif case == 'server-empty':
    # An empty name goes to the daemon.
    mutate('api.ts', "  if (!form.name) return { kind: 'invalid', field: 'name', message: 'Enter a name.' }\n", '')
elif case == 'address-empty':
    # An empty address goes to the daemon.
    mutate('api.ts', "  if (!form.address) return", "  if (!form.address && false) return")
elif case == 'server-name':
    # A refused name shows under the address.
    mutate('ServerDialog.tsx', "{ name: 'name', icon:", "{ icon:")
elif case == 'edit-focus':
    # Edit opens on the first field, the name.
    mutate('ServerDialog.tsx', 'if (e.defaultPrevented || !request?.server) return', 'if (e.defaultPrevented || request) return')
elif case == 'edit-gone':
    # An Edit dialog stays open on a server or profile that has gone or been renamed.
    mutate('dialogs.ts', 'if (!changed || saving', 'if (changed || !changed || saving')
elif case == 'edit-add':
    # The form follows the live status, so a server gone elsewhere turns it into Add.
    mutate('dialogs.ts', 'return current ?? opened', 'return current ?? (opened && undefined)')
elif case == 'undo-hover':
    # The undo window runs on its own timer, whatever Sonner's toast does.
    mutate('store.ts', '    },\n  })\n  emit()\n}\n', '    },\n  })\n  window.setTimeout(() => void commit(p), UNDO_MS)\n  emit()\n}\n')
elif case == 'bar-sign-out-off':
    # The bar offers Sign out again during its own undo window.
    mutate('Grid.tsx', "&& !isSigningOut(pending, s.id))", "&& (!isSigningOut(pending, s.id) || pending.length >= 0))")
elif case == 'bar-steady':
    # Sign out leaves the bar instead of turning off, so the buttons after it move.
    mutate('Grid.tsx', 'disabled={signedIn.length === 0}', 'hidden={signedIn.length === 0}')
elif case == 'signin-undo':
    # A sign-in leaves the pending sign-out in place, which then undoes it.
    mutate('shared.tsx', '      keepSignedIn(server.id)\n', '')
    mutate('shared.tsx', 'isSigningOut, keepSignedIn,', 'isSigningOut,')
elif case == 'undo-keys':
    # Focus leaving the toast after the hotkey leaves Sonner's timer paused.
    mutate('components/ui/sonner.tsx', '    document.addEventListener("focusout", resume)\n', '')
elif case == 'emoji-preload':
    # The picker's code loads only when its tile is pressed.
    mutate('ProfileDialog.tsx', '  useEffect(() => void loadPicker(), [])\n', '')
    mutate('ProfileDialog.tsx', 'import { useEffect, useState }', 'import { useState }')
    mutate('ProfileDialog.tsx', 'import { IconPicker, loadPicker }', 'import { IconPicker }')
elif case == 'emoji-cold':
    # Keys typed before the picker loads land nowhere.
    mutate('IconPicker.tsx', 'value={search}\n                  onChange={(e) => setSearch(e.target.value)}', 'value=""\n                  readOnly')
    mutate('ProfileDialog.tsx', '  useEffect(() => void loadPicker(), [])\n', '')
    mutate('ProfileDialog.tsx', 'import { useEffect, useState }', 'import { useState }')
    mutate('ProfileDialog.tsx', 'import { IconPicker, loadPicker }', 'import { IconPicker }')
elif case == 'sidebar-toggle':
    # The open sidebar's toggle looks pressed at rest.
    mutate('components/ui/sidebar.tsx', 'className={cn("aria-expanded:bg-transparent", className)}', 'className={cn(className)}')
elif case == 'delete-focus':
    # Focus follows the deleted item off the page.
    mutate('shared.tsx', '      next.current.focus()\n', '      next.current.blur()\n')
elif case == 'status-sort':
    mutate('Grid.tsx', '      sortDescFirst: false,\n', '')
elif case == 'drag-dim':
    mutate('Grid.tsx', 'opacity: drag.isDragging ? 0.4 : 1', 'opacity: drag.isDragging ? 1 : 1')
elif case == 'empty-copy':
    mutate('AppSidebar.tsx', '<Item disabled={servers.length === 0} onSelect', '<Item onSelect')
elif case == 'sidebar-expanded':
    mutate('components/ui/sidebar.tsx', 'aria-expanded={isMobile ? openMobile : open}', 'aria-expanded={isMobile ? open : openMobile}')
elif case == 'settings-list':
    # The copy button sits in the list beside its term and value.
    mutate('SettingsDialog.tsx', '        <CopyButton text={value} what={label.toLowerCase()} />\n      </dd>', '      </dd>\n      <CopyButton text={value} what={label.toLowerCase()} />')
elif case == 'sidebar-region':
    mutate('AppSidebar.tsx', ' role="navigation" aria-label="Sidebar"', '')
elif case == 'actions-header':
    mutate('Grid.tsx', "      header: () => <span className=\"sr-only\">Actions</span>,\n", '')
elif case == 'source':
    mutate('api.ts', "(?:Users|home)", "(?:Nobody)")
elif case == 'stdio-source':
    # A command server's subtitle is its empty URL.
    mutate('api.ts', "  if (server.command) return server.command.replace(home, '$1~')\n", '')
elif case == 'stdio-home':
    # A command keeps its home folders spelled out.
    mutate('api.ts', "return server.command.replace(home, '$1~')", "return server.command")
elif case == 'type-column':
    # The Type column shows the type's long name.
    mutate('Grid.tsx', "      {short}\n", "      {short === 'Skills' ? 'Skills folder' : short}\n")
elif case == 'type-sort':
    # The Type column does not sort.
    mutate('Grid.tsx', "header: 'Type',\n      sortFn: 'alphanumeric',", "header: 'Type',\n      enableSorting: false,")
elif case == 'favicon-shown':
    # Site icons never show.
    mutate('Grid.tsx', "server.favicon && !broken ? (", "server.favicon && broken ? (")
elif case == 'favicon-fallback':
    # A site icon that fails to load stays a broken image.
    mutate('Grid.tsx', " onError={() => setBroken(true)}", "")
elif case == 'profiles-none':
    # No profile is only a dash, read as nothing.
    mutate('Grid.tsx', '        <span className="sr-only">No profile</span>\n', '')
elif case == 'profiles-scroll':
    # Pills that do not fit spill out of their cell.
    mutate('Grid.tsx', "gap-1 overflow-x-auto rounded-md", "gap-1 rounded-md")
elif case == 'profiles-wrap':
    # Pills that do not fit wrap onto more lines.
    mutate('Grid.tsx', "gap-1 overflow-x-auto rounded-md", "flex-wrap gap-1 overflow-x-auto rounded-md")
elif case == 'sticky-actions':
    # Actions scroll away with the table.
    mutate('Grid.tsx', "sm:w-24 right-0 ${sticky}", "sm:w-24")
elif case == 'sticky-name':
    # The name scrolls away with the table.
    mutate('Grid.tsx', "lg:w-auto left-10 ${sticky}", "lg:w-auto")
elif case == 'sticky-opaque':
    # Sticky cells let the columns behind show through.
    mutate('Grid.tsx', "const sticky = 'sticky z-[1] bg-(--row-bg)'", "const sticky = 'sticky z-[1]'")
elif case == 'sticky-edges':
    # No line marks the start edge.
    mutate('Grid.tsx', "box.toggleAttribute('data-scrolled-start', box.scrollLeft > 0)", "box.toggleAttribute('data-scrolled-start', false)")
elif case == 'sticky-focus':
    # A control scrolled into view lands under the sticky cells.
    mutate('Grid.tsx', "      box.style.scrollPaddingInline = `${start}px ${end}px`\n", '')
elif case == 'bar-cover':
    # The bar stacks with the rows, so the sticky cells paint over it.
    mutate('App.tsx', "pointer-events-none sticky bottom-4 z-10 ", "pointer-events-none sticky bottom-4 ")
elif case == 'empty-view':
    # The empty-list message is centred across the whole table, off a phone's screen.
    mutate('Grid.tsx', "sticky left-0 grid h-(--row-height) w-[100cqw]", "grid h-(--row-height)")
elif case == 'focus-reveal':
    # Focus is left where the browser puts it, partly under the sticky cells.
    mutate('Grid.tsx', "box.addEventListener('focusin', reveal)", "box.addEventListener('focusin', () => {})")
elif case == 'focus-room':
    # A Profiles list is as wide as its cell, wider than the room the sticky cells leave.
    mutate('Grid.tsx', '<div className="max-w-(--room) rounded-md', '<div className="rounded-md')
elif case == 'profiles-more':
    # A list with pills hidden past an edge looks the same as one that shows them all.
    path = src / 'Grid.tsx'
    text = path.read_text()
    assert text.count('[mask-image:') == 3
    path.write_text(text.replace('[mask-image:', '[--no-mask:'))
elif case == 'profiles-more-scroll':
    # The fade stays where it was as the pills scroll, at the end even once nothing is past it.
    mutate('Grid.tsx', "  list.addEventListener('scroll', mark, { passive: true })\n", '')
elif case == 'profiles-more-items':
    # A pill added past the end of a full list leaves no fade there.
    mutate('Grid.tsx', "  changed.observe(list, { childList: true })\n", '')
elif case == 'profiles-more-resize':
    # A list that narrows until it hides pills leaves no fade.
    mutate('Grid.tsx', "  resized.observe(list)\n", '')
elif case == 'focus-narrow':
    # At 400 % zoom the Name column keeps its phone width.
    mutate('Grid.tsx', "w-36 max-[24rem]:w-28 ", "w-36 ")
elif case == 'focus-resize':
    # The grid measures its sticky cells only when it mounts, so a resize in place leaves stale room for focus.
    mutate('Grid.tsx', "    const resized = new ResizeObserver(() => {\n      mark()\n      measure()\n    })", "    const resized = new ResizeObserver(() => {\n      mark()\n    })")
elif case == 'actions-narrow':
    # On a phone the actions cell keeps its old width, so the room between the sticky cells is narrower than a status.
    mutate('Grid.tsx', "actions: `w-12 text-right", "actions: `w-14 text-right")
elif case == 'actions-inside':
    # On a phone the actions cell keeps its padding, so a 44 px touch button sticks out of it into the room.
    mutate('Grid.tsx', "text-right max-sm:px-0.5 sm:w-24", "text-right sm:w-24")
elif case == 'status-room':
    # A status may be wider than the room between the sticky cells.
    mutate('shared.tsx', "max-w-[min(100%,var(--room,100%))]", "max-w-full")
elif case == 'status-word':
    # A two-word status stays on one line and is cut.
    mutate('shared.tsx', "leading-tight whitespace-normal", "leading-tight")
elif case == 'grid-fits':
    # The grid is too wide for a laptop beside the sidebar, so it scrolls sideways there too.
    mutate('Grid.tsx', '<Table className="min-w-200 ', '<Table className="min-w-280 ')
elif case == 'status-keyboard':
    # A status dot never takes focus, so its reason is for the pointer only.
    mutate('shared.tsx', "tabIndex={more ? 0 : undefined}", "tabIndex={more && false ? 0 : undefined}")
elif case == 'status-stops':
    # Every status dot is a tab stop.
    mutate('shared.tsx', "tabIndex={more ? 0 : undefined}", "tabIndex={more || true ? 0 : undefined}")
elif case == 'status-column':
    # Status goes back after Profiles, off a phone's first screen.
    path = src / 'Grid.tsx'
    text = path.read_text()
    start = text.index("    helper.accessor((r) => statusRank[shownOf(r)], {")
    end = text.index('    }),\n', start) + len('    }),\n')
    block, text = text[start:end], text[:start] + text[end:]
    at = text.index("    helper.display({\n      id: 'actions',")
    path.write_text(text[:at] + block + text[at:])
elif case == 'reason-tooltip':
    # The reason is a tooltip again, which closes on any scroll around its control.
    mutate('shared.tsx', "import { HoverCard, HoverCardContent, HoverCardTrigger } from '@/components/ui/hover-card'\n", '')
    path = src / 'shared.tsx'
    text = path.read_text()
    start = text.index('function Reason(')
    path.write_text(text[:start] + text[start:].replace('HoverCard', 'Tooltip'))
elif case == 'reason-key':
    # The dot is keyed by its reason, so a new reason remounts it and focus falls to the page.
    mutate('shared.tsx', "key={String(more)}", "key={`${more}${reason}`}")
elif case == 'reason-lifetime':
    # A dot that loses its reason keeps the bubble it had open.
    mutate('shared.tsx', "      key={String(more)}\n", "")
elif case == 'reason-press':
    # The focus a mouse press gives opens the reason that press closed.
    mutate('shared.tsx', "if (!event.currentTarget.matches(':focus-visible')) event.preventDefault()",
           "if (!event.currentTarget.matches(':focus-visible')) void event")
elif case == 'reason-escape':
    # Escape leaves the reason open.
    mutate('shared.tsx', "<HoverCardContent data-reason", "<HoverCardContent onEscapeKeyDown={(event) => event.preventDefault()} data-reason")
elif case == 'reason-outside':
    # A press outside the reason leaves it open.
    mutate('shared.tsx', "<HoverCardContent data-reason", "<HoverCardContent onPointerDownOutside={(event) => event.preventDefault()} data-reason")
elif case == 'reason-blur':
    # Focus leaving the control leaves its reason open.
    mutate('shared.tsx', "        asChild\n        onFocus=", "        asChild\n        onBlur={(event) => event.preventDefault()}\n        onFocus=")
elif case == 'signin-reason':
    # A failed sign-in's reason is for screen readers only.
    mutate('shared.tsx', '<Reason content={why || null}>', '<Reason content={null}>')
elif case == 'signin-next':
    # The page shows the daemon's messages whole, the CLI's next step and all.
    mutate('api.ts', "message.replace(/(?:^|;\\s*)next: [\\s\\S]*$/, '').trim()", 'message.trim()')
elif case == 'return-standin':
    # A dialog whose opener has gone hands focus to the page.
    mutate('dialogs.ts', '(standIn(cell) ?? beside?.())', '(standIn(cell && null) ?? beside?.())')
elif case == 'return-handoff':
    # A status control that goes while it has focus leaves it on the page.
    mutate('shared.tsx', 'if (document.activeElement !== el) return', 'if (document.activeElement !== el || Boolean(el)) return')
elif case == 'return-leave':
    # A dialog whose opener's row has left the list hands focus to the page.
    mutate('dialogs.ts', '(standIn(cell) ?? beside?.())', '(standIn(cell) ?? (beside && null))')
elif case == 'return-leave-late':
    # A status control whose row leaves the list while it has focus, after its dialog has closed, hands focus to the page.
    mutate('shared.tsx', '(standIn(cell) ?? beside())?.focus()', '(standIn(cell) ?? (beside() && null))?.focus()')
elif case == 'offered-hidden':
    # Status loses whether a sign-in is offered.
    mutate('api.ts', 'signInOffered: s.signInOffered === true,', 'signInOffered: false,')
elif case == 'offered-unshown':
    # A row that offers a sign-in shows only its green dot.
    mutate('shared.tsx', "if (shown !== 'available' || !server.signInOffered) return dot", "if (shown !== 'available' || !server.signInOffered || shown) return dot")
elif case == 'offered-demanded':
    # An offered sign-in looks needed: the green dot goes.
    mutate('shared.tsx', '      {dot}\n      <Button ref={handsOnFocus}', '      <Button ref={handsOnFocus}')
elif case == 'offered-start':
    # An offered Sign in starts nothing.
    mutate('shared.tsx', 'onClick={signIn.start} aria-label={`Sign in to ${server.name}`} aria-description="Sign-in offered"',
           'onClick={undefined} aria-label={`Sign in to ${server.name}`} aria-description="Sign-in offered"')
elif case == 'config-signin-reason':
    # Off, Sign in is disabled: no pointer or focus reaches it, so it never says why.
    mutate('shared.tsx', 'aria-disabled={off || undefined}', 'disabled={off}')
elif case == 'skipped-dot':
    # A folder that skipped skills looks ready.
    mutate('shared.tsx', "reason || skipped.length ? 'bg-amber-500'", "reason ? 'bg-amber-500'")
elif case == 'stdio-env':
    # Variables never reach the daemon.
    mutate('api.ts', "upstream = { command: form.address, env: Object.fromEntries(rows.map((row) => [row.name, row.value])),", "upstream = { command: form.address,")
elif case == 'stdio-invalid':
    # A refused variable shows under the command.
    mutate('ServerDialog.tsx', "env: 'env', cwd:", "cwd:")
elif case == 'stdio-edit':
    # Edit opens a command server as HTTP.
    mutate('ServerDialog.tsx', "useState<Kind>(editing?.command ? 'command' : ", "useState<Kind>(")
elif case == 'stdio-type':
    mutate('Grid.tsx', "{ Icon: SquareTerminalIcon, label: 'stdio', short: 'stdio' }", "{ Icon: SquareTerminalIcon, label: 'HTTP', short: 'stdio' }")
elif case == 'stdio-focus':
    # A new variable row leaves focus on Add variable.
    mutate('ServerDialog.tsx', "setAdded(key)", "setAdded(-1)")
elif case == 'stdio-twice':
    # Two rows with one name save, the last one winning.
    mutate('api.ts', "if (twice)\n", "if (twice && false)\n")
elif case == 'stdio-name':
    # Name and value split the row evenly.
    mutate('ServerDialog.tsx', 'className="flex-3"', 'className="flex-2"')
elif case == 'stdio-footer':
    # The whole dialog scrolls and takes Cancel and Add with it.
    mutate('ServerDialog.tsx', '"top-[10dvh] flex max-h-[80dvh] translate-y-0 flex-col"', '"top-[10dvh] max-h-[80dvh] translate-y-0 overflow-y-auto"')
elif case == 'stdio-reject':
    # A rejected save leaves focus and the fields where they were.
    mutate('ServerDialog.tsx', "    wrong?.focus()\n    wrong?.closest", "    wrong?.closest(':not(*)')?.closest")
elif case == 'signin-spec':
    # A typed client secret is never sent; only a cleared one is.
    mutate('api.ts', 'if (clientSecret !== undefined) spec.client_secret = clientSecret', "if (clientSecret === '') spec.client_secret = clientSecret")
elif case == 'signin-exclusive':
    # API key leaves the OAuth fields set, so the daemon refuses the pair.
    mutate('api.ts', "if (method === 'none' || method === 'apiKey') {", "if (method === 'none') {")
elif case == 'signin-status':
    # Status loses whether the client secret is set.
    mutate('api.ts', 'clientSecretSet: s.clientSecretSet === true,', 'clientSecretSet: false,')
elif case == 'signin-words':
    # A server whose API key is set reads Ready, not Key set.
    mutate('shared.tsx', "shown === 'available' && server.signInState === 'key set'", "shown === 'available' && server.signInState === 'never'")
elif case == 'signin-need':
    # Sign in starts a sign-in that can only fail, instead of opening the field it needs.
    mutate('shared.tsx', 'need ? () => serverDialog.open({ server: server.id, profiles: server.profiles, need }) : signIn.start}', 'signIn.start}')
    mutate('shared.tsx', "import { besides, serverDialog, standIn } from '@/dialogs'", "import { besides, standIn } from '@/dialogs'")
elif case == 'signin-need-focus':
    # The dialog opens at the address, as any edit does, instead of the client ID or authorization server.
    mutate('ServerDialog.tsx', 'autoFocus: !touch(),', 'autoFocus: false,')
elif case == 'signin-need-touch':
    # On touch the field a sign-in needs takes focus, and the keyboard comes up over the dialog.
    mutate('ServerDialog.tsx', 'autoFocus: !touch(),', 'autoFocus: true,')
elif case == 'signin-why':
    # The field shows without saying why.
    mutate('ServerDialog.tsx', "(need?.field === id ? <FieldDescription id={`${id}-why`}>{need.why}</FieldDescription> : null)", '(id && need && null)')
elif case == 'signin-collapsed':
    # The Sign-in section starts unfolded.
    mutate('ServerDialog.tsx', 'useState(need !== undefined)', 'useState(true)')
elif case == 'signin-secret-attr':
    # A typed secret lands in the field's value attribute, as a controlled field's does.
    mutate('ServerDialog.tsx', '          type="password"\n', '          type="password"\n          onInput={(e) => e.currentTarget.setAttribute("value", e.currentTarget.value)}\n')
elif case == 'signin-secret-storage':
    # A typed secret is kept as a draft in session storage.
    mutate('ServerDialog.tsx', '          type="password"\n', '          type="password"\n          onInput={(e) => sessionStorage.setItem(id, e.currentTarget.value)}\n')
elif case == 'signin-secret-console':
    # A save logs what it sends.
    mutate('api.ts', '  const result = await api.setServer(target, spec)', '  console.debug(spec)\n  const result = await api.setServer(target, spec)')
elif case == 'signin-secret-fold':
    # Folding the section unmounts its fields, and the secret typed in goes with them.
    mutate('ServerDialog.tsx', '              <CollapsibleContent forceMount className="pt-3 data-[state=closed]:hidden">\n                <FieldGroup>\n                  <SegmentedControl',
           '              <CollapsibleContent className="pt-3">\n                <FieldGroup>\n                  <SegmentedControl')
elif case == 'signin-clear':
    # Clear does nothing.
    mutate('ServerDialog.tsx', '            onClick={() => {\n              onClear()\n', '            onClick={() => {\n              void onClear\n')
elif case == 'signin-refusal':
    # A refused field stays folded away, out of reach.
    mutate('ServerDialog.tsx', 'signInFields.includes(field)) setSignInOpen(true)', 'signInFields.includes(field)) void setSignInOpen')
elif case == 'signin-refusal-field':
    # A refused client ID shows under the address.
    mutate('ServerDialog.tsx', "  client_id: 'client-id', ", '  ')
elif case == 'signin-keyboard':
    # Advanced takes no keyboard focus.
    mutate('ServerDialog.tsx', 'className="-mx-2 self-start px-2', 'tabIndex={-1} className="-mx-2 self-start px-2')
elif case == 'signin-fit':
    # A secret field with a fixed width pushes Clear out of a narrow dialog.
    mutate('ServerDialog.tsx', '          type="password"\n', '          type="password"\n          className="min-w-64"\n')
elif case == 'signin-contrast':
    # An unfolded section's summary sits on the muted fill of an open menu's trigger.
    mutate('ServerDialog.tsx', 'justify-between px-2 aria-expanded:bg-transparent', 'justify-between px-2')
elif case == 'stdio-remove':
    # Removing a row keeps the reason, so its red mark lands on another row.
    mutate('ServerDialog.tsx', "                  setEnv(rows)\n                  setProblem(null)\n", "                  setEnv(rows)\n")
elif case == 'stdio-red':
    # A repeated name turns every name red.
    mutate('ServerDialog.tsx', "(problem.rows ?? env.map((_, i) => i))", "env.map((_, i) => i)")
elif case == 'stdio-group':
    # The whole Environment field is marked invalid, so every row takes the reason's color.
    mutate('ServerDialog.tsx', '    <Field>\n      <FieldLabel id="env-label">', '    <Field data-invalid={invalid.length > 0 || undefined}>\n      <FieldLabel id="env-label">')
elif case == 'export-tool':
    # The page builds the entries from its status instead of asking the export tool.
    mutate('api.ts', "const exported = await call('export')", "const exported = { mcpServers: Object.fromEntries(servers.map((s) => [s.name, { type: 'http', url: s.endpoint }])) }")
elif case == 'pending-box':
    # The spinner sits beside the label instead of over it, so a pending save widens the button.
    mutate('components/ui/spinner.tsx', 'className="inline-grid place-items-center *:[grid-area:1/1]"', 'className="contents"')
if case == 'baseline':
    # Stock controls, with neither the 40 px floor nor the 44 px one on touch.
    for name in ('button.tsx', 'input.tsx'):
        path = root / name
        text = path.read_text()
        old = 'min-h-10 min-w-10 pointer-coarse:min-h-11 pointer-coarse:min-w-11 '
        assert text.count(old) == 1
        path.write_text(text.replace(old, ''))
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
    [[ $case_name != toggle-hit ]] || property='hit-area [a-z]*/dialog/HTTP:'
    [[ $case_name != sub-hit ]] || property='hit-area [a-z]*/menu/Profiles:'
    [[ $case_name != existing-name* ]] || property=existing-name
    [[ $case_name != profile-hit ]] || property='hit-area [a-z]*/profile/Choose icon:'
    [[ $case_name != selection ]] || property=selection
    [[ $case_name != sidebar ]] || property=sidebar
    [[ $case_name != profile-menu && $case_name != context-menu ]] || property=profile-menu
    [[ $case_name != row-menu ]] || property=row-menu
    [[ $case_name != tag-menu ]] || property=tag-menu
    [[ $case_name != tag-keyboard && $case_name != tag-optimistic ]] || property=tag-keyboard
    [[ $case_name != tag-quick ]] || property=tag-quick
    [[ $case_name != tag-hold ]] || property=tag-hold
    [[ $case_name != tag-picker* ]] || property=tag-picker
    [[ $case_name != icon-clip ]] || property='icon-clip [a-z]*/'
    [[ $case_name != undo-cancel && $case_name != undo-hide ]] || property=undo-remove
    [[ $case_name != undo-delete ]] || property=undo-delete
    [[ $case_name != drag-add ]] || property=drag-add
    [[ $case_name != drag-profile ]] || property=drag-profile
    [[ $case_name != drag-follow ]] || property=drag-follow
    [[ $case_name != drag-a11y ]] || property=drag-a11y
    [[ $case_name != drag-multi ]] || property=drag-multi
    [[ $case_name != select-all ]] || property=select-all
    [[ $case_name != bar-profiles ]] || property=bar-profiles
    [[ $case_name != bar-sign-out && $case_name != bar-delete ]] || property=bar-actions
    [[ $case_name != resize ]] || property=resize
    [[ $case_name != resize-px ]] || property=resize-px
    [[ $case_name != drag-first ]] || property=drag-multi
    [[ $case_name != bar-fit ]] || property='bar-fit reduced'
    [[ $case_name != bar-dividers ]] || property=bar-dividers
    [[ $case_name != bar-focus ]] || property=bar-focus
    [[ $case_name != contrast-* ]] || property='axe [a-z]*/bar'
    [[ $case_name != export-* ]] || property=export
    [[ $case_name != settings-export ]] || property=settings
    [[ $case_name != edit-item ]] || property=profile-menu
    [[ $case_name != row-gap ]] || property=row-gap
    [[ $case_name != hover-row && $case_name != hover-lighter && $case_name != hover-shows ]] || property=hover-row
    [[ $case_name != hover-active ]] || property=hover-active
    [[ $case_name != action-hit ]] || property='hit-area [a-z]*/sidebar/Actions for work'
    [[ $case_name != hide ]] || property=hide
    [[ $case_name != duplicate ]] || property=duplicate
    [[ $case_name != icon-field && $case_name != icon-stays-open ]] || property=icon-control
    [[ $case_name != settings ]] || property=settings
    [[ $case_name != listen-* ]] || property=settings-listen
    [[ $case_name != listen-pending && $case_name != listen-admin ]] || property=settings-pending
    [[ $case_name != pending-box ]] || property=pending-box
    [[ $case_name != focus-return ]] || property=focus-return
    [[ $case_name != sheet-focus ]] || property='sheet-focus reduced'
    [[ $case_name != autofill ]] || property='autofill autofill-profile'
    [[ $case_name != radio ]] || property=radio
    [[ $case_name != touch-* ]] || property='autofocus reduced'
    [[ $case_name != select-motion ]] || property='select-motion normal'
    [[ $case_name != select-reduced ]] || property='select-motion reduced'
    [[ $case_name != phone-header ]] || property='header reduced'
    [[ $case_name != profile-order ]] || property='autofocus normal'
    [[ $case_name != icon-label ]] || property=profile-fields
    [[ $case_name != nested-interactive ]] || property='axe [a-z]*/picker'
    [[ $case_name != folder-status ]] || property=status
    [[ $case_name != config-* ]] || property=config-error
    [[ $case_name != edit-add ]] || property=edit-gone
    [[ $case_name != api-gone ]] || property=gone
    [[ $case_name != sidebar-expanded ]] || property=header
    [[ $case_name != settings-list ]] || property='axe settings'
    [[ $case_name != sidebar-region && $case_name != actions-header ]] || property='axe [a-z]*/page'
    [[ $case_name != emoji-cold ]] || property=emoji-focus
    [[ $case_name != stdio-source && $case_name != stdio-home ]] || property=source
    [[ $case_name != server-name ]] || property=server-error
    [[ $case_name != address-empty ]] || property=server-empty
    [[ $case_name != type-column ]] || property=type-column
    [[ $case_name != type-sort ]] || property=type-sort
    [[ $case_name != favicon-* ]] || property=favicon
    [[ $case_name != profiles-none ]] || property=profiles-column
    [[ $case_name != profiles-scroll ]] || property=profiles-scroll
    [[ $case_name != profiles-wrap ]] || property=profiles-height
    [[ $case_name != sticky-actions && $case_name != sticky-name && $case_name != sticky-opaque ]] || property='sticky [a-z]*:'
    [[ $case_name != sticky-edges ]] || property=sticky-edges
    [[ $case_name != sticky-focus ]] || property='focus-cover reduced'
    [[ $case_name != status-keyboard ]] || property=status-keyboard
    [[ $case_name != status-stops ]] || property=status-stops
    [[ $case_name != skipped-dot ]] || property=skipped-dot
    [[ $case_name != status-column ]] || property=status-column
    [[ $case_name != reason-tooltip ]] || property='status-held 320'
    [[ $case_name != reason-key ]] || property=status-reason-change
    [[ $case_name != reason-lifetime ]] || property=status-ready
    [[ $case_name != reason-press ]] || property=status-press
    [[ $case_name != reason-escape ]] || property=status-escape
    [[ $case_name != reason-outside ]] || property=status-outside
    [[ $case_name != reason-blur ]] || property=status-blur
    [[ $case_name != signin-reason ]] || property=signin-reason
    [[ $case_name != return-* && $case_name != offered-start ]] || property=signin-return
    [[ $case_name != offered-hidden ]] || property=signin-status
    [[ $case_name != offered-unshown && $case_name != offered-demanded ]] || property=signin-words
    [[ $case_name != grid-fits ]] || property='grid-fits 1280'
    [[ $case_name != bar-cover ]] || property=bar-cover
    [[ $case_name != empty-view ]] || property='empty-view reduced'
    [[ $case_name != focus-reveal && $case_name != focus-room ]] || property='focus-cover reduced'
    [[ $case_name != focus-narrow ]] || property='focus-cover 320'
    [[ $case_name != focus-resize ]] || property=focus-resize
    [[ $case_name != profiles-more* ]] || property=profiles-more
    [[ $case_name != actions-narrow && $case_name != status-word ]] || property='status-word 320'
    [[ $case_name != status-room ]] || property='focus-cover 320'
    [[ $case_name != actions-inside ]] || property='sticky-inside'
    [[ $case_name != stdio-env ]] || property='stdio '
    [[ $case_name != stdio-type && $case_name != server-icon ]] || property=stdio-rows
    [[ $case_name != server-icon-api ]] || property='icon '
    [[ $case_name != stdio-focus && $case_name != stdio-twice ]] || property=stdio-invalid
    [[ $case_name != stdio-name ]] || property=stdio-name
    [[ $case_name != stdio-footer ]] || property=stdio-footer
    [[ $case_name != stdio-reject && $case_name != stdio-red && $case_name != stdio-group ]] || property=stdio-reject
    [[ $case_name != stdio-remove ]] || property=stdio-remove
    [[ $case_name != signin-spec && $case_name != signin-exclusive ]] || property=signin-spec
    [[ $case_name != signin-need-focus && $case_name != signin-need-touch && $case_name != signin-why ]] || property=signin-need
    [[ $case_name != signin-collapsed ]] || property=signin-fields
    [[ $case_name != signin-secret-* ]] || property=signin-secret
    [[ $case_name != signin-refusal-field ]] || property=signin-refusal
    [[ $case_name != signin-contrast ]] || property='axe signin'
    case $case_name in signin-next|signed-out|warning|emoji-focus|emoji-preload|server-error|server-gone|tool-error|server-empty|edit-focus|edit-gone|undo-hover|bar-sign-out-off|bar-steady|signin-undo|undo-keys|sidebar-toggle|delete-focus|status-sort|drag-dim|empty-copy|source|stdio-invalid|stdio-edit|signin-status|signin-words|signin-need|signin-clear|signin-refusal|signin-keyboard|signin-fit)
      property=$case_name ;;
    esac
    if [[ $status != 1 ]] || ! grep -q "FAIL $property" "$scratch/$case_name.log"; then
      cat "$scratch/$case_name.log"
      echo "Doctor expected a $property assertion failure, not an infrastructure failure" >&2
      exit 1
    fi
  fi
done
printf 'PASS doctor: %s cases (fixed is the product) passed as expected (%ss)\n' "${#cases[@]}" "$((SECONDS - start))"
