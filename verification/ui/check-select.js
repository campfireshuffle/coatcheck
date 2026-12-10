// Select all, a Shift range, then the action bar on demo, relay and solo: Profiles adds research to
// each, Sign out signs out the two signed in, Delete hides all three and removes them once the undo
// window ends. Tool calls are recorded and answered by the page, so nothing reaches the daemon.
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
  const settle = async () => {
    await new Promise(requestAnimationFrame)
    await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {})))
  }
  const box = name => document.querySelector(`[aria-label="${name}"]`)
  // One click a frame, as a hand clicks: each lands on the selection the last one left.
  const click = async (el, init = {}) => {
    el.dispatchEvent(new MouseEvent('click', {bubbles: true, cancelable: true, ...init}))
    await new Promise(requestAnimationFrame)
    await new Promise(requestAnimationFrame)
  }
  const selected = () => [...document.querySelectorAll('tbody tr[data-state="selected"] .font-name')].map(el => el.textContent.trim())
  const bar = () => document.querySelector('[data-bar]')
  const barButton = text => [...(bar()?.querySelectorAll('button') ?? [])].find(b => b.textContent.trim() === text)
  const all = box('Select all')
  await click(all)
  await until(() => selected().length === 4)
  const selectAll = {rows: selected(), header: all.getAttribute('aria-checked'), bar: bar()?.querySelector('[data-selected]')?.textContent.trim()}
  await click(box('Select docs'))
  await until(() => selected().length === 3)
  selectAll.some = all.getAttribute('aria-checked')
  await click(all)
  await until(() => selected().length === 4)
  await click(all)
  await until(() => selected().length === 0)
  selectAll.none = Boolean(await until(() => !bar()))
  // Shift extends from the last row clicked.
  await click(box('Select demo'))
  await click(box('Select relay'), {shiftKey: true})
  await until(() => selected().length === 3)
  const range = selected()
  await click(box('Select docs'))
  await click(box('Select solo'))
  await until(() => selected().length === 3)
  const picked = selected()
  await settle()

  const profiles = await until(() => barButton('Profiles'))
  profiles.focus()
  profiles.dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true}))
  const menu = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
  await settle()
  const shown = el => { const copy = el.cloneNode(true); copy.querySelectorAll('[aria-hidden]').forEach(n => n.remove()); return copy.textContent.trim() }
  const ticks = Object.fromEntries([...menu.querySelectorAll('[role="menuitemcheckbox"]')].map(el => [shown(el), el.getAttribute('aria-checked')]))
  ;[...menu.querySelectorAll('[role="menuitemcheckbox"]')].find(el => el.textContent.trim().endsWith('research')).click()
  await until(() => sent.length >= 3)
  const tagged = [...sent]
  menu.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}))
  await until(() => !document.querySelector('[data-slot="dropdown-menu-content"]'))

  const start = sent.length
  // Sign out turns off during its own undo window; the buttons stay where they are.
  const deleteAt = () => barButton('Delete')?.getBoundingClientRect().left
  const before = deleteAt()
  barButton('Sign out')?.click()
  const signOutOff = Boolean(await until(() => barButton('Sign out')?.disabled, 1000))
  await settle()
  const steady = before !== undefined && Math.abs(deleteAt() - before) < .5
  barButton('Delete')?.click()
  const hidden = Boolean(await until(() => !['demo', 'relay', 'solo'].some(name => box(`Select ${name}`))))
  const cleared = Boolean(await until(() => !bar()))
  await until(() => sent.length >= start + 5, 9000)
  await new Promise(resolve => setTimeout(resolve, 300))
  return JSON.stringify({signOutOff, steady, selectAll, range, picked, ticks, tagged, hidden, cleared, after: sent.slice(start).sort()})
})()
