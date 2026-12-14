// The server dialog: Edit relay from its row starts at the address; relay deleted elsewhere
// while its dialog is open closes the dialog, which never offers Add; so does work's when it is
// renamed elsewhere; an empty name or folder says so under its field without a call, and the daemon's refusal
// of a name shows under the name and of a folder under the folder, whatever the words. A save the daemon says cost the sign-in says so. Then the first click on Status
// puts what needs action first, and research, with no servers, offers no Copy MCP JSON.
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
  const settle = async () => {
    await new Promise(requestAnimationFrame)
    await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {})))
  }
  const press = (el, key) => el.dispatchEvent(new KeyboardEvent('keydown', {key, bubbles: true, cancelable: true}))
  const type = (el, value) => {
    if (!el) return
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, value)
    el.dispatchEvent(new Event('input', {bubbles: true}))
  }
  const openMenu = async trigger => {
    if (!trigger) return null
    trigger.focus()
    press(trigger, 'Enter')
    const menu = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
    await settle()
    return menu
  }
  const item = (menu, text) => [...(menu?.querySelectorAll('[role="menuitem"]') ?? [])].find(el => el.textContent.trim() === text)
  const dialog = () => document.querySelector('[data-slot="dialog-content"]')
  const closed = async () => { await until(() => !dialog()); await settle() }
  // Status changes elsewhere reach the page on its next read; a visibility change asks for one now.
  const reread = () => document.dispatchEvent(new Event('visibilitychange', {bubbles: true}))
  const errorOf = id => dialog()?.querySelector(`#${id}`)?.closest('[data-slot="field"]')?.querySelector('[data-slot="field-error"]')?.textContent.trim() ?? null

  // 1. Edit from the row menu.
  item(await openMenu(document.querySelector('[aria-label="Actions for relay"]')), 'Edit…')?.click()
  await until(() => dialog()?.querySelector('#address'))
  await settle()
  const editFocus = document.activeElement.id || document.activeElement.tagName

  // 2. relay goes elsewhere.
  let offeredAdd = false
  const watch = new MutationObserver(() => {
    const d = dialog()
    if (d && (d.querySelector('h2')?.textContent === 'Add server' || [...d.querySelectorAll('button')].some(b => b.textContent.trim() === 'Add'))) offeredAdd = true
  })
  watch.observe(document.body, {subtree: true, childList: true, characterData: true})
  window.__mcp.edit = status => ({...status, servers: status.servers.filter(s => s.name !== 'relay')})
  reread()
  const closedOnGone = Boolean(await until(() => !dialog(), 8000))
  watch.disconnect()
  const toast = [...document.querySelectorAll('[data-sonner-toast]')].map(el => el.textContent.trim()).find(text => text.includes('relay')) ?? null
  window.__mcp.edit = status => status
  reread()
  await until(() => document.querySelector('[aria-label="Actions for relay"]'), 8000)
  await settle()

  // 3. work renamed elsewhere while its dialog is open: the dialog closes and says so.
  item(await openMenu(document.querySelector('[aria-label="Actions for work"]')), 'Edit…')?.click()
  await until(() => dialog()?.querySelector('#profile-name'))
  await settle()
  window.__mcp.edit = status => ({...status, profiles: status.profiles.map(p => p.name === 'work' ? {...p, name: 'job'} : p)})
  reread()
  const renamed = Boolean(await until(() => !dialog(), 8000)) &&
    ([...document.querySelectorAll('[data-sonner-toast]')].map(el => el.textContent.trim()).find(text => text.includes('job')) ?? null)
  window.__mcp.edit = status => status
  reread()
  await until(() => document.querySelector('[aria-label="Actions for work"]'), 8000)
  await settle()

  // 4. Add server: no name, no folder, then a folder the daemon refuses with words that mention a name.
  document.querySelector('header [aria-label="Add server"]')?.click()
  await until(() => dialog()?.querySelector('#name'))
  await settle()
  // Empty fields say so under themselves and send nothing.
  const sentBefore = window.__mcp.sent.length
  dialog()?.querySelector('button[type="submit"]')?.click()
  await until(() => errorOf('name') || !dialog())
  const emptyName = errorOf('name')
  type(dialog()?.querySelector('#name'), 'q1')
  ;[...dialog().querySelectorAll('[role="radio"]')].find(el => el.textContent.trim() === 'Skills')?.click()
  await new Promise(requestAnimationFrame)
  dialog()?.querySelector('button[type="submit"]')?.click()
  await until(() => errorOf('address') || !dialog())
  const emptyAddress = errorOf('address')
  const emptySent = window.__mcp.sent.slice(sentBefore)
  type(dialog()?.querySelector('#address'), '~/hello')
  window.__mcp.fail = {text: 'server names: use lowercase letters, digits and dashes', field: 'name'}
  dialog()?.querySelector('button[type="submit"]')?.click()
  await until(() => errorOf('name') || errorOf('address'))
  const refusedName = {name: errorOf('name'), address: errorOf('address')}
  // A change clears the reason; the name ends as it was.
  type(dialog()?.querySelector('#name'), 'q2')
  type(dialog()?.querySelector('#name'), 'q1')
  await until(() => !errorOf('name'))
  window.__mcp.fail = {text: 'no valid skill in ~/hello (hello: frontmatter name other does not match the folder)', field: 'dir'}
  dialog()?.querySelector('button[type="submit"]')?.click()
  await until(() => errorOf('address') || errorOf('name'))
  const refused = {address: errorOf('address'), name: errorOf('name')}
  window.__mcp.fail = {text: 'not found', field: 'server'}
  dialog()?.querySelector('button[type="submit"]')?.click()
  const gone = await until(() => errorOf('address')?.includes('no longer exists') && errorOf('address'))
  window.__mcp.fail = null
  dialog()?.querySelector('[data-slot="dialog-close"]')?.click()
  await closed()

  // 5. Edit relay onto another origin; the daemon signs it out.
  item(await openMenu(document.querySelector('[aria-label="Actions for relay"]')), 'Edit…')?.click()
  await until(() => dialog()?.querySelector('#address'))
  await settle()
  type(dialog()?.querySelector('#address'), 'https://other.example/mcp')
  window.__mcp.answer = {signedOut: true}
  dialog()?.querySelector('button[type="submit"]')?.click()
  const signedOut = (await until(() => [...document.querySelectorAll('[data-sonner-toast]')].find(el => el.textContent.includes('Saved relay'))))?.textContent.trim() ?? null
  window.__mcp.answer = null
  await closed()

  // 6. Sort by Status.
  ;[...document.querySelectorAll('th button')].find(b => b.textContent.trim() === 'Status')?.click()
  await new Promise(requestAnimationFrame)
  const statusSort = [...document.querySelectorAll('th')].find(th => th.textContent.trim() === 'Status')?.getAttribute('aria-sort') ?? null

  // 7. An empty profile's menu.
  const menu = await openMenu(document.querySelector('[aria-label="Actions for research"]'))
  const copy = item(menu, 'Copy MCP JSON')
  const emptyCopy = copy ? copy.hasAttribute('data-disabled') : null
  if (menu) press(menu, 'Escape')
  await until(() => !document.querySelector('[data-slot="dropdown-menu-content"]'))

  return JSON.stringify({editFocus, closedOnGone, offeredAdd, toast, renamed, emptyName, emptyAddress, emptySent, refusedName, refused, gone, signedOut, statusSort, emptyCopy})
})()
