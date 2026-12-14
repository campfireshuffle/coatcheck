// The grid's columns: each row's type, and the Type header sorting by it; the site icon where it loads and the
// type's glyph where it fails; a server's profiles as pills in the sidebar's order, "—" for none. Then demo
// joins six more profiles elsewhere: its pills scroll inside their cell, on one line, and no row changes height.
(async () => {
  const until = (find, ms = 5000) => new Promise(resolve => {
    const deadline = performance.now() + ms
    const poll = () => {
      const found = find()
      if (found || performance.now() > deadline) resolve(found || null)
      else requestAnimationFrame(poll)
    }
    poll()
  })
  const frames = async (n = 2) => { for (let i = 0; i < n; i++) await new Promise(requestAnimationFrame) }
  const reread = () => document.dispatchEvent(new Event('visibilitychange', {bubbles: true}))
  const shown = el => { const copy = el.cloneNode(true); copy.querySelectorAll('[aria-hidden], .sr-only').forEach(n => n.remove()); return copy.textContent.trim() }
  const row = name => document.querySelector(`[aria-label="Actions for ${name}"]`)?.closest('tr')
  const names = () => [...document.querySelectorAll('tbody [data-row]')].map(tr => tr.querySelector('.font-name')?.textContent.trim())
  const header = text => [...document.querySelectorAll('thead th')].find(th => th.textContent.trim() === text)
  const column = text => [...document.querySelectorAll('thead th')].indexOf(header(text))
  const cell = (name, text) => row(name)?.cells[column(text)]
  const pills = name => [...(cell(name, 'Profiles')?.querySelectorAll('[data-profiles] li') ?? [])].map(shown)

  // 1. Type.
  const types = Object.fromEntries(names().map(name => [name, cell(name, 'Type')?.textContent.trim() ?? null]))
  const sortBy = async () => {
    header('Type')?.querySelector('button')?.click()
    await frames()
    return {sort: header('Type')?.getAttribute('aria-sort') ?? null, rows: names()}
  }
  const ascending = await sortBy()
  const descending = await sortBy()

  // 2. Site icons: relay's loads; demo's fails and gives way to the type's glyph.
  const icon = name => {
    const img = row(name)?.querySelector('img[data-favicon]')
    if (img) return img.complete && img.naturalWidth > 0 ? 'site' : 'loading'
    return row(name)?.querySelector('[data-type] svg') ? 'glyph' : null
  }
  await until(() => icon('relay') === 'site' && icon('demo') === 'glyph')
  const icons = Object.fromEntries(['demo', 'relay', 'docs'].map(name => [name, icon(name)]))

  // 3. Profiles.
  const sidebar = () => [...document.querySelectorAll('[data-profile]')].map(el => el.dataset.profile)
  const none = {shown: cell('solo', 'Profiles')?.querySelector('[aria-hidden]')?.textContent ?? null,
    read: cell('solo', 'Profiles')?.querySelector('.sr-only')?.textContent ?? null, pills: pills('solo').length}
  const one = pills('relay')
  const heights = () => Object.fromEntries(names().map(name => [name, Math.round(row(name).getBoundingClientRect().height * 100) / 100]))
  const before = heights()
  const extra = [1, 2, 3, 4, 5, 6].map(i => ({id: `01900000-0000-7000-8000-00000000e00${i}`, name: `extra-profile-${i}`, icon: '🧩'}))
  window.__mcp.edit = status => {
    const demo = status.servers.find(s => s.name === 'demo')
    return {...status,
      profiles: [...status.profiles.map(p => ({...p, servers: [...new Set([...p.servers, demo.id])]})), ...extra.map(p => ({...p, servers: [demo.id]}))],
      servers: status.servers.map(s => s === demo ? {...s, profiles: [...status.profiles.map(p => p.id), ...extra.map(p => p.id)]} : s)}
  }
  reread()
  await until(() => pills('demo').length === 9)
  await frames()
  const list = cell('demo', 'Profiles')?.querySelector('[data-profiles]')
  const box = document.querySelector('[data-slot="table-container"]')
  const items = [...(list?.querySelectorAll('li') ?? [])]
  const cellBox = cell('demo', 'Profiles').getBoundingClientRect()
  const tableScroll = box.scrollLeft
  const lastBefore = items.at(-1)?.getBoundingClientRect().left
  if (list) list.scrollLeft = list.scrollWidth
  await frames()
  const cellAfter = cell('demo', 'Profiles').getBoundingClientRect()
  const listBox = list?.getBoundingClientRect()
  const last = items.at(-1)?.getBoundingClientRect()
  const several = {
    pills: pills('demo'),
    order: sidebar().filter(name => pills('demo').includes(name)),
    scrolls: Boolean(list && list.scrollWidth > list.clientWidth + 1),
    oneLine: items.every(li => Math.abs(li.getBoundingClientRect().top - items[0].getBoundingClientRect().top) < .5),
    // The pills scroll, not the table or the cell.
    scrolled: Boolean(list && list.scrollLeft > 0 && last.left < lastBefore && last.right <= listBox.right + .5),
    table: box.scrollLeft === tableScroll,
    cell: Math.abs(cellAfter.left - cellBox.left) < .5 && Math.abs(cellAfter.width - cellBox.width) < .5,
    inside: listBox.left >= cellBox.left - .5 && listBox.right <= cellBox.right + .5,
    focusable: list?.tabIndex === 0,
    label: list?.getAttribute('aria-label') ?? null,
  }
  const after = heights()
  window.__mcp.edit = status => status
  return JSON.stringify({types, ascending, descending, icons, none, one, before, after, several})
})()
