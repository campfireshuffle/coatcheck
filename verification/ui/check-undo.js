// Remove relay twice: once letting the undo window end, once pressing Undo. The row hides at
// once either way. The daemon's warning on the removal shows in a toast. Mutations are recorded and answered 204, so nothing reaches the daemon.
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
  const row = () => document.querySelector('[aria-label="Actions for relay"]')
  const remove = async () => {
    const trigger = await until(row)
    trigger.focus()
    trigger.dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true}))
    const menu = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
    ;[...menu.querySelectorAll('[data-slot="dropdown-menu-item"]')].find(el => el.textContent.trim() === 'Delete').click()
    const toast = await until(() => [...document.querySelectorAll('[data-sonner-toast]')].find(el => el.textContent.includes('Deleted relay')))
    const hidden = Boolean(await until(() => !row()))
    // Focus moves to the next row's menu, never to the page.
    await until(() => document.activeElement !== document.body && !document.querySelector('[data-slot="dropdown-menu-content"]'), 1000)
    const focus = document.activeElement.getAttribute('aria-label') ?? document.activeElement.tagName
    return {start: sent.length, toast, hidden, focus}
  }
  // 1. No Undo: the removal follows once the window ends.
  window.__mcp.answer = {warning: 'the old sign-in could not be removed'}
  const first = await remove()
  await until(() => sent.length > first.start, undoMs + 3000)
  const waited = sent.slice(first.start)
  const warned = (await until(() => [...document.querySelectorAll('[data-sonner-toast]')].find(el => /sign-in could not be removed/.test(el.textContent))))?.textContent ?? null
  window.__mcp.answer = null
  await until(() => !document.querySelector('[data-sonner-toast]'), 3000)
  // 2. Undo: the row comes back and nothing is sent.
  const second = await remove()
  const undo = second.toast && [...second.toast.querySelectorAll('button')].find(b => b.textContent.trim() === 'Undo')
  undo?.click()
  const back = Boolean(await until(row))
  await new Promise(resolve => setTimeout(resolve, undoMs + 1000))
  return JSON.stringify({focus: first.focus, waited, warned, toast: Boolean(first.toast && second.toast), hidden: first.hidden && second.hidden, undo: Boolean(undo), back, undone: sent.slice(second.start)})
})()
