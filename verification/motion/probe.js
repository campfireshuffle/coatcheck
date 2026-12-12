// Drives each interaction from inside the page and measures it: frame intervals, long animation
// frames, layout shifts, and which CSS properties changed from frame to frame.
// Clicks are synthetic, so no shift is excused as a response to input.
(async () => {
  const frame = () => new Promise(requestAnimationFrame)
  const until = (find, ms = 8000) => new Promise(resolve => {
    const deadline = performance.now() + ms
    const poll = () => {
      const found = find()
      if (found || performance.now() > deadline) resolve(found || null)
      else requestAnimationFrame(poll)
    }
    poll()
  })
  const press = (el, key) => el.dispatchEvent(new KeyboardEvent('keydown', {key, bubbles: true, cancelable: true}))
  const type = (el, value) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, value)
    el.dispatchEvent(new Event('input', {bubbles: true}))
  }
  const name = el => {
    if (!(el instanceof Element)) return el?.nodeName ?? '?'
    const tag = el.tagName.toLowerCase()
    const hint = el.dataset.row || el.dataset.group || el.dataset.slot || el.getAttribute('aria-label') || el.className.toString().split(' ')[0]
    return hint ? `${tag}[${hint}]` : tag
  }
  const rect = r => `${+r.x.toFixed(2)},${+r.y.toFixed(2)} ${+r.width.toFixed(2)}x${+r.height.toFixed(2)}`
  const inline = text => {
    const probe = document.createElement('div')
    probe.style.cssText = text ?? ''
    return Object.fromEntries([...probe.style].map(p => [p, probe.style.getPropertyValue(p)]))
  }
  const animatedProps = animation => {
    if (animation instanceof CSSTransition) return [animation.transitionProperty]
    return [...new Set((animation.effect?.getKeyframes() ?? []).flatMap(k => Object.keys(k)))]
      .filter(p => !['offset', 'computedOffset', 'easing', 'composite'].includes(p))
      .map(p => p.replace(/[A-Z]/g, c => `-${c.toLowerCase()}`))
  }

  // Starts measuring; the returned function waits for the page to rest, then stops.
  const watch = () => {
    const frames = []
    const shifts = []
    const loafs = []
    const changes = new Map() // element + property -> frames it changed in
    const animated = new Map() // property -> elements an animation drove it on
    const declared = new Map() // property -> elements a running animation names it on
    const durations = new Map() // property -> longest motion on it, in ms
    const lasted = (prop, ms) => durations.set(prop, Math.max(durations.get(prop) ?? 0, Math.round(ms)))
    let current = 0
    let lastChange = 0
    const shiftObserver = new PerformanceObserver(list => shifts.push(...list.getEntries()))
    shiftObserver.observe({type: 'layout-shift'})
    const loafObserver = new PerformanceObserver(list => loafs.push(...list.getEntries()))
    loafObserver.observe({type: 'long-animation-frame'})
    const styles = new MutationObserver(records => {
      for (const record of records) {
        const before = inline(record.oldValue)
        const after = inline(record.target.getAttribute('style'))
        for (const prop of new Set([...Object.keys(before), ...Object.keys(after)])) {
          if (before[prop] === after[prop] || prop.startsWith('--') || prop === 'will-change') continue
          const key = `${name(record.target)} ${prop}`
          if (!changes.has(key)) changes.set(key, {el: record.target, prop, frames: new Set(), values: new Set(), times: []})
          const change = changes.get(key)
          change.values.add(before[prop] ?? '').add(after[prop] ?? '')
          change.frames.add(current)
          change.times.push(performance.now())
          lastChange = current
        }
      }
    })
    styles.observe(document.body, {subtree: true, attributes: true, attributeFilter: ['style'], attributeOldValue: true})
    let running = true
    const tick = now => {
      frames.push(now)
      current++
      const live = document.getAnimations().filter(a => a.playState === 'running')
      if (live.length) lastChange = current
      // An animation's property moves only if its computed value differs from frame to frame.
      for (const animation of live) {
        const target = animation.effect?.target
        // A closing popover follows its anchor while it fades; it is already leaving.
        if (!(target instanceof Element) || target.matches('[data-state="closed"]')) continue
        const style = getComputedStyle(target)
        const {activeDuration} = animation.effect.getComputedTiming()
        for (const prop of animatedProps(animation)) {
          lasted(prop, activeDuration)
          // Declaring a box property is motion on it, even where a table row cannot show it.
          if (!prop.startsWith('--')) {
            if (!declared.has(prop)) declared.set(prop, new Set())
            declared.get(prop).add(name(target))
          }
          const key = `${name(target)} ${prop}`
          if (!changes.has(key)) changes.set(key, {el: target, prop, frames: new Set(), values: new Set(), times: []})
          const change = changes.get(key)
          const value = style.getPropertyValue(prop)
          if (!change.values.has(value)) change.frames.add(current)
          change.values.add(value)
        }
      }
      if (running) requestAnimationFrame(tick)
    }
    requestAnimationFrame(tick)
    const started = performance.now()
    return async () => {
      // At rest: twelve frames with no animation and no style change, or four seconds.
      await until(() => current - lastChange >= 12, 4000)
      running = false
      await frame()
      shifts.push(...shiftObserver.takeRecords())
      loafs.push(...loafObserver.takeRecords())
      shiftObserver.disconnect()
      loafObserver.disconnect()
      styles.disconnect()
      const intervals = frames.slice(1).map((t, i) => t - frames[i]).sort((a, b) => a - b)
      for (const {prop, el, frames: seen, values, times} of changes.values()) {
        // Set, or set and cleared, is not motion; a value stepped through three or more is.
        if (seen.size >= 3 && values.size >= 3) {
          if (!animated.has(prop)) animated.set(prop, new Set())
          animated.get(prop).add(name(el))
          // A script stepping a style lasts from its first step to its last.
          if (times.length) lasted(prop, times.at(-1) - times[0])
        }
      }
      return {
        ms: Math.round(performance.now() - started),
        frames: frames.length,
        maxFrame: Math.round(intervals.at(-1) ?? 0),
        // A frame a 60 Hz display had to skip.
        dropped: intervals.filter(t => t > 25).length,
        p95Frame: Math.round(intervals[Math.floor(intervals.length * 0.95)] ?? 0),
        longFrames: loafs.map(e => Math.round(e.duration)).filter(d => d > 50),
        shifts: shifts.filter(e => !e.hadRecentInput)
          .map(e => ({value: Number(e.value.toPrecision(2)), sources: e.sources.map(s => `${name(s.node)} ${rect(s.previousRect)}→${rect(s.currentRect)}`)})),
        properties: Object.fromEntries([...animated].map(([prop, els]) => [prop, [...els].slice(0, 4)])),
        declared: Object.fromEntries([...declared].map(([prop, els]) => [prop, [...els].slice(0, 4)])),
        durations: Object.fromEntries(durations),
      }
    }
  }
  const results = {}
  // A row that stays on screen keeps its element, so it can glide; a rebuilt one only reappears.
  const rowElements = () => new Map([...document.querySelectorAll('[data-row]')].map(el => [el.dataset.row, el]))
  const measure = async (label, act) => {
    const before = rowElements()
    const stop = watch()
    let missing = false
    try {
      missing = (await act()) === false
    } catch (e) {
      results[label] = {error: String(e)}
      await stop()
      return
    }
    if (missing) {
      results[label] = {missing: true}
      return
    }
    results[label] = await stop()
    results[label].replaced = [...rowElements()].filter(([id, el]) => before.has(id) && before.get(id) !== el).length
  }

  const openMenu = async trigger => {
    trigger.focus()
    press(trigger, 'Enter')
    return until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
  }
  const gone = find => until(() => !find())
  const menuItem = (menu, text) => [...menu.querySelectorAll('[role^="menuitem"]')].find(el => el.textContent.trim() === text)
  const row = id => document.querySelector(`[data-row="${id}"]`)
  const dialog = () => document.querySelector('[data-slot="dialog-content"][data-state="open"]')
  const closeDialog = async () => {
    dialog().querySelector('[data-slot="dialog-close"]').click()
    await gone(() => document.querySelector('[data-slot="dialog-content"]'))
  }
  const idle = async () => { await watch()() }

  // Choosing a sidebar item shows its list at once.
  const choose = async label => {
    const item = document.querySelector(`[data-profile="${label}"] [data-sidebar="menu-button"]`) ??
      [...document.querySelectorAll('[data-sidebar="menu-button"]')].find(b => b.textContent.trim().startsWith(label))
    item.click()
    await until(() => document.querySelector('[data-title]')?.textContent.trim() === (label === 'All servers' ? 'All servers' : label))
  }
  await idle()
  for (const to of ['example', 'All servers']) await measure(`select ${to}`, () => choose(to))
  // Clicking through every item quickly: each list replaces the last at once, and no row glides across it.
  await measure('select every item', async () => {
    for (const to of ['No profile', 'example', 'work', 'research', 'All servers', 'work', 'All servers']) {
      await choose(to)
      await frame()
      await frame()
    }
  })

  const sortButton = () => [...document.querySelectorAll('thead button')].find(b => b.textContent.trim() === 'Name')
  await measure('sort', async () => {
    const button = sortButton()
    if (!button) return false
    button.click()
    await until(() => button.closest('th').getAttribute('aria-sort') === 'descending')
  })
  await measure('sort back', async () => {
    const button = sortButton()
    if (!button) return false
    button.click()
    await until(() => button.closest('th').getAttribute('aria-sort') === 'ascending')
  })

  // The action bar comes in under the rows and leaves again; nothing above it moves.
  await measure('select rows', async () => {
    const all = document.querySelector('[aria-label="Select all"]')
    if (!all) return false
    all.click()
    await until(() => document.querySelector('[data-bar]'))
  })
  await measure('clear selection', async () => {
    const clear = document.querySelector('[aria-label="Clear selection"]')
    if (!clear) return false
    clear.click()
    await gone(() => document.querySelector('[data-bar]'))
  })

  await measure('dialog open', async () => {
    document.querySelector('header [aria-label="Add server"]').click()
    await until(dialog)
  })
  await idle()
  // The dialog's top edge stays put while it grows: switching to stdio, then adding a variable.
  const top = () => +dialog().getBoundingClientRect().top.toFixed(1)
  const tops = [top()]
  ;[...dialog().querySelectorAll('[role="radio"]')].find(el => el.textContent.trim() === 'stdio').click()
  await until(() => dialog().querySelector('#cwd'))
  await idle()
  tops.push(top())
  ;[...dialog().querySelectorAll('button')].find(b => b.textContent.trim() === 'Add variable').click()
  await until(() => dialog().querySelector('[data-env]'))
  await idle()
  tops.push(top())
  results['dialog grow'] = {tops}
  await measure('dialog close', closeDialog)

  await choose('research')
  await idle()
  document.querySelector('header [aria-label="Add server"]').click()
  await until(dialog)
  await idle()
  type(dialog().querySelector('#name'), 'zeta')
  type(dialog().querySelector('#address'), 'https://zeta.example.com/mcp')
  await measure('add row', async () => {
    dialog().querySelector('button[type="submit"]').click()
    await until(() => [...document.querySelectorAll('[data-row]')].find(tr => tr.textContent.includes('zeta')))
  })

  const alpha = '01900000-0000-7000-8000-00000000c000'
  await choose('All servers')
  // A toast that times out mid-measure restacks the others; start with none.
  await gone(() => document.querySelector('[data-sonner-toast]'))
  await idle()
  await measure('remove and undo', async () => {
    const menu = await openMenu(row(alpha).querySelector('[aria-label^="Actions for alpha"]'))
    menuItem(menu, 'Delete').click()
    await gone(() => row(alpha))
    const undo = await until(() => [...document.querySelectorAll('[data-sonner-toast] button')].find(b => b.textContent.trim() === 'Undo'))
    undo.click()
    await until(() => row(alpha))
  })

  await measure('sign-in state', async () => {
    await fetch('/mock/sign-in/01900000-0000-7000-8000-00000000c000', {method: 'POST'})
    await until(() => row(alpha)?.querySelector('[data-status="signedIn"]'), 8000)
  })

  // Untag in work: alpha leaves work's list, and the rows below glide up.
  await choose('work')
  await idle()
  await measure('untag', async () => {
    const menu = await openMenu(row(alpha).querySelector('[aria-label="Actions for alpha"]'))
    const sub = menu.querySelector('[data-slot="dropdown-menu-sub-trigger"]')
    sub.focus()
    press(sub, 'ArrowRight')
    const tags = await until(() => document.querySelector('[data-slot="dropdown-menu-sub-content"][data-state="open"]'))
    const work = [...tags.querySelectorAll('[role="menuitemcheckbox"]')].find(el => el.textContent.trim().endsWith('work'))
    work.focus()
    press(work, 'Enter')
    await gone(() => row(alpha))
    press(document.querySelector('[data-slot="dropdown-menu-sub-content"]') ?? document.body, 'Escape')
    await gone(() => document.querySelector('[data-slot="dropdown-menu-content"]'))
  })
  return results
})()
