// Move demo to work from its row menu by keyboard alone, then Duplicate it. The row moves at once,
// before the daemon answers.
// Mutations are recorded and answered 204, so nothing reaches the daemon.
(async () => {
  const sent = []
  const fetch = window.fetch
  // Status reads after a change wait a second, so the change shows before the mocked status undoes it.
  window.fetch = (path, options = {}) => {
    if ((options.method ?? 'GET') === 'GET')
      return sent.length ? new Promise(resolve => setTimeout(resolve, 1000)).then(() => fetch(path, options)) : fetch(path, options)
    sent.push(`${options.method} ${path}${options.body ? ' ' + options.body : ''}`)
    return Promise.resolve(new Response(null, {status: 204}))
  }
  const until = (find, ms = 3000) => new Promise(resolve => {
    const deadline = performance.now() + ms
    const poll = () => {
      const found = find()
      if (found || performance.now() > deadline) resolve(found || null)
      else requestAnimationFrame(poll)
    }
    poll()
  })
  const settle = async () => {
    await new Promise(requestAnimationFrame)
    await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {})))
  }
  const key = (el, key) => el.dispatchEvent(new KeyboardEvent('keydown', {key, bubbles: true, cancelable: true}))
  // The group header above a row.
  const groupOf = name => {
    let row = document.querySelector(`[aria-label="Actions for ${name}"]`)?.closest('tr')
    while (row && !row.dataset.group) row = row.previousElementSibling
    return row?.dataset.group ?? ''
  }
  const openMenu = async name => {
    const trigger = await until(() => document.querySelector(`[aria-label="Actions for ${name}"]`))
    trigger.focus()
    key(trigger, 'Enter')
    const menu = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
    await settle()
    return menu
  }
  try {
    const before = groupOf('demo')
    const menu = await openMenu('demo')
    const sub = menu.querySelector('[data-slot="dropdown-menu-sub-trigger"]')
    sub.focus()
    key(sub, 'ArrowRight')
    const moveMenu = await until(() => document.querySelector('[data-slot="dropdown-menu-sub-content"][data-state="open"]'))
    await settle()
    const work = [...moveMenu.querySelectorAll('[role="menuitemradio"]')].find(el => el.textContent.trim() === 'work')
    work.focus()
    key(work, 'Enter')
    const moved = await until(() => groupOf('demo') === 'work' && 'work')
    const toast = Boolean(await until(() => [...document.querySelectorAll('[data-sonner-toast]')].find(el => el.textContent.includes('Moved demo to work'))))
    const afterMove = [...sent]
    await until(() => !document.querySelector('[data-slot="dropdown-menu-content"]'))
    await until(() => groupOf('demo') === before, 6000) // the mocked status puts it back
    const again = await openMenu('demo')
    ;[...again.querySelectorAll('[data-slot="dropdown-menu-item"]')].find(el => el.textContent.trim() === 'Duplicate')?.click()
    await until(() => sent.length > afterMove.length)
    return JSON.stringify({before, moved, toast, sent: afterMove, duplicated: sent.slice(afterMove.length)})
  } finally {
    window.fetch = fetch
  }
})()
