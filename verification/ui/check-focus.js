// Every control in the grid takes focus in turn, forwards then backwards: once focus moves, none lies under its
// row's sticky cells (WCAG 2.4.11). Run at a laptop, a phone and 320 px (1280 px at 400 % zoom).
(async () => {
  const frames = async (n = 2) => { for (let i = 0; i < n; i++) await new Promise(requestAnimationFrame) }
  const box = document.querySelector('[data-slot="table-container"]')
  const stops = [...box.querySelectorAll('button:not(:disabled), [tabindex="0"]')]
    .filter(el => el.tabIndex >= 0 && el.getClientRects().length && !el.closest('[aria-hidden="true"], [inert]'))
  const covered = []
  for (const el of [...stops, ...stops.slice().reverse()]) {
    el.focus()
    await frames()
    const cell = el.closest('td, th'), {left, right} = el.getBoundingClientRect(), view = box.getBoundingClientRect()
    let start = view.left + box.clientLeft, end = start + box.clientWidth
    for (const other of cell.parentElement.cells) {
      if (other === cell || getComputedStyle(other).position !== 'sticky') continue
      const r = other.getBoundingClientRect()
      if (other.cellIndex < cell.cellIndex) start = Math.max(start, r.right); else end = Math.min(end, r.left)
    }
    if (left < start - .5 || right > end + .5)
      covered.push(`${el.getAttribute('aria-label') || el.textContent.trim()} at ${Math.round(left)}-${Math.round(right)}, room ${Math.round(start)}-${Math.round(end)}`)
  }
  return JSON.stringify({width: innerWidth, stops: stops.length, overflow: box.scrollWidth - box.clientWidth, covered})
})()
