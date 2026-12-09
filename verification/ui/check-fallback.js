// Servers with no profile lead the grid without a header and never read as "default".
// Deleting work moves its servers there at once; Undo sends nothing and brings work back;
// without Undo the DELETE follows.
// Mutations are recorded and answered 204, so nothing reaches the daemon.
(async () => {
  const sent = []
  const fetch = window.fetch
  window.fetch = (path, options = {}) => {
    if ((options.method ?? 'GET') === 'GET') return fetch(path, options)
    sent.push(`${options.method} ${path}`)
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
  const undoMs = 5000
  const rows = () => [...document.querySelectorAll('tbody tr')].map(row => row.dataset.group ? `group ${row.dataset.group}` : row.dataset.row ? 'row' : 'other')
  const layout = rows()
  const fallbackLabel = Boolean(document.querySelector('[aria-label="Actions for solo"]'))
  const saysDefault = document.body.innerText.includes('default')
  const deleteWork = async () => {
    const trigger = await until(() => document.querySelector('[aria-label="Actions for work"]'))
    trigger.focus()
    trigger.dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true}))
    const menu = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
    ;[...menu.querySelectorAll('[data-slot="dropdown-menu-item"]')].find(el => el.textContent.trim() === 'Delete')?.click()
    return until(() => [...document.querySelectorAll('[data-sonner-toast]')].find(el => el.textContent.includes('Deleted work')))
  }
  try {
    // 1. Undo: work and its row come back, and nothing was sent.
    const toast = await deleteWork()
    const hidden = Boolean(await until(() => !document.querySelector('[data-group="work"]')))
    const moved = rows()
    ;[...(toast?.querySelectorAll('button') ?? [])].find(b => b.textContent.trim() === 'Undo')?.click()
    await new Promise(resolve => setTimeout(resolve, undoMs + 1000))
    const restored = rows()
    const undone = [...sent]
    // 2. No Undo: the DELETE follows once the window ends.
    await deleteWork()
    await until(() => sent.length > undone.length, undoMs + 3000)
    return JSON.stringify({layout, fallbackLabel, saysDefault, hidden, moved, restored, undone, waited: sent.slice(undone.length)})
  } finally {
    window.fetch = fetch
  }
})()
