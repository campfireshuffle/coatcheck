// Tag demo with research while the daemon takes 7 s to save it, longer than the 5 s status
// poll: the sidebar must keep counting the tag until the save ends.
(async () => {
  window.__mcp.sent = []
  // When the daemon answers: after that the status may show anything the mock says.
  let answered = Infinity
  window.__mcp.toolDelay = (name) => {
    if (name !== 'set_server') return 0
    answered = performance.now() + 7000
    return 7000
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
  const count = name => document.querySelector(`[data-profile="${name}"] [data-sidebar="menu-badge"]`)?.textContent
  try {
    const trigger = await until(() => document.querySelector('[aria-label="Actions for demo"]'))
    trigger.focus()
    trigger.dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true}))
    const menu = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
    await settle()
    const sub = menu.querySelector('[data-slot="dropdown-menu-sub-trigger"]')
    sub.focus()
    sub.dispatchEvent(new KeyboardEvent('keydown', {key: 'ArrowRight', bubbles: true, cancelable: true}))
    const tags = await until(() => document.querySelector('[data-slot="dropdown-menu-sub-content"][data-state="open"]'))
    await settle()
    ;[...tags.querySelectorAll('[role="menuitemcheckbox"]')].find(el => el.textContent.trim().endsWith('research')).click()
    const shown = await until(() => count('research') === '1')
    const start = performance.now()
    const counts = new Set()
    while (performance.now() < answered && performance.now() - start < 12000) {
      counts.add(count('research'))
      await new Promise(requestAnimationFrame)
    }
    const ms = Math.round(performance.now() - start)
    const saved = Boolean(await until(() => [...document.querySelectorAll('[data-sonner-toast]')].find(el => el.textContent.includes('Added demo to research'))))
    return JSON.stringify({shown, counts: [...counts], saved, ms})
  } finally {
    window.__mcp.toolDelay = () => 0
  }
})()
