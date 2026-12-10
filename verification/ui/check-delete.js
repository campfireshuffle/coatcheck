// Deleting work, from its right-click menu, hides it at once and leaves its servers in no
// profile; Undo sends nothing and brings it back; without Undo the removal follows.
// Mutations are recorded and answered 204, so nothing reaches the daemon.
(async () => {
  const sent = window.__mcp.sent = []
  const until = (find, ms = 3000) => new Promise(resolve => {
    const deadline = performance.now() + ms
    const poll = () => {
      const found = find()
      if (found || performance.now() > deadline) resolve(found || null)
      else requestAnimationFrame(poll)
    }
    poll()
  })
  const undoMs = 5000
  const button = name => document.querySelector(`[data-profile="${name}"] [data-sidebar="menu-button"]`)
  const noProfile = () => [...document.querySelectorAll('[data-sidebar="menu-button"]')].find(b => b.textContent.includes('No profile'))
  const count = el => el?.querySelector('[data-sidebar="menu-badge"]')?.textContent
  const title = () => document.querySelector('[data-title]')?.textContent.trim()
  const deleteWork = async () => {
    const target = await until(() => button('work'))
    const {left, top} = target.getBoundingClientRect()
    target.dispatchEvent(new MouseEvent('contextmenu', {bubbles: true, cancelable: true, clientX: left + 20, clientY: top + 10, button: 2}))
    const menu = await until(() => document.querySelector('[data-slot="context-menu-content"][data-state="open"]'))
    const items = [...(menu?.querySelectorAll('[data-slot="context-menu-item"]') ?? [])].map(el => el.textContent.trim())
    ;[...(menu?.querySelectorAll('[data-slot="context-menu-item"]') ?? [])].find(el => el.textContent.trim() === 'Delete')?.click()
    const toast = await until(() => [...document.querySelectorAll('[data-sonner-toast]')].find(el => el.textContent.includes('Deleted work')))
    return {items, toast}
  }
  button('work').click()
  await until(() => title() === 'work')
  const before = count(noProfile())
  // 1. Undo: work comes back, and nothing was sent.
  const {items, toast} = await deleteWork()
  const hidden = Boolean(await until(() => !button('work')))
  // Focus moves to the profile above, never to the page.
  await until(() => document.activeElement !== document.body && !document.querySelector('[data-slot="context-menu-content"]'), 1000)
  const focus = document.activeElement.closest('[data-profile]')?.dataset.profile ?? document.activeElement.tagName
  const fellBack = title()
  const orphans = count(noProfile())
  ;[...(toast?.querySelectorAll('button') ?? [])].find(b => b.textContent.trim() === 'Undo')?.click()
  const back = Boolean(await until(() => button('work')))
  await new Promise(resolve => setTimeout(resolve, undoMs + 1000))
  const undone = [...sent]
  // 2. No Undo: the removal follows once the window ends.
  await deleteWork()
  await until(() => sent.length > undone.length, undoMs + 3000)
  return JSON.stringify({focus, items, before, hidden, fellBack, orphans, back, undone, waited: sent.slice(undone.length)})
})()
