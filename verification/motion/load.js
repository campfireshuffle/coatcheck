// First load: every layout shift and long animation frame since navigation, once the grid
// shows and the fonts are in.
(async () => {
  const entries = type => new Promise(resolve => {
    const observer = new PerformanceObserver(list => { observer.disconnect(); resolve(list.getEntries()) })
    observer.observe({type, buffered: true})
    // An empty buffer never calls back; a frame later there is nothing to wait for.
    requestAnimationFrame(() => requestAnimationFrame(() => { observer.disconnect(); resolve(observer.takeRecords()) }))
  })
  await document.fonts.ready
  for (let i = 0; i < 600 && !document.querySelector('[data-group]'); i++) await new Promise(requestAnimationFrame)
  for (let i = 0; i < 12; i++) await new Promise(requestAnimationFrame)
  const shifts = await entries('layout-shift')
  const loafs = await entries('long-animation-frame')
  const describe = node => node instanceof Element ? `${node.tagName.toLowerCase()}[${node.dataset.slot || node.dataset.group || node.className.toString().split(' ')[0]}]` : node?.nodeName
  return {
    shifts: shifts.filter(e => !e.hadRecentInput).map(e => ({value: Number(e.value.toPrecision(2)), sources: e.sources.map(s => describe(s.node))})),
    longFrames: loafs.map(e => Math.round(e.duration)).filter(d => d > 50),
    detail: loafs.filter(e => e.duration > 50).map(e => ({start: Math.round(e.startTime), render: Math.round(e.renderStart - e.startTime), layout: Math.round(e.styleAndLayoutStart - e.startTime), scripts: e.scripts.map(s => `${s.invoker} ${Math.round(s.duration)}`)})),
    fonts: [...document.fonts].filter(f => f.status === 'loaded').map(f => f.family),
  }
})()
