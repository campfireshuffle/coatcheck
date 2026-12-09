// Before a real pointer drag: record mutations (answered 204), and say where relay's row is
// grabbed and where the research group's header is.
(() => {
  window.__sent = []
  const fetch = window.fetch
  window.fetch = (path, options = {}) => {
    if ((options.method ?? 'GET') === 'GET') return fetch(path, options)
    window.__sent.push(`${options.method} ${path}${options.body ? ' ' + options.body : ''}`)
    return Promise.resolve(new Response(null, {status: 204}))
  }
  const center = el => { const r = el.getBoundingClientRect(); return [Math.round(r.left + Math.min(80, r.width / 2)), Math.round(r.top + r.height / 2)] }
  const relay = document.querySelector('[aria-label="Actions for relay"]').closest('tr').querySelector('td')
  relay.scrollIntoView({block: 'center'})
  return JSON.stringify({from: center(relay), to: center(document.querySelector('[data-group="research"]'))})
})()
