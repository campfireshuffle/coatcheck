// "+ Server" opens with No profile; picking work replaces it, and clearing work brings it back.
// The PUT names work alone. Moving signed-in demo from work to No profile saves No profile alone
// at once, with no Remove left to wait for. Mutations are recorded and answered 204, so nothing reaches the daemon.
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
  const shown = el => { const copy = el.cloneNode(true); copy.querySelectorAll('[aria-hidden]').forEach(n => n.remove()); return copy.textContent.trim() }
  const type = (el, value) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, value)
    el.dispatchEvent(new Event('input', {bubbles: true}))
  }
  try {
    document.querySelector('header [aria-label="Add server"]').click()
    const dialog = await until(() => document.querySelector('[data-slot="dialog-content"][data-state="open"]'))
    await settle()
    const chips = () => [...dialog.querySelectorAll('[data-picker="profiles"] [data-slot="badge"]')].map(shown)
    const opened = chips()
    const trigger = dialog.querySelector('[data-picker="profiles"]')
    trigger.focus()
    trigger.click()
    const list = await until(() => document.querySelector('[data-slot="popover-content"][data-state="open"]:has([data-slot="command-item"])'))
    await settle()
    const work = () => [...list.querySelectorAll('[data-slot="command-item"]')].find(el => shown(el) === 'work')
    const pick = async () => { work().click(); await new Promise(requestAnimationFrame); return chips() }
    const picked = await pick()
    const cleared = await pick()
    await pick()
    list.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', bubbles: true}))
    await until(() => !document.querySelector('[data-slot="popover-content"]'))
    type(dialog.querySelector('#name'), 'fresh')
    type(dialog.querySelector('#address'), 'https://example.com/mcp')
    dialog.querySelector('button[type="submit"]').click()
    await until(() => sent.length > 0)
    await until(() => !document.querySelector('[data-slot="dialog-content"]'))
    const added = sent.length
    const actions = document.querySelector('[aria-label="Actions for demo (work)"]')
    actions.focus()
    actions.dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true}))
    const menu = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
    ;[...menu.querySelectorAll('[data-slot="dropdown-menu-item"]')].find(el => el.textContent.trim() === 'Edit').click()
    const edit = await until(() => document.querySelector('[data-slot="dialog-content"][data-state="open"]'))
    await until(() => !document.querySelector('[data-slot="dropdown-menu-content"]'))
    await settle()
    const picker = edit.querySelector('[data-picker="profiles"]')
    picker.focus()
    picker.click()
    const options = await until(() => document.querySelector('[data-slot="popover-content"][data-state="open"]:has([data-slot="command-item"])'))
    await settle()
    ;[...options.querySelectorAll('[data-slot="command-item"]')].find(el => shown(el) === 'No profile').click()
    options.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', bubbles: true}))
    await until(() => !document.querySelector('[data-slot="popover-content"]'))
    edit.querySelector('button[type="submit"]').click()
    await until(() => sent.length > added)
    await settle()
    return JSON.stringify({opened, picked, cleared, sent: sent.slice(0, added), moved: sent.slice(added)})
  } finally {
    window.fetch = fetch
  }
})()
