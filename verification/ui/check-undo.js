// Edit demo, drop its signed-in work and save, twice: once letting the Remove's undo window
// end, once pressing Undo. Mutations are recorded and answered 204, so nothing reaches the daemon.
(async () => {
  const sent = []
  const fetch = window.fetch
  window.fetch = (path, options = {}) => {
    if ((options.method ?? 'GET') === 'GET') return fetch(path, options)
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
    await new Promise(resolve => setTimeout(resolve))
  }
  // The item's text without its aria-hidden profile icon label.
  const shown = el => { const copy = el.cloneNode(true); copy.querySelectorAll('[aria-hidden]').forEach(n => n.remove()); return copy.textContent.trim() }
  const undoMs = 5000
  const dropWork = async () => {
    const trigger = await until(() => document.querySelector('[aria-label="Actions for demo (work)"]'))
    trigger.focus()
    trigger.dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true}))
    const menu = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
    ;[...menu.querySelectorAll('[data-slot="dropdown-menu-item"]')].find(el => el.textContent.trim() === 'Edit').click()
    const dialog = await until(() => document.querySelector('[data-slot="dialog-content"][data-state="open"]'))
    // Let the menu hand focus back and the dialog finish opening, or the picker sees a focus outside.
    await until(() => !document.querySelector('[data-slot="dropdown-menu-content"]'))
    await settle()
    const picker = dialog.querySelector('[data-picker="profiles"]')
    picker.focus()
    picker.click()
    const list = await until(() => document.querySelector('[data-slot="popover-content"][data-state="open"]:has([data-slot="command-item"])'))
    await settle()
    ;[...list.querySelectorAll('[data-slot="command-item"]')].find(el => shown(el) === 'work').click()
    list.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', bubbles: true}))
    await until(() => !document.querySelector('[data-slot="popover-content"]'))
    const start = sent.length
    dialog.querySelector('button[type="submit"]').click()
    const toast = await until(() => [...document.querySelectorAll('[data-sonner-toast]')].find(el => el.textContent.includes('Removed demo')))
    return {start, toast}
  }

  // 1. No Undo: the PUT keeps work, and the deferred Remove follows once the window ends.
  const first = await dropWork()
  await until(() => sent.slice(first.start).some(call => call.startsWith('DELETE')), undoMs + 3000)
  const waited = sent.slice(first.start)
  await until(() => !document.querySelector('[data-sonner-toast]'), 3000)

  // 2. Undo: after the window, nothing beyond the PUT was sent.
  const second = await dropWork()
  const undo = second.toast && [...second.toast.querySelectorAll('button')].find(b => b.textContent.trim() === 'Undo')
  undo?.click()
  await new Promise(resolve => setTimeout(resolve, undoMs + 1000))
  window.fetch = fetch
  return JSON.stringify({waited, toast: Boolean(first.toast), undo: Boolean(undo), undone: sent.slice(second.start)})
})()
