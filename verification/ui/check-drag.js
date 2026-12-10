// Before a real pointer drag: record mutations (answered 204), and say where relay's row is
// grabbed (mid-row, far from the left edge the lifted card starts at) and where the research profile is in the sidebar.
(async () => {
  // Rows may still be gliding to their places after a choice in the sidebar.
  await new Promise(requestAnimationFrame)
  await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {})))
  await new Promise(resolve => setTimeout(resolve, 300))
  window.__sent = []
  const fetch = window.fetch
  window.fetch = (path, options = {}) => {
    if ((options.method ?? 'GET') === 'GET') return fetch(path, options)
    window.__sent.push(`${options.method} ${path}${options.body ? ' ' + options.body : ''}`)
    return Promise.resolve(new Response(null, {status: 204}))
  }
  const center = (el, x) => { const r = el.getBoundingClientRect(); return [Math.round(r.left + Math.min(x, r.width / 2)), Math.round(r.top + r.height / 2)] }
  const relay = document.querySelector('[aria-label="Actions for relay"]').closest('tr')
  return JSON.stringify({from: center(relay, Infinity), to: center(document.querySelector('[data-profile="research"]'), 80)})
})()
