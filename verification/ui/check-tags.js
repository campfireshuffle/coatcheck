// Tag demo with research from its row menu by keyboard alone, then Duplicate it. The sidebar
// count changes at once, before the daemon answers. Last, tick research and work in one go: both land.
// Tool calls are recorded and answered by the page, so nothing reaches the daemon.
(async () => {
  const sent = window.__mcp.sent = []
  // Status reads after a change wait a second, so the change shows before the mocked status undoes it.
  window.__mcp.statusDelay = () => sent.length ? 1000 : 0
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
  const count = name => document.querySelector(`[data-profile="${name}"] [data-sidebar="menu-button"] span:last-child`)?.textContent
  const openMenu = async name => {
    const trigger = await until(() => document.querySelector(`[aria-label="Actions for ${name}"]`))
    trigger.focus()
    key(trigger, 'Enter')
    const menu = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
    await settle()
    return menu
  }
  try {
    const before = count('research')
    const menu = await openMenu('demo')
    const sub = menu.querySelector('[data-slot="dropdown-menu-sub-trigger"]')
    sub.focus()
    key(sub, 'ArrowRight')
    const tags = await until(() => document.querySelector('[data-slot="dropdown-menu-sub-content"][data-state="open"]'))
    await settle()
    const research = [...tags.querySelectorAll('[role="menuitemcheckbox"]')].find(el => el.textContent.trim().endsWith('research'))
    research.focus()
    key(research, 'Enter')
    const after = await until(() => count('research') === '1' && '1')
    const toast = Boolean(await until(() => [...document.querySelectorAll('[data-sonner-toast]')].find(el => el.textContent.includes('Added demo to research'))))
    // The submenu stays open, now with research ticked.
    const checked = await until(() => [...document.querySelectorAll('[data-slot="dropdown-menu-sub-content"] [role="menuitemcheckbox"]')]
      .find(el => el.textContent.trim().endsWith('research'))?.getAttribute('aria-checked'))
    const afterTag = [...sent]
    key(document.activeElement, 'Escape')
    await until(() => !document.querySelector('[data-slot="dropdown-menu-content"]'))
    await until(() => count('research') === before, 6000) // the mocked status puts it back
    const again = await openMenu('demo')
    ;[...again.querySelectorAll('[data-slot="dropdown-menu-item"]')].find(el => el.textContent.trim() === 'Duplicate')?.click()
    await until(() => sent.length > afterTag.length)
    const afterDuplicate = [...sent]
    await until(() => !document.querySelector('[data-slot="dropdown-menu-content"]'))
    const last = await openMenu('demo')
    const lastSub = last.querySelector('[data-slot="dropdown-menu-sub-trigger"]')
    lastSub.focus()
    key(lastSub, 'ArrowRight')
    const quick = await until(() => document.querySelector('[data-slot="dropdown-menu-sub-content"][data-state="open"]'))
    await settle()
    for (const name of ['research', 'work']) [...quick.querySelectorAll('[role="menuitemcheckbox"]')].find(el => el.textContent.trim().endsWith(name)).click()
    await until(() => sent.length >= afterDuplicate.length + 2)
    return JSON.stringify({before, after, checked, toast, sent: afterTag, duplicated: afterDuplicate.slice(afterTag.length), quick: sent.slice(afterDuplicate.length)})
  } finally {
    window.__mcp.statusDelay = () => 0
  }
})()
