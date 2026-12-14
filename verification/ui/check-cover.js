// The grid's layers. With 44 more servers, so the list is taller than the window, and demo selected: at the top,
// middle and end of the page, each scrolled to the table's start, middle and end, the action bar and every
// control in it are on top of the rows (sticky cells included). Then with no servers, the list's message lies
// inside the part of the table on screen, at the table's start and end.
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
  const box = () => document.querySelector('[data-slot="table-container"]')
  const id = n => `01900000-0000-7000-8000-00000000d${String(n).padStart(3, '0')}`
  window.__mcp.edit = status => ({...status, servers: [...status.servers, ...Array.from({length: 44}, (_, n) => ({
    id: id(n), name: `extra-${String(n).padStart(2, '0')}`, icon: 'auto', url: `https://extra${n}.example.com/mcp`,
    endpoint: `${location.origin}/v1/mcp/extra-${n}`, profiles: [], signedIn: false}))]})
  reread()
  const rows = (await until(() => document.querySelectorAll('tbody [data-row]').length >= 48 && document.querySelectorAll('tbody [data-row]').length)) ?? 0
  document.querySelector('[aria-label="Select demo"]')?.click()
  const bar = await until(() => document.querySelector('[data-bar]'))
  await frames()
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
  reread()
  const message = await until(() => [...(box()?.querySelectorAll('td') ?? [])].find(td => td.textContent.trim().startsWith('No servers')))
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
