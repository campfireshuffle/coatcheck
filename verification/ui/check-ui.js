(async () => {
  const coarse = matchMedia('(pointer: coarse)').matches
  const reduced = matchMedia('(prefers-reduced-motion: reduce)').matches
  const selector = [
    'button[data-size]',
    'input[data-slot="input"]',
    '[data-slot="input-group"]',
    '[data-slot="segmented-control-item"]',
    '[data-slot="dropdown-menu-sub-trigger"]',
    '[data-slot="dropdown-menu-radio-item"]',
    '[data-slot="dropdown-menu-item"]',
  ].join(', ')
  const controls = []
  const overlaps = []
  // What a reader sees: the text without aria-hidden parts such as a profile's icon label.
  const shown = el => { const copy = el.cloneNode(true); copy.querySelectorAll('[aria-hidden]').forEach(n => n.remove()); return copy.textContent.trim() }
  const nameOf = el =>
    el.getAttribute('aria-label') || (el.matches('[role^="menuitem"]') && shown(el)) || el.id || el.querySelector('input')?.id || el.textContent.trim()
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
        return {el, name, rect}
      })
    // Status badges are not targets, but no target may cover one.
    const badges = [...root.querySelectorAll('[data-status]')].filter(visible)
      .map(el => ({name: `status ${el.dataset.status} ${el.closest('[data-row]')?.dataset.row ?? ''}`, rect: el.getBoundingClientRect()}))
    const pairs = [...elements.flatMap((a, i) => elements.slice(i + 1).map(b => [a, b])),
      ...badges.flatMap(a => elements.map(b => [a, b]))]
    for (const [a, b] of pairs) {
      if (Math.min(a.rect.right, b.rect.right) > Math.max(a.rect.left, b.rect.left) &&
          Math.min(a.rect.bottom, b.rect.bottom) > Math.max(a.rect.top, b.rect.top)) {
        overlaps.push([a.name, b.name])
      }
    }
    for (const [i, {el}] of elements.entries()) {
      el.scrollIntoView({block: 'nearest', inline: 'nearest'})
      const {top, right, bottom, left} = el.getBoundingClientRect()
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

  // Page: nothing may need sideways scrolling, so row actions stay reachable at 390px.
  const table = document.querySelector('[data-slot="table-container"]')
  const overflow = {
    page: document.scrollingElement.scrollWidth - innerWidth,
    table: table.scrollWidth - table.clientWidth,
  }
  measure(document, 'page')
  const header = Object.fromEntries([...document.querySelectorAll('header button')].map(b =>
    [nameOf(b), {text: visibleText(b), icons: [...b.querySelectorAll('svg')].filter(seen).length}]))
  const profileGroups = [...document.querySelectorAll('[data-group]')].map(el => el.dataset.group)
  // Dragging a row adds no tab stop and no role: a row is still a row.
  const rowStops = [...document.querySelectorAll('tbody tr')].filter(tr => tr.hasAttribute('tabindex') || tr.hasAttribute('role')).length
  const statuses = [...document.querySelectorAll('[data-status]')].filter(visible)
    .map(el => `${shown(el)} | ${el.getAttribute('aria-description') ?? ''}`)

  // Group menu, at the table header's right edge: None drops the group headers, Profile brings them back.
  const groupTrigger = () => document.querySelector('thead [aria-label^="Group by"]')
  // How long each regroup takes, from the choice until every row rests.
  const regroupMs = []
  const regroup = async name => {
    const menu = await openMenu(groupTrigger())
    const item = [...menu.querySelectorAll('[role="menuitemradio"]')].find(el => el.textContent.trim() === name)
    const stop = watchRows()
    item.click()
    await gone(() => document.querySelector('[data-slot="dropdown-menu-content"]'))
    await focusReturned(groupTrigger())
    await rowsAtRest()
    regroupMs.push(stop())
  }
  const groupMenu = await openMenu(groupTrigger())
  measure(groupMenu, 'group-menu')
  await closeMenu(groupMenu)
  await regroup('None')
  const ungrouped = [...document.querySelectorAll('[data-group]')].map(el => el.dataset.group)
  measure(document, 'ungrouped')
  await regroup('Profile')

  // The table menu holds New profile.
  const tableMenu = await openMenu(document.querySelector('thead [aria-label="More"]'))
  measure(tableMenu, 'table-menu')
  await closeMenu(tableMenu)

  // Row menu of the signed-in row, with its Move to submenu open.
  const menu = await openMenu(document.querySelector('[aria-label="Actions for relay"]'))
  measure(menu, 'menu')
  const rowItems = [...menu.querySelectorAll('[role="menuitem"]')].map(nameOf)
  const sub = menu.querySelector('[data-slot="dropdown-menu-sub-trigger"]')
  sub.focus()
  press(sub, 'ArrowRight')
  const moveMenu = await until(() => document.querySelector('[data-slot="dropdown-menu-sub-content"][data-state="open"]'))
  await settle(moveMenu)
  measure(moveMenu, 'move-menu')
  const moveItems = [...moveMenu.querySelectorAll('[role="menuitemradio"]')].map(el => `${shown(el)}${el.getAttribute('aria-checked') === 'true' ? ' ✓' : ''}`)
  press(moveMenu, 'Escape')
  await gone(() => document.querySelector('[data-slot="dropdown-menu-content"]'))
  await focusReturned(document.querySelector('[aria-label="Actions for relay"]'))

  // Profile group header menu.
  const headerMenu = await openMenu(document.querySelector('[aria-label="Actions for work"]'))
  measure(headerMenu, 'header-menu')
  const headerItems = [...headerMenu.querySelectorAll('[data-slot="dropdown-menu-item"]')].map(nameOf)
  await closeMenu(headerMenu)

  // A single choice is a radio group: an arrow key selects the option it moves to, however quick the press.
  const arrow = (el, key) => {
    el.focus()
    press(el, key)
    el.dispatchEvent(new KeyboardEvent('keyup', {key, bubbles: true}))
  }

  // Add server from the empty research group, with its entry and exit animation parameters.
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
  const opening = onAnimation('open')
  const addToResearch = document.querySelector('[aria-label="Add server to research"]')
  addToResearch.focus()
  addToResearch.click()
  const open = await opening
  await Promise.all(open.animations.map(animation => animation.finished))
  measure(open.dialog, 'dialog')
  const openFocus = focused()
  const remote = [...open.dialog.querySelectorAll('[role="radio"]')].find(el => el.textContent.trim() === 'Remote')
  arrow(remote, 'ArrowRight')
  const arrowKind = await Promise.race([
    until(() => open.dialog.querySelector('label[for="address"]').textContent === 'Skills folder'),
    new Promise(resolve => setTimeout(() => resolve(false), 2000)),
  ])
  remote.click()

  // One profile: it opens on the group it came from; picking another replaces it.
  const chosen = () => shown(open.dialog.querySelector('[data-picker="profile"]'))
  const preselected = chosen()
  const select = await openMenu(open.dialog.querySelector('[data-picker="profile"]'))
  measure(select, 'picker')
  const options = [...select.querySelectorAll('[role="menuitemradio"]')]
  options.find(el => shown(el).endsWith('work')).click()
  await gone(() => document.querySelector('[data-slot="dropdown-menu-content"]'))
  await new Promise(requestAnimationFrame)
  const picked = chosen()

  // Adding a taken name must stop in the form with an Edit action, before any request.
  type(open.dialog.querySelector('#name'), 'relay')
  type(open.dialog.querySelector('#address'), 'https://example.com/relay')
  open.dialog.querySelector('button[type="submit"]').click()
  const exists = await Promise.race([
    until(() => open.dialog.querySelector('[data-error="exists"]')),
    new Promise(resolve => setTimeout(() => resolve(null), 2000)),
  ])
  measure(open.dialog, 'exists')

  // Edit, then a new origin: the warning must show before Save is pressed.
  const editButton = exists && [...exists.querySelectorAll('button')].find(b => b.textContent.trim() === 'Edit')
  editButton?.click()
  const address = editButton && await until(() =>
    open.dialog.querySelector('h2')?.textContent === 'Edit relay' && open.dialog.querySelector('#address'))
  const editFocus = address && focused()
  if (address) type(address, 'https://other.example/mcp')
  await new Promise(requestAnimationFrame)
  const originWarning = Boolean(open.dialog.querySelector('[data-warning="origin"]'))
  measure(open.dialog, 'edit')
  const closing = onAnimation('closed')
  open.dialog.querySelector('[data-slot="dialog-close"]').click()
  const close = await closing
  await gone(() => document.querySelector('[data-slot="dialog-content"]'))
  await focusReturned(addToResearch)
  const returned = [focused()]

  // Profile dialog from the table menu: the first field is the one its label names; an empty name says so.
  const more = document.querySelector('thead [aria-label="More"]')
  const newProfileMenu = await openMenu(more)
  ;[...newProfileMenu.querySelectorAll('[data-slot="dropdown-menu-item"]')].find(el => nameOf(el) === 'New profile').click()
  const profileDialog = await until(() => document.querySelector('[data-slot="dialog-content"][data-state="open"]'))
  await settle(profileDialog)
  await gone(() => document.querySelector('[data-slot="dropdown-menu-content"]'))
  measure(profileDialog, 'profile')
  const profileFocus = focused()
  const iconLabel = visibleText(profileDialog.querySelector('label[for="profile-icon"]') ?? document.createElement('i'))
  // One control sets the icon: the tile that opens the picker.
  const iconControls = [...profileDialog.querySelectorAll('input, button')].filter(el =>
    el.id === 'profile-icon' || /emoji|icon/i.test(el.getAttribute('aria-label') ?? '') || /🙂/.test(el.placeholder ?? '')).length
  profileDialog.querySelector('button[type="submit"]').click()
  const emptyName = await Promise.race([
    until(() => profileDialog.querySelector('[role="alert"]')).then(el => `${el.dataset.error}: ${el.textContent}`),
    new Promise(resolve => setTimeout(() => resolve(null), 2000)),
  ])
  profileDialog.querySelector('[data-slot="dialog-close"]').click()
  await gone(() => document.querySelector('[data-slot="dialog-content"]'))
  await focusReturned(more)
  returned.push(focused())

  return {coarse, reduced, controls, overlaps, overflow, exists: Boolean(exists), originWarning, headerItems, rowItems, moveItems,
    profileGroups, rowStops, ungrouped, statuses, preselected, picked, arrowKind, header, regroupMs,
    openFocus, editFocus, profileFocus, iconLabel, iconControls, emptyName, returned,
    scale: [open.scale, close.scale], motionTranslation: [...open.translation, ...close.translation]}
})()
