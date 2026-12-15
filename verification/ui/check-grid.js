// The grid's columns: each row's type, and the Type header sorting by it; the site icon where it loads and the
// type's glyph where it fails; a server's profiles as pills in the sidebar's order, "—" for none. Then demo
// joins six more profiles elsewhere: its pills scroll inside their cell, on one line, and no row changes height.
// Each step reads the page once what it waits for has happened: a status read the check asks for, or the icons'
// own load or error. A read that does not land throws, so the harness fails rather than a property.
// An edge of a list with pills hidden past it fades, and only such an edge: as the list scrolls, as it
// resizes, and as pills come and go.
(async () => {
  const frames = async (n = 2) => { for (let i = 0; i < n; i++) await new Promise(requestAnimationFrame) }
  // Query notifications reach React in a zero-delay timer, and timers of one delay run in order:
  // a timer set after a read ends runs once the page has rendered it.
  const rendered = () => new Promise(resolve => setTimeout(resolve))
  // The page's query client, held by the provider under React's root.
  const client = (() => {
    const root = document.getElementById('root')
    for (let fiber = root?.[Object.keys(root).find(key => key.startsWith('__reactContainer$'))]; fiber; fiber = fiber.child)
      if (fiber.memoizedProps?.client?.refetchQueries) return fiber.memoizedProps.client
    throw new Error('check-grid: no query client under the React root')
  })()
  // A status read now, as for a change made elsewhere; resolves once the page shows it.
  const reread = async () => {
    const before = client.getQueryState(['status'])?.dataUpdateCount
    await client.refetchQueries({queryKey: ['status']}, {throwOnError: true})
    if (client.getQueryState(['status'])?.dataUpdateCount === before) throw new Error('check-grid: the status read it asked for did not land')
    await rendered()
  }
  const shown = el => { const copy = el.cloneNode(true); copy.querySelectorAll('[aria-hidden], .sr-only').forEach(n => n.remove()); return copy.textContent.trim() }
  const row = name => document.querySelector(`[aria-label="Actions for ${name}"]`)?.closest('tr')
  const names = () => [...document.querySelectorAll('tbody [data-row]')].map(tr => tr.querySelector('.font-name')?.textContent.trim())
  const header = text => [...document.querySelectorAll('thead th')].find(th => th.textContent.trim() === text)
  const column = text => [...document.querySelectorAll('thead th')].indexOf(header(text))
  const cell = (name, text) => row(name)?.cells[column(text)]
  const pills = name => [...(cell(name, 'Profiles')?.querySelectorAll('[data-profiles] li') ?? [])].map(shown)
  // Which edges of a list its mask fades to clear, read from its linear-gradient: the first and last stops.
  const fades = name => {
    const list = cell(name, 'Profiles')?.querySelector('[data-profiles]')
    if (!list) return null
    const mask = getComputedStyle(list).maskImage
    if (mask === 'none') return []
    const [direction, ...stops] = mask.replace(/^linear-gradient\((.*)\)$/, '$1').split(/,(?![^(]*\))/).map(s => s.trim())
    const clear = stop => /^(transparent|rgba\([^)]*,\s*0\))/.test(stop)
    const sides = {'to right': ['left', 'right'], '90deg': ['left', 'right'], 'to left': ['right', 'left'], '270deg': ['right', 'left']}[direction]
    if (!sides) return [mask]
    return [clear(stops[0]) && sides[0], clear(stops.at(-1)) && sides[1]].filter(Boolean).sort()
  }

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
  // Each site icon has loaded or failed, and the page has drawn what a failure gives way to.
  await Promise.all([...document.querySelectorAll('img[data-favicon]')].map(img => img.decode().catch(() => {})))
  await rendered()
  await frames()
  const icons = Object.fromEntries(['demo', 'relay', 'docs'].map(name => [name, icon(name)]))

  // 3. Profiles.
  const sidebar = () => [...document.querySelectorAll('[data-profile]')].map(el => el.dataset.profile)
  const none = {shown: cell('solo', 'Profiles')?.querySelector('[aria-hidden]')?.textContent ?? null,
    read: cell('solo', 'Profiles')?.querySelector('.sr-only')?.textContent ?? null, pills: pills('solo').length}
  const one = pills('relay')
  const heights = () => Object.fromEntries(names().map(name => [name, Math.round(row(name).getBoundingClientRect().height * 100) / 100]))
  const before = heights()
  const fit = {relay: fades('relay'), demo: fades('demo')}
  const extra = [1, 2, 3, 4, 5, 6].map(i => ({id: `01900000-0000-7000-8000-00000000e00${i}`, name: `extra-profile-${i}`, icon: '🧩'}))
  window.__mcp.edit = status => {
    const demo = status.servers.find(s => s.name === 'demo')
    return {...status,
      profiles: [...status.profiles.map(p => ({...p, servers: [...new Set([...p.servers, demo.id])]})), ...extra.map(p => ({...p, servers: [demo.id]}))],
      servers: status.servers.map(s => s === demo ? {...s, profiles: [...status.profiles.map(p => p.id), ...extra.map(p => p.id)]} : s)}
  }
  await reread()
  await frames()
  const list = cell('demo', 'Profiles')?.querySelector('[data-profiles]')
  const box = document.querySelector('[data-slot="table-container"]')
  const items = [...(list?.querySelectorAll('li') ?? [])]
  const cellBox = cell('demo', 'Profiles').getBoundingClientRect()
  const tableScroll = box.scrollLeft
  const lastBefore = items.at(-1)?.getBoundingClientRect().left
  const edges = {start: fades('demo')}
  if (list) list.scrollLeft = Math.round((list.scrollWidth - list.clientWidth) / 2)
  await frames()
  edges.middle = fades('demo')
  if (list) list.scrollLeft = list.scrollWidth
  await frames()
  edges.end = fades('demo')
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
  // Scrolled to the end, a tenth profile lands past it; then demo goes back to its own profiles.
  const tenth = {id: '01900000-0000-7000-8000-00000000e010', name: 'extra-profile-10', icon: '🧩'}
  const edit = window.__mcp.edit
  window.__mcp.edit = status => {
    const next = edit(status), demo = next.servers.find(s => s.name === 'demo')
    return {...next, profiles: [...next.profiles, {...tenth, servers: [demo.id]}],
      servers: next.servers.map(s => s === demo ? {...s, profiles: [...s.profiles, tenth.id]} : s)}
  }
  await reread()
  await frames()
  edges.added = fades('demo')
  window.__mcp.edit = status => status
  await reread()
  await frames()
  edges.gone = fades('demo')
  // relay's one pill, in a list squeezed narrower than it.
  const narrow = cell('relay', 'Profiles')?.querySelector('[data-profiles]')
  if (narrow) narrow.style.maxWidth = '2rem'
  await frames()
  fit.squeezed = fades('relay')
  if (narrow) narrow.style.maxWidth = ''
  return JSON.stringify({types, ascending, descending, icons, none, one, before, after, several, fit, edges})
})()
