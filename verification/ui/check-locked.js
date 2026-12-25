// While the config file does not load: the banner shows the daemon's reason, and no control
// offers a change to the config. Copy and sign-in stay. Each disabled control is also clicked,
// so one that only looks disabled shows up in what was sent.
(async () => {
  const until = (find, ms = 3000) => new Promise(resolve => {
    const deadline = performance.now() + ms
    const poll = () => {
      const found = find()
      if (found || performance.now() > deadline) resolve(found || null)
      else requestAnimationFrame(poll)
    }
    poll()
  })
  const press = (el, key) => el.dispatchEvent(new KeyboardEvent('keydown', {key, bubbles: true, cancelable: true}))
  const off = el => Boolean(el && (el.disabled || el.getAttribute('aria-disabled') === 'true' || el.hasAttribute('data-disabled')))
  const text = el => el.textContent.trim()
  const menu = async trigger => {
    trigger.focus()
    press(trigger, 'Enter')
    const open = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
    const items = Object.fromEntries([...(open?.querySelectorAll('[role^="menuitem"]') ?? [])].filter(el => el.offsetParent).map(el => [text(el), off(el)]))
    for (const el of open?.querySelectorAll('[role^="menuitem"]') ?? []) if (off(el)) el.click()
    press(document.activeElement, 'Escape')
    await until(() => !document.querySelector('[data-slot="dropdown-menu-content"]'))
    return items
  }
  const banner = await until(() => document.querySelector('[data-config-error]'))
  const add = document.querySelector('header [aria-label="Add server"]')
  const newProfile = document.querySelector('[aria-label="New profile"]')
  add.click()
  newProfile.click()
  const row = await menu(document.querySelector('[aria-label="Actions for relay"]'))
  const profile = await menu(document.querySelector('[aria-label="Actions for work"]'))
  // Sign in on a row whose sign-in needs a change opens Edit: off, as Edit is.
  const needs = Object.fromEntries(['gmail', 'legacy', 'keyed'].map(name => {
    const el = document.querySelector(`[aria-label="Sign in to ${name}"]`)
    return [name, off(el)]
  }))
  for (const name of Object.keys(needs)) document.querySelector(`[aria-label="Sign in to ${name}"]`)?.click()
  document.querySelector('[aria-label="Select relay"]').click()
  const bar = await until(() => document.querySelector('[data-bar]'))
  const buttons = Object.fromEntries([...bar.querySelectorAll('button[aria-label]')].map(el => [el.getAttribute('aria-label'), off(el)]))
  for (const el of bar.querySelectorAll('button')) if (off(el)) el.click()
  await new Promise(r => setTimeout(r, 300))
  return JSON.stringify({
    banner: banner && text(banner), role: banner?.getAttribute('role'),
    add: off(add), newProfile: off(newProfile), signIn: off(document.querySelector('[aria-label="Sign in to demo"]')),
    row, profile, bar: buttons, needs, dialog: Boolean(document.querySelector('[data-slot="dialog-content"]')), sent: window.__mcp.sent,
  })
})()
