// Every control in the grid's cells takes focus in turn, forwards then backwards: once focus moves, none lies
// under its row's sticky cells (WCAG 2.4.11). Run at a laptop, a phone and 320 px (1280 px at 400 % zoom).
// A tab stop outside every cell (a whole row made focusable) has no room to judge: it is listed under outside,
// and drag-a11y fails on it. Whatever the page shows, this returns its findings; it throws only on a page without focus.
// kept says the grid is the one run.sh's resize steps marked, so a resize that remounted it is not taken for one that did not.
(async () => {
  // A page without focus gets no focus events, so the grid cannot reveal what takes focus: that is the harness's fault.
  if (!document.hasFocus()) throw new Error('check-focus: the page does not have focus')
  const frames = async (n = 2) => { for (let i = 0; i < n; i++) await new Promise(requestAnimationFrame) }
  const box = document.querySelector('[data-slot="table-container"]')
  const name = el => el.getAttribute('aria-label') || el.textContent.trim().slice(0, 40)
  if (!box) return JSON.stringify({width: innerWidth, stops: 0, overflow: 0, covered: [], outside: [], kept: false})
  const focusable = [...box.querySelectorAll('button:not(:disabled), [tabindex="0"]')]
    .filter(el => el.tabIndex >= 0 && el.getClientRects().length && !el.closest('[aria-hidden="true"], [inert]'))
  const stops = focusable.filter(el => el.closest('td, th'))
  const outside = focusable.filter(el => !el.closest('td, th')).map(el => `${el.tagName} ${name(el)}`)
  // The room between the sticky cells of the control's own row, in page coordinates.
  const room = cell => {
    const view = box.getBoundingClientRect()
    let start = view.left + box.clientLeft, end = start + box.clientWidth
    for (const other of cell.parentElement.cells) {
      if (other === cell || getComputedStyle(other).position !== 'sticky') continue
      const r = other.getBoundingClientRect()
      if (other.cellIndex < cell.cellIndex) start = Math.max(start, r.right); else end = Math.min(end, r.left)
    }
    return [start, end]
  }
  const covered = []
  for (const el of [...stops, ...stops.slice().reverse()]) {
    el.focus()
    await frames()
    const [start, end] = room(el.closest('td, th')), {left, right} = el.getBoundingClientRect()
    if (left < start - .5 || right > end + .5)
      covered.push(`${name(el)} at ${Math.round(left)}-${Math.round(right)}, room ${Math.round(start)}-${Math.round(end)}`)
  }
  return JSON.stringify({width: innerWidth, stops: stops.length, overflow: box.scrollWidth - box.clientWidth, covered, outside, kept: box.__kept === true})
})()
