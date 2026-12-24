// A phone: the page never scrolls sideways, the table does. At its start, middle and end, demo's checkbox, name
// and ⋯ stay in view and on top, on an opaque background, inside their own cells (so the room's edge takes no tap
// meant for them, nor they one meant for the room); a line marks each edge with columns behind it.
// Unscrolled, its status shows too.
(async () => {
  const frames = async (n = 2) => { for (let i = 0; i < n; i++) await new Promise(requestAnimationFrame) }
  const box = document.querySelector('[data-slot="table-container"]')
  const row = document.querySelector('[aria-label="Actions for demo"]')?.closest('tr')
  const parts = {select: row?.querySelector('[aria-label="Select demo"]'), name: row?.querySelector('.font-name'), actions: row?.querySelector('[aria-label="Actions for demo"]')}
  const clear = color => color !== 'rgba(0, 0, 0, 0)' && !/\/ 0?\.\d+\)$/.test(color)
  const line = el => el ? getComputedStyle(el).boxShadow.includes('inset') : null
  const read = () => {
    const view = box.getBoundingClientRect()
    return {
      start: box.hasAttribute('data-scrolled-start'),
      end: box.hasAttribute('data-scrolled-end'),
      nameLine: line(parts.name?.closest('td')),
      actionsLine: line(parts.actions?.closest('td')),
      parts: Object.fromEntries(Object.entries(parts).map(([key, el]) => {
        if (!el) return [key, null]
        const {left, right, top, bottom} = el.getBoundingClientRect()
        const hit = document.elementFromPoint((left + right) / 2, (top + bottom) / 2)
        const cell = el.closest('td').getBoundingClientRect()
        return [key, {inView: left >= view.left - .5 && right <= view.right + .5, onTop: el.contains(hit), opaque: clear(getComputedStyle(el.closest('td')).backgroundColor),
          inCell: left >= cell.left - .5 && right <= cell.right + .5}]
      })),
    }
  }
  const at = async left => {
    box.scrollLeft = left
    await frames()
    return read()
  }
  const room = box.scrollWidth - box.clientWidth
  const overflow = {page: document.scrollingElement.scrollWidth - innerWidth, table: room}
  const steps = {start: await at(0), middle: await at(Math.round(room / 2)), end: await at(room)}
  // Unscrolled, demo's status (its Sign in) shows beside its name.
  await at(0)
  const signIn = row?.querySelector('[aria-label="Sign in to demo"]')
  const view = box.getBoundingClientRect(), rect = signIn?.getBoundingClientRect()
  const status = rect ? {inView: rect.left >= view.left - .5 && rect.right <= view.right + .5,
    onTop: signIn.contains(document.elementFromPoint((rect.left + rect.right) / 2, (rect.top + rect.bottom) / 2))} : null
  return JSON.stringify({overflow, steps, status})
})()
