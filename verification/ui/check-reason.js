// A status's reason by keyboard, step by step: run once to define window.__reason, then call its steps between real
// key presses. Each step decides on events and the page's state (a scroll, a new description, the bubble), never on time.
//   arm(name, end): watch name's status dot (its data-state, the grid's sideways scrolls), focus name's checkbox and,
//     with end, scroll the grid to its end first. A real Tab then lands on the dot.
//   held(): once the scroll focus caused has ended and the bubble is open, scroll the grid a pixel more and, once
//     that scroll has ended and the page has handled it, where focus is and the reason shown; states lists the dot's
//     data-state since arm, so a reason that opened and closed shows "closed".
//   change(name, fields, done): answer status with name's fields changed, as if it changed elsewhere; wait for done(row).
//   read(open): where focus is and the reason shown, once a closing bubble has gone and, with open, a bubble has opened.
;(() => {
  const frames = async (n = 2) => { for (let i = 0; i < n; i++) await new Promise(requestAnimationFrame) }
  const until = async (find, n = 120) => { for (let i = 0; i < n && !find(); i++) await frames(1); return Boolean(find()) }
  const row = name => document.querySelector(`[aria-label="Actions for ${name}"]`)?.closest('tr')
  const box = () => document.querySelector('[data-slot="table-container"]')
  const shown = () => [...document.querySelectorAll('[data-reason]')]
  // Each open bubble's lines: its paragraphs, or its text.
  const lines = () => shown().filter(el => el.dataset.state !== 'closed').flatMap(el => {
    const parts = [...el.querySelectorAll('p')]
    return (parts.length ? parts : [el]).map(part => part.textContent.trim())
  })
  const focus = () => {
    const el = document.activeElement
    return el?.matches('[data-status]') ? `${el.closest('tr')?.querySelector('.font-name')?.textContent.trim()} ${el.dataset.status}`
      : el?.getAttribute('aria-label') ?? el?.tagName
  }
  // Resolves at box's next scrollend, a scroll's last event: a scroll of the box and its handlers are done.
  const ended = () => new Promise(resolve => box().addEventListener('scrollend', resolve, {once: true}))
  // A scroll that never comes gives up after 120 frames, for the assertions to report.
  const most = scroll => Promise.race([scroll, frames(120)])
  // Resolves after the tasks already queued, such as React's render of a state a scroll handler set.
  const queued = () => new Promise(resolve => {
    const channel = new MessageChannel()
    channel.port1.onmessage = resolve
    channel.port2.postMessage(null)
  })
  const log = {states: [], scrolls: 0, focused: null}
  window.__reason = {
    async arm(name, end) {
      const dot = row(name)?.querySelector('[data-status]')
      if (!dot) return null
      new MutationObserver(() => log.states.push(dot.dataset.state ?? 'none')).observe(dot, {attributes: true, attributeFilter: ['data-state']})
      row(name).scrollIntoView({block: 'center'})
      row(name).querySelector('[role=checkbox]').focus()
      if (end) {
        const done = ended()
        box().scrollLeft = box().scrollWidth
        await most(done)
      }
      await frames()
      box().addEventListener('scroll', () => log.scrolls++)
      log.focused = ended()
      log.states.length = 0
      return box().scrollLeft
    },
    async held() {
      await most(log.focused)
      await until(() => lines().length)
      const scrolls = log.scrolls
      const done = ended()
      box().scrollLeft += box().scrollLeft ? -1 : 1
      await most(done)
      await queued()
      await frames()
      return JSON.stringify({focus: focus(), scrolls, states: log.states, reason: lines()})
    },
    async change(name, fields, done) {
      window.__mcp.edit = status => ({...status, servers: status.servers.map(s => s.name === name ? {...s, ...fields} : s)})
      window.dispatchEvent(new Event('visibilitychange'))
      return until(() => row(name) && done(row(name)), 600)
    },
    async read(open) {
      await frames()
      await until(() => !document.querySelector('[data-reason][data-state="closed"]') && (!open || lines().length))
      await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {})))
      return JSON.stringify({focus: focus(), reason: lines()})
    },
  }
})()
