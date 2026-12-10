// The work group's Edit…, chosen with the keyboard, opens the profile dialog; its icon tile opens the picker.
// The picker stays open for a second while focus stays in the dialog or the picker. Picking an
// emoji shows it on the one icon control, and Save sends it. Mutations are recorded and answered 204.
(async () => {
  const sent = window.__mcp.sent = []
  const until = (find, ms = 4000) => new Promise(resolve => {
    const deadline = performance.now() + ms
    const poll = () => {
      const found = find()
      if (found || performance.now() > deadline) resolve(found || null)
      else requestAnimationFrame(poll)
    }
    poll()
  })
  const trigger = document.querySelector('[aria-label="Actions for work"]')
  trigger.focus()
  trigger.dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true}))
  const menu = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
  const item = [...menu.querySelectorAll('[data-slot="dropdown-menu-item"]')].find(el => el.textContent.trim() === 'Edit…')
  if (!item) return JSON.stringify({opened: false, items: [...menu.querySelectorAll('[data-slot="dropdown-menu-item"]')].map(el => el.textContent.trim())})
  item.focus()
  item.dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true}))
  const dialog = await until(() => document.querySelector('[data-slot="dialog-content"][data-state="open"]'))
  await new Promise(requestAnimationFrame)
  await Promise.all(dialog.getAnimations().map(a => a.finished.catch(() => {})))
  dialog.querySelector('#profile-icon').click()
  const picker = () => document.querySelector('[data-slot="popover-content"][data-state="open"]')
  const search = await until(() => document.querySelector('[aria-label="Search emoji"]'))
  // Watch every frame for a second: the menu returns focus as it finishes closing.
  let escaped = null
  const start = performance.now()
  await until(() => {
    const active = document.activeElement
    if (!escaped && !(picker() && (dialog.contains(active) || picker().contains(active)))) {
      escaped = picker() ? active?.getAttribute('data-slot') ?? active?.tagName ?? 'none' : 'picker closed'
    }
    return escaped || performance.now() - start >= 1000
  }, 2000)
  const held = Math.round(performance.now() - start)
  // Not the hidden sizer row frimousse measures with.
  const emoji = await until(() => [...document.querySelectorAll('[frimousse-emoji]')].find(el => !el.closest('[aria-hidden]')))
  const pick = emoji?.textContent.trim()
  emoji?.click()
  await until(() => !document.querySelector('[aria-label="Search emoji"]'))
  const tile = dialog.querySelector('#profile-icon')
  const fields = [...dialog.querySelectorAll('input')].map(el => el.id)
  const shows = tile?.textContent.trim()
  dialog.querySelector('button[type="submit"]').click()
  await until(() => sent.length > 0)
  return JSON.stringify({opened: Boolean(search), held, escaped, pick, shows, fields, sent})
})()
