// The grid's layers. With 44 more servers, so the list is taller than the window, and demo selected: at the top,
// middle and end of the page, each scrolled to the table's start, middle and end, the action bar and every
// control in it are on top of the rows (sticky cells included). Then with no servers, the list's message lies
// inside the part of the table on screen, at the table's start and end.
// Each step reads the page once what it waits for has happened: a status read the check asks for, or a click.
// A read that does not land throws, so the harness fails rather than a property.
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
    throw new Error('check-cover: no query client under the React root')
  })()
  // A status read now, as for a change made elsewhere; resolves once the page shows it.
  const reread = async () => {
    const before = client.getQueryState(['status'])?.dataUpdateCount
    await client.refetchQueries({queryKey: ['status']}, {throwOnError: true})
    if (client.getQueryState(['status'])?.dataUpdateCount === before) throw new Error('check-cover: the status read it asked for did not land')
    await rendered()
  }
  const box = () => document.querySelector('[data-slot="table-container"]')
  const id = n => `01900000-0000-7000-8000-00000000d${String(n).padStart(3, '0')}`
  window.__mcp.edit = status => ({...status, servers: [...status.servers, ...Array.from({length: 44}, (_, n) => ({
    id: id(n), name: `extra-${String(n).padStart(2, '0')}`, icon: 'auto', url: `https://extra${n}.example.com/mcp`,
    endpoint: `${location.origin}/v1/mcp/extra-${n}`, profiles: [], signedIn: false}))]})
  await reread()
  const rows = document.querySelectorAll('tbody [data-row]').length
  document.querySelector('[aria-label="Select demo"]')?.click()
  await rendered()
  await frames()
  const bar = document.querySelector('[data-bar]')
  await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {})))
  const covered = []
  const page = bar?.closest('[data-slot="sidebar-inset"]')
  const tall = page ? page.scrollHeight - page.clientHeight : 0
  if (bar && page) {
    const room = box().scrollWidth - box().clientWidth
    for (const y of [0, Math.round(tall / 2), tall]) for (const x of [0, Math.round(room / 2), room]) {
      page.scrollTop = y
      box().scrollLeft = x
      await frames()
      for (const el of [bar, ...bar.children]) {
        if (el.matches('[data-slot="separator"]')) continue
        const {left, top, right, bottom} = el.getBoundingClientRect(), mx = (left + right) / 2, my = (top + bottom) / 2
        // A disabled button lets the pointer through to the bar; it must still reach the bar.
        const own = el.disabled ? bar : el
        const hits = [[left + 2, my], [right - 2, my], [mx, top + 2], [mx, bottom - 2]].every(([px, py]) => own.contains(document.elementFromPoint(px, py)))
        if (!hits) covered.push(`${el.getAttribute('aria-label') || el.textContent.trim()} at page ${y}, table ${x}`)
      }
    }
  }
  // No servers at all.
  window.__mcp.edit = status => ({...status, servers: []})
  await reread()
  const message = [...(box()?.querySelectorAll('td') ?? [])].find(td => td.textContent.trim().startsWith('No servers'))
  await frames()
  const empty = []
  for (const at of ['start', 'end']) {
    const scroller = box()
    scroller.scrollLeft = at === 'start' ? 0 : scroller.scrollWidth
    await frames()
    const range = document.createRange()
    const text = message && document.createTreeWalker(message, NodeFilter.SHOW_TEXT).nextNode()
    if (!text) { empty.push(null); continue }
    range.selectNodeContents(text)
    const t = range.getBoundingClientRect(), view = scroller.getBoundingClientRect(), from = view.left + scroller.clientLeft
    empty.push({at, inside: t.left >= from - .5 && t.right <= from + scroller.clientWidth + .5, text: [Math.round(t.left), Math.round(t.right)], view: [Math.round(from), Math.round(from + scroller.clientWidth)]})
  }
  window.__mcp.edit = status => status
  return JSON.stringify({rows, bar: Boolean(bar), tall, covered, empty})
})()
