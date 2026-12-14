// A phone: the page never scrolls sideways, the table does. At its start, middle and end, demo's checkbox, name
// and ⋯ stay in view and on top, on an opaque background; a line marks each edge with columns behind it.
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
        return [key, {inView: left >= view.left - .5 && right <= view.right + .5, onTop: el.contains(hit), opaque: clear(getComputedStyle(el.closest('td')).backgroundColor)}]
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
  await at(0)
  return JSON.stringify({overflow, steps})
})()
