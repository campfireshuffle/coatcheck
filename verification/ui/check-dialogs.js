// The server dialog: Edit relay from its row starts at the address; relay deleted elsewhere
// while its dialog is open closes the dialog, which never offers Add; so does work's when it is
// renamed elsewhere; an empty name or folder says so under its field without a call, and the daemon's refusal
// of a name shows under the name and of a folder under the folder, whatever the words. A save the daemon says cost the sign-in says so. Then the first click on Status
// puts what needs action first, and research, with no servers, offers no Copy MCP JSON.
// Each step reads the page once what it waits for has happened: a status read the check asks for, or a save
// that has ended. Neither the page's own poll nor a deadline decides a reading.
(async () => {
  const frame = () => new Promise(requestAnimationFrame)
  // Query notifications reach React in a zero-delay timer, and timers of one delay run in order:
  // a timer set after a read or a save ends runs once the page has rendered it.
  const rendered = () => new Promise(resolve => setTimeout(resolve))
  const settle = async () => {
    await frame()
    await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {})))
  }
  // The page's query client, held by the provider under React's root.
  const client = (() => {
    const root = document.getElementById('root')
    for (let fiber = root?.[Object.keys(root).find(key => key.startsWith('__reactContainer$'))]; fiber; fiber = fiber.child)
      if (fiber.memoizedProps?.client?.refetchQueries) return fiber.memoizedProps.client
    throw new Error('check-dialogs: no query client under the React root')
  })()
  // A status read now, as for a change made elsewhere; resolves once the page shows it.
  const reread = async () => {
    await client.refetchQueries({queryKey: ['status']})
    await rendered()
  }
  // Resolves once no save is running and the page shows how the last one ended.
  const saved = async () => {
    if (client.isMutating()) await new Promise(resolve => {
      const stop = client.getMutationCache().subscribe(() => { if (!client.isMutating()) { stop(); resolve() } })
    })
    await rendered()
  }
  const press = (el, key) => el.dispatchEvent(new KeyboardEvent('keydown', {key, bubbles: true, cancelable: true}))
  const type = (el, value) => {
    if (!el) return
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, value)
    el.dispatchEvent(new Event('input', {bubbles: true}))
  }
  const open = '[data-slot="dropdown-menu-content"][data-state="open"]'
  const openMenu = async trigger => {
    if (!trigger) return null
    trigger.focus()
    press(trigger, 'Enter')
    await settle()
    return document.querySelector(open)
  }
  const item = (menu, text) => [...(menu?.querySelectorAll('[role="menuitem"]') ?? [])].find(el => el.textContent.trim() === text)
  const dialog = () => document.querySelector('[data-slot="dialog-content"]')
  const shown = () => dialog()?.dataset.state === 'open'
  // Opens a dialog from a menu item; resolves once it has opened.
  const edit = async (row, field) => {
    item(await openMenu(document.querySelector(`[aria-label="Actions for ${row}"]`)), 'Edit…')?.click()
    await settle()
    return dialog()?.querySelector(field) ?? null
  }
  // Closes the dialog if it is still open; resolves once it has left the page.
  const close = async () => {
    if (shown()) dialog().querySelector('[data-slot="dialog-close"]')?.click()
    if (dialog()) await new Promise(resolve => {
      const gone = new MutationObserver(() => { if (!dialog()) { gone.disconnect(); resolve() } })
      gone.observe(document.body, {childList: true, subtree: true})
    })
    await rendered()
  }
  const submit = async () => {
    dialog()?.querySelector('button[type="submit"]')?.click()
    await saved()
  }
  const errorOf = id => dialog()?.querySelector(`#${id}`)?.closest('[data-slot="field"]')?.querySelector('[data-slot="field-error"]')?.textContent.trim() ?? null
  const toastWith = text => [...document.querySelectorAll('[data-sonner-toast]')].map(el => el.textContent.trim()).find(t => t.includes(text)) ?? null

  // 1. Edit from the row menu.
  await edit('relay', '#address')
  const editFocus = document.activeElement.id || document.activeElement.tagName

  // 2. relay goes elsewhere.
  let offeredAdd = false
  const watch = new MutationObserver(() => {
    const d = dialog()
    if (d && (d.querySelector('h2')?.textContent === 'Add server' || [...d.querySelectorAll('button')].some(b => b.textContent.trim() === 'Add'))) offeredAdd = true
  })
  watch.observe(document.body, {subtree: true, childList: true, characterData: true})
  window.__mcp.edit = status => ({...status, servers: status.servers.filter(s => s.name !== 'relay')})
  await reread()
  const closedOnGone = !shown()
  await close()
  watch.disconnect()
  const toast = toastWith('relay')
  window.__mcp.edit = status => status
  await reread()

  // 3. work renamed elsewhere while its dialog is open: the dialog closes and says so.
  await edit('work', '#profile-name')
  window.__mcp.edit = status => ({...status, profiles: status.profiles.map(p => p.name === 'work' ? {...p, name: 'job'} : p)})
  await reread()
  const renamedClosed = !shown()
  await close()
  const renamed = renamedClosed && toastWith('job')
  window.__mcp.edit = status => status
  await reread()

  // 4. Add server: no name, no folder, then a folder the daemon refuses with words that mention a name.
  document.querySelector('header [aria-label="Add server"]')?.click()
  await settle()
  // Empty fields say so under themselves and send nothing.
  const sentBefore = window.__mcp.sent.length
  await submit()
  const emptyName = errorOf('name')
  type(dialog()?.querySelector('#name'), 'q1')
  ;[...(dialog()?.querySelectorAll('[role="radio"]') ?? [])].find(el => el.textContent.trim() === 'Skills')?.click()
  await rendered()
  await submit()
  const emptyAddress = errorOf('address')
  const emptySent = window.__mcp.sent.slice(sentBefore)
  type(dialog()?.querySelector('#address'), '~/hello')
  window.__mcp.fail = {text: 'server names: use lowercase letters, digits and dashes', field: 'name'}
  await submit()
  const refusedName = {name: errorOf('name'), address: errorOf('address')}
  // A change clears the reason; the name ends as it was.
  type(dialog()?.querySelector('#name'), 'q2')
  type(dialog()?.querySelector('#name'), 'q1')
  await rendered()
  window.__mcp.fail = {text: 'no valid skill in ~/hello (hello: frontmatter name other does not match the folder)', field: 'dir'}
  await submit()
  const refused = {address: errorOf('address'), name: errorOf('name')}
  window.__mcp.fail = {text: 'not found', field: 'server'}
  await submit()
  const gone = errorOf('address')
  window.__mcp.fail = null
  await close()

  // 5. Edit relay onto another origin; the daemon signs it out.
  type(await edit('relay', '#address'), 'https://other.example/mcp')
  window.__mcp.answer = {signedOut: true}
  await submit()
  window.__mcp.answer = null
  await close()
  const signedOut = toastWith('Saved relay')

  // 6. Sort by Status.
  ;[...document.querySelectorAll('th button')].find(b => b.textContent.trim() === 'Status')?.click()
  await rendered()
  const statusSort = [...document.querySelectorAll('th')].find(th => th.textContent.trim() === 'Status')?.getAttribute('aria-sort') ?? null

  // 7. An empty profile's menu.
  const menu = await openMenu(document.querySelector('[aria-label="Actions for research"]'))
  const copy = item(menu, 'Copy MCP JSON')
  const emptyCopy = copy ? copy.hasAttribute('data-disabled') : null
  if (menu) press(menu, 'Escape')
  await settle()

  return JSON.stringify({editFocus, closedOnGone, offeredAdd, toast, renamed, emptyName, emptyAddress, emptySent, refusedName, refused, gone, signedOut, statusSort, emptyCopy})
})()
