(async () => {
  const coarse = matchMedia('(pointer: coarse)').matches
  const reduced = matchMedia('(prefers-reduced-motion: reduce)').matches
  const selector = [
    'button[data-size]:not([role="switch"])',
    '[data-sidebar="menu-action"]',
    'input[data-slot="input"]',
    '[data-slot="input-group"]',
    '[data-slot="segmented-control-item"]',
    '[data-slot="dropdown-menu-sub-trigger"]',
    '[data-slot="dropdown-menu-radio-item"]',
    '[data-slot="dropdown-menu-item"]',
    '[data-slot="dropdown-menu-checkbox-item"]',
    '[data-slot="context-menu-item"]',
  ].join(', ')
  const controls = []
  const overlaps = []
  // What a reader sees: the text without aria-hidden parts such as a profile's icon label.
  const shown = el => { const copy = el.cloneNode(true); copy.querySelectorAll('[aria-hidden]').forEach(n => n.remove()); return copy.textContent.trim() }
  const nameOf = el =>
    el.getAttribute('aria-label') || (el.matches('[role^="menuitem"], [data-sidebar="menu-button"]') && shown(el)) || el.id || el.querySelector('input')?.id || el.textContent.trim()
  const visible = el => el.getClientRects().length > 0 && getComputedStyle(el).visibility !== 'hidden'
  // Text and icons a sighted reader sees: what is left of the box after every clipping ancestor.
  // Screen-reader-only text is clipped away, whatever width its layout gives it.
  const seen = el => {
    if (!visible(el)) return false
    let {left, top, right, bottom} = el.getBoundingClientRect()
    for (let at = el; at; at = at.parentElement) {
      const style = getComputedStyle(at)
      if (style.clip !== 'auto' || style.clipPath !== 'none') return false
      if (style.overflowX === 'visible' && style.overflowY === 'visible') continue
      const box = at.getBoundingClientRect()
      left = Math.max(left, box.left); top = Math.max(top, box.top)
      right = Math.min(right, box.right); bottom = Math.min(bottom, box.bottom)
    }
    return right - left > 1 && bottom - top > 1
  }
  // The part of a box its scrolling and clipping ancestors show: none when they hide it all.
  const shownRect = el => {
    let {left, top, right, bottom} = el.getBoundingClientRect()
    for (let at = el.parentElement; at; at = at.parentElement) {
      const style = getComputedStyle(at)
      if (style.overflowX === 'visible' && style.overflowY === 'visible') continue
      const box = at.getBoundingClientRect()
      left = Math.max(left, box.left); top = Math.max(top, box.top)
      right = Math.min(right, box.right); bottom = Math.min(bottom, box.bottom)
    }
    return {left, top, right, bottom}
  }
  const visibleText = el => {
    const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
    let text = ''
    while (walker.nextNode()) if (seen(walker.currentNode.parentElement)) text += walker.currentNode.textContent
    return text.trim()
  }
  // Where focus is: a dialog itself, a field by its id or slot, or a control by its name.
  const focused = () => {
    const el = document.activeElement
    if (el.matches('[role="dialog"]')) return 'dialog'
    if (el.matches('input')) return el.id
    return el.getAttribute('aria-label') || (el === document.body ? 'body' : el.textContent.trim())
  }
  const settle = async el => {
    await new Promise(requestAnimationFrame)
    await Promise.all(el.getAnimations({subtree: true}).map(a => a.finished.catch(() => {})))
  }
  // Motion drives row moves and exits from JavaScript, so wait for every row to rest.
  const rowsAtRest = async () => {
    const resting = tr => ['', '1'].includes(tr.style.opacity) && ['', 'none'].includes(tr.style.transform)
    for (let frame = 0; frame < 240; frame++) {
      await new Promise(requestAnimationFrame)
      if ([...document.querySelectorAll('tbody tr')].every(resting)) return
    }
  }
  // Until stopped, the last time a row visibly moved: fading, or a pixel or more from its place.
  const watchRows = () => {
    const started = performance.now()
    const moving = tr => {
      const style = getComputedStyle(tr)
      const {e, f} = new DOMMatrix(style.transform)
      return style.opacity !== '1' || Math.hypot(e, f) >= 1
    }
    let last = started
    let watching = true
    ;(async () => {
      while (watching) {
        await new Promise(requestAnimationFrame)
        if ([...document.querySelectorAll('tbody tr')].some(moving)) last = performance.now()
      }
    })()
    return () => { watching = false; return Math.round(last - started) }
  }
  const until = find => new Promise(resolve => {
    const hit = find()
    if (hit) return resolve(hit)
    const observer = new MutationObserver(() => {
      const el = find()
      if (el) { observer.disconnect(); resolve(el) }
    })
    observer.observe(document.body, {subtree: true, attributes: true, childList: true})
  })
  const gone = find => until(() => (find() ? null : true))
  const measure = (root, surface) => {
    const elements = [...root.querySelectorAll(selector)]
      .filter(el => visible(el) && !(el.matches('input') && el.closest('[data-slot="input-group"]')))
      .map(el => {
        const rect = el.getBoundingClientRect()
        const name = nameOf(el)
        const transition = el.tagName === 'BUTTON' ? getComputedStyle(el).transitionProperty : null
        controls.push({surface, name, width: rect.width, height: rect.height, transition})
        // Targets overlap only where they show: a field scrolled under a dialog's footer lies under nothing.
        return {el, name, rect: shownRect(el)}
      })
    // Status badges are not targets, but no target may cover one.
    const badges = [...root.querySelectorAll('[data-status]')].filter(visible)
      .map(el => ({name: `status ${el.dataset.status} ${el.closest('[data-row]')?.dataset.row ?? ''}`, rect: shownRect(el)}))
    const pairs = [...elements.flatMap((a, i) => elements.slice(i + 1).map(b => [a, b])),
      ...badges.flatMap(a => elements.map(b => [a, b]))]
    // A row's ⋯ sits on its row, as one item: the row is the part the ⋯ leaves.
    const action = el => el.matches('[data-sidebar="menu-button"]') && el.closest('[data-sidebar="menu-item"]')?.querySelector('[data-sidebar="menu-action"]')
    for (const [a, b] of pairs) {
      if (a.el && (action(a.el) === b.el || action(b.el) === a.el)) continue
      if (Math.min(a.rect.right, b.rect.right) > Math.max(a.rect.left, b.rect.left) &&
          Math.min(a.rect.bottom, b.rect.bottom) > Math.max(a.rect.top, b.rect.top)) {
        overlaps.push([a.name, b.name])
      }
    }
    for (const [i, {el}] of elements.entries()) {
      el.scrollIntoView({block: 'nearest', inline: 'nearest'})
      const {top, bottom, left} = el.getBoundingClientRect()
      const right = action(el) ? action(el).getBoundingClientRect().left : el.getBoundingClientRect().right
      const x = (left + right) / 2
      const y = (top + bottom) / 2
      controls[controls.length - elements.length + i].hits = [[left + 1, y], [right - 1, y], [x, top + 1], [x, bottom - 1]]
        .every(([px, py]) => el.contains(document.elementFromPoint(px, py)))
    }
  }
  const press = (el, key) => el.dispatchEvent(new KeyboardEvent('keydown', {key, bubbles: true, cancelable: true}))
  const type = (el, value) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, value)
    el.dispatchEvent(new Event('input', {bubbles: true}))
  }
  const openMenu = async trigger => {
    trigger.focus()
    press(trigger, 'Enter')
    const menu = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
    await settle(menu)
    return menu
  }
  // Radix hands focus back to the trigger a task after the menu unmounts; wait for it,
  // or that late focus dismisses the next popover as a focus outside.
  const focusReturned = trigger => document.activeElement === trigger ? null : Promise.race([
    new Promise(resolve => trigger.addEventListener('focus', resolve, {once: true})),
    new Promise(resolve => setTimeout(resolve, 2000)),
  ])
  const closeMenu = async menu => {
    const trigger = document.querySelector(`[aria-controls="${menu.id}"]`)
    press(menu, 'Escape')
    await gone(() => document.querySelector('[data-slot="dropdown-menu-content"]'))
    await focusReturned(trigger)
  }

  // The sidebar: a sheet on a phone, a panel the trigger hides on a desktop.
  const trigger = document.querySelector('[data-sidebar="trigger"]')
  const phone = !document.querySelector('[data-slot="resizable-panel-group"]')
  const openSidebar = async () => {
    if (!phone || document.querySelector('[data-mobile="true"]')) return
    trigger.click()
    await until(() => document.querySelector('[data-mobile="true"] [data-profile]'))
    await settle(document.querySelector('[data-mobile="true"]'))
  }
  const closeSidebar = async () => {
    if (!phone || !document.querySelector('[data-mobile="true"]')) return
    press(document.querySelector('[data-mobile="true"]'), 'Escape')
    await gone(() => document.querySelector('[data-mobile="true"]'))
  }
  const sidebarItem = label => document.querySelector(`[data-profile="${label}"] [data-sidebar="menu-button"]`) ??
    [...document.querySelectorAll('[data-sidebar="menu-button"]')].find(b => shown(b).startsWith(label))
  const title = () => document.querySelector('[data-title]').textContent.trim()
  const rows = () => [...document.querySelectorAll('tbody [data-row]')].map(tr => tr.querySelector('.font-name').textContent.trim())
  // Rows rest how long after the choice; the sheet's own slide is not counted.
  const selectMs = []
  const choose = async label => {
    await openSidebar()
    const item = sidebarItem(label)
    if (!item) {
      await closeSidebar()
      return null
    }
    const stop = watchRows()
    item.click()
    await until(() => title() === label)
    await gone(() => document.querySelector('[data-mobile="true"]'))
    await rowsAtRest()
    selectMs.push(stop())
    return rows()
  }

  // The page never scrolls sideways; the table may, keeping each row's name and actions in view (check-sticky.js).
  const table = document.querySelector('[data-slot="table-container"]')
  const overflow = {
    page: document.scrollingElement.scrollWidth - innerWidth,
    table: table.scrollWidth - table.clientWidth,
  }
  measure(document, 'page')
  const header = Object.fromEntries([...document.querySelectorAll('header button')].filter(visible).map(b =>
    [nameOf(b), {text: visibleText(b), icons: [...b.querySelectorAll('svg')].filter(seen).length, expanded: b.getAttribute('aria-expanded'), fill: getComputedStyle(b).backgroundColor}]))
  // Dragging a row adds no tab stop and no role: a row is still a row.
  const rowStops = [...document.querySelectorAll('tbody tr')].filter(tr => tr.hasAttribute('tabindex') || tr.hasAttribute('role')).length
  const statuses = [...document.querySelectorAll('[data-status]')].filter(visible)
    .map(el => `${shown(el)} | ${el.getAttribute('aria-description') ?? ''}`)

  await openSidebar()
  measure(document.querySelector('[data-mobile="true"]') ?? document.querySelector('[data-slot="sidebar"]'), 'sidebar')
  const sidebar = [...document.querySelectorAll('[data-sidebar="menu-button"]')].filter(visible).map(shown)
  await closeSidebar()
  // Closing the sheet, by Escape or by a choice, hands focus back to its trigger.
  const sheetFocus = []
  for (const close of phone ? ['Escape', 'choice'] : []) {
    trigger.focus()
    await openSidebar()
    if (close === 'Escape') press(document.querySelector('[data-mobile="true"]'), 'Escape')
    else sidebarItem('All servers').click()
    await gone(() => document.querySelector('[data-mobile="true"]'))
    await focusReturned(trigger)
    sheetFocus.push(document.activeElement === trigger ? close : focused())
  }
  // What each sidebar item lists, and how long the rows take to rest after a choice.
  const listed = {all: rows()}
  for (const [label, key] of [['work', 'work'], ['No profile', 'none'], ['research', 'research'], ['All servers', 'all']]) listed[key] = await choose(label)

  // Row menu of the signed-in row, with its Profiles submenu open.
  const menu = await openMenu(document.querySelector('[aria-label="Actions for relay"]'))
  measure(menu, 'menu')
  const rowItems = [...menu.querySelectorAll('[role="menuitem"]')].filter(visible).map(nameOf)
  const sub = menu.querySelector('[data-slot="dropdown-menu-sub-trigger"]')
  sub.focus()
  press(sub, 'ArrowRight')
  const tagMenu = await until(() => document.querySelector('[data-slot="dropdown-menu-sub-content"][data-state="open"]'))
  await settle(tagMenu)
  measure(tagMenu, 'tags')
  const tagItems = [...tagMenu.querySelectorAll('[role="menuitemcheckbox"]')].map(el => `${shown(el)}${el.getAttribute('aria-checked') === 'true' ? ' ✓' : ''}`)
  press(tagMenu, 'Escape')
  await gone(() => document.querySelector('[data-slot="dropdown-menu-content"]'))
  await focusReturned(document.querySelector('[aria-label="Actions for relay"]'))

  // A profile's menu, from its ⋯ and from a right-click.
  await openSidebar()
  const profileTrigger = document.querySelector('[aria-label="Actions for work"]')
  const profileMenu = await openMenu(profileTrigger)
  measure(profileMenu, 'profile-menu')
  const profileItems = [...profileMenu.querySelectorAll('[data-slot="dropdown-menu-item"]')].map(nameOf)
  await closeMenu(profileMenu)
  const work = sidebarItem('work').getBoundingClientRect()
  sidebarItem('work').dispatchEvent(new MouseEvent('contextmenu', {bubbles: true, cancelable: true, clientX: work.left + 20, clientY: work.top + 10, button: 2}))
  const context = await until(() => document.querySelector('[data-slot="context-menu-content"][data-state="open"]'))
  await settle(context)
  measure(context, 'context-menu')
  const contextItems = [...context.querySelectorAll('[data-slot="context-menu-item"]')].map(nameOf)
  press(context, 'Escape')
  await gone(() => document.querySelector('[data-slot="context-menu-content"]'))
  // Edit… from the ⋯ menu: closing the dialog hands focus back to the menu's trigger.
  const renameMenu = await openMenu(profileTrigger)
  const edit = [...renameMenu.querySelectorAll('[data-slot="dropdown-menu-item"]')].find(el => nameOf(el) === 'Edit…')
  let renameReturned = null
  if (edit) {
    edit.click()
    const rename = await until(() => document.querySelector('[data-slot="dialog-content"][data-state="open"]'))
    await settle(rename)
    rename.querySelector('[data-slot="dialog-close"]').click()
    await gone(() => document.querySelector('[data-slot="dialog-content"]'))
    await focusReturned(profileTrigger)
    renameReturned = focused()
  } else await closeMenu(renameMenu)
  await closeSidebar()

  // A single choice is a radio group: an arrow key selects the option it moves to, however quick the press.
  const arrow = (el, key) => {
    el.focus()
    press(el, key)
    el.dispatchEvent(new KeyboardEvent('keyup', {key, bubbles: true}))
  }

  // Add server while research is chosen, with its entry and exit animation parameters.
  const onAnimation = state => new Promise(resolve => {
    const observer = new MutationObserver(() => {
      const dialog = document.querySelector(`[data-slot="dialog-content"][data-state="${state}"]`)
      if (!dialog) return
      observer.disconnect()
      const style = getComputedStyle(dialog)
      const prefix = state === 'open' ? '--tw-enter-' : '--tw-exit-'
      const scale = style.getPropertyValue(prefix + 'scale').trim()
      const translation = ['translate-x', 'translate-y'].map(prop => style.getPropertyValue(prefix + prop).trim())
      resolve({dialog, scale, translation, animations: dialog.getAnimations()})
    })
    observer.observe(document.body, {subtree: true, attributes: true, childList: true})
  })
  await choose('research')
  const opening = onAnimation('open')
  const add = document.querySelector('header [aria-label="Add server"]')
  add.focus()
  add.click()
  const open = await opening
  await Promise.all(open.animations.map(animation => animation.finished))
  measure(open.dialog, 'dialog')
  const openFocus = focused()
  const remote = [...open.dialog.querySelectorAll('[role="radio"]')].find(el => el.textContent.trim() === 'HTTP')
  arrow(remote, 'ArrowRight')
  const arrowKind = await Promise.race([
    until(() => open.dialog.querySelector('label[for="address"]').textContent === 'Command'),
    new Promise(resolve => setTimeout(() => resolve(false), 2000)),
  ])
  remote.click()

  // Profiles: the dialog opens on the chosen one; ticking another adds it.
  const chosen = () => [...open.dialog.querySelectorAll('[data-picker="profile"] [data-chip]')].map(shown).join(' ') || shown(open.dialog.querySelector('[data-picker="profile"]'))
  const preselected = chosen()
  const select = await openMenu(open.dialog.querySelector('[data-picker="profile"]'))
  measure(select, 'picker')
  ;[...select.querySelectorAll('[role="menuitemcheckbox"]')].find(el => shown(el).endsWith('work')).click()
  await new Promise(requestAnimationFrame)
  const stays = Boolean(document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
  press(select, 'Escape')
  await gone(() => document.querySelector('[data-slot="dropdown-menu-content"]'))
  const picked = chosen()

  // Adding a taken name is refused by the daemon, whose words stay in the form with an Edit action.
  type(open.dialog.querySelector('#name'), 'relay')
  type(open.dialog.querySelector('#address'), 'https://example.com/relay')
  open.dialog.querySelector('button[type="submit"]').click()
  const exists = await Promise.race([
    until(() => open.dialog.querySelector('[data-error="exists"]')),
    new Promise(resolve => setTimeout(() => resolve(null), 2000)),
  ])
  // The save ends, and its button comes back, once the status has been read again.
  await until(() => !open.dialog.querySelector('button[type="submit"]').disabled)
  measure(open.dialog, 'exists')

  // Edit relay from the taken-name stop.
  const editButton = exists && [...exists.querySelectorAll('button')].find(b => b.textContent.trim() === 'Edit')
  editButton?.click()
  const address = editButton && await until(() =>
    open.dialog.querySelector('h2')?.textContent === 'Edit relay' && open.dialog.querySelector('#address'))
  const editFocus = address && focused()
  const editProfiles = address && chosen()
  if (address) type(address, 'https://other.example/mcp')
  await new Promise(requestAnimationFrame)
  measure(open.dialog, 'edit')
  // A save that went through has closed the dialog already.
  const closing = open.dialog.isConnected ? onAnimation('closed') : Promise.resolve(open)
  open.dialog.querySelector('[data-slot="dialog-close"]')?.click()
  const close = await closing
  await gone(() => document.querySelector('[data-slot="dialog-content"]'))
  await focusReturned(add)
  const returned = [focused()]

  // New profile from the sidebar: the first field is the one its label names; an empty name says so.
  await openSidebar()
  const newProfile = document.querySelector('[aria-label="New profile"]')
  newProfile.focus()
  newProfile.click()
  const profileDialog = await until(() => document.querySelector('[data-slot="dialog-content"][data-state="open"]'))
  await settle(profileDialog)
  measure(profileDialog, 'profile')
  const profileFocus = focused()
  const iconLabel = visibleText(profileDialog.querySelector('label[for="profile-icon"]') ?? document.createElement('i'))
  // One control sets the icon: the tile that opens the picker.
  const iconControls = [...profileDialog.querySelectorAll('input, button')].filter(el =>
    el.id === 'profile-icon' || /emoji|icon/i.test(el.getAttribute('aria-label') ?? '') || /🙂/.test(el.placeholder ?? '')).length
  window.__mcp.fail = {text: 'a new profile needs a name', field: 'name'}
  profileDialog.querySelector('button[type="submit"]').click()
  const emptyName = await Promise.race([
    until(() => profileDialog.querySelector('[role="alert"]')).then(el => `${el.dataset.error}: ${el.textContent}`),
    new Promise(resolve => setTimeout(() => resolve(null), 2000)),
  ])
  window.__mcp.fail = null
  profileDialog.querySelector('[data-slot="dialog-close"]').click()
  await gone(() => document.querySelector('[data-slot="dialog-content"]'))
  if (!phone) await focusReturned(newProfile)
  returned.push(phone ? 'New profile' : focused())
  await closeSidebar()

  // Settings, from the bottom of the sidebar.
  await openSidebar()
  ;[...document.querySelectorAll('[data-sidebar="menu-button"]')].find(b => shown(b) === 'Settings').click()
  const settings = await until(() => document.querySelector('[data-slot="dialog-content"][data-state="open"]'))
  await settle(settings)
  await gone(() => document.querySelector('[data-mobile="true"]'))
  measure(settings, 'settings')
  const settingsText = [...settings.querySelectorAll('dd')].map(el => el.textContent.trim())
  // Listen: a refusal shows the daemon's reason; a save says a restart applies it.
  const listenField = settings.querySelector('#settings-listen')
  const listenShown = listenField.value
  const listenNote = async () => {
    const before = window.__mcp.sent.length
    settings.querySelector('#settings-listen').form.requestSubmit()
    await until(() => window.__mcp.sent.length > before && !settings.querySelector('button[type="submit"]').disabled)
    await new Promise(requestAnimationFrame)
    const note = settings.querySelector('[data-note]')
    return note && `${note.dataset.note}: ${note.textContent.trim()}`
  }
  type(listenField, 'example.com:7777')
  window.__mcp.fail = 'listen must be localhost or an IP address, with port 1-65535'
  const listenRefused = await listenNote()
  window.__mcp.fail = null
  // Saved on every network: the status reads it back, as the daemon on 0.0.0.0 would answer.
  const port = location.port
  window.__mcp.edit = status => ({...status, listen: `0.0.0.0:${port}`, admin: `http://127.0.0.1:${port}/v1/admin/mcp`})
  type(listenField, ' 0.0.0.0:7777 ')
  const listenSaved = await listenNote()
  const listenSent = window.__mcp.sent.filter(line => line.startsWith('set_settings ')).splice(-2)
  settings.querySelector('[data-slot="dialog-close"]').click()
  await gone(() => document.querySelector('[data-slot="dialog-content"]'))
  // Reopened, the field holds the saved address and still says a restart applies it.
  await openSidebar()
  ;[...document.querySelectorAll('[data-sidebar="menu-button"]')].find(b => shown(b) === 'Settings').click()
  const reopened = await until(() => document.querySelector('[data-slot="dialog-content"][data-state="open"]'))
  await settle(reopened)
  const note = reopened.querySelector('[data-note]')
  const listenReopened = [reopened.querySelector('#settings-listen').value, note && `${note.dataset.note}: ${note.textContent.trim()}`,
    [...reopened.querySelectorAll('dd')].at(-1).textContent.trim()]
  window.__mcp.edit = status => status
  reopened.querySelector('[data-slot="dialog-close"]').click()
  await gone(() => document.querySelector('[data-slot="dialog-content"]'))

  return {coarse, reduced, phone, controls, overlaps, overflow, exists: Boolean(exists), profileItems, contextItems, rowItems, tagItems,
    sidebar, listed, rowStops, statuses, preselected, picked, stays, editProfiles, arrowKind, header, selectMs, settingsText, listenShown, listenRefused, listenSaved, listenSent, listenReopened, sheetFocus,
    openFocus, editFocus, profileFocus, renameReturned, iconLabel, iconControls, emptyName, returned,
    scale: [open.scale, close.scale], motionTranslation: [...open.translation, ...close.translation]}
})()
