// A save the daemon takes 600 ms to answer, in Add server, New profile and Settings: from the
// click until the dialog has gone (or the save has ended), the submit button and its neighbours
// keep their size and place, while a spinner shows in the button and its label still names it.
(async () => {
  const until = (find, ms = 3000) => new Promise(resolve => {
    const deadline = performance.now() + ms
    const poll = () => {
      const found = find()
      if (found || performance.now() > deadline) resolve(found || null)
      else requestAnimationFrame(poll)
    }
    poll()
  })
  const settle = async () => {
    await new Promise(requestAnimationFrame)
    await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {})))
  }
  const type = (el, value) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, value)
    el.dispatchEvent(new Event('input', {bubbles: true}))
  }
  const dialog = () => document.querySelector('[data-slot="dialog-content"]')
  // Layout boxes, not painted ones: the dialog's own zoom on close is a transform and moves nothing.
  const box = el => el && [el.offsetLeft, el.offsetTop, el.offsetWidth, el.offsetHeight].join(',')
  const watch = async (name, label, open, fill) => {
    open()
    const d = await until(() => document.querySelector('[data-slot="dialog-content"][data-state="open"]'))
    await settle()
    fill(d)
    await new Promise(requestAnimationFrame)
    const submit = d.querySelector('button[type="submit"]')
    const row = [submit, ...submit.parentElement.children].filter((el, i, all) => all.indexOf(el) === i)
    const before = row.map(box)
    const boxes = new Set()
    let spinner = false, named = true
    let answered = Infinity
    window.__mcp.toolDelay = () => { answered = performance.now() + 600; return 600 }
    submit.click()
    // Until the dialog has gone, or (Settings stays open) a moment after the answer.
    while (dialog() === d && performance.now() < answered + 400) {
      boxes.add(row.map(box).join(' '))
      if (submit.querySelector('[data-slot="spinner"]')) {
        spinner = true
        named &&= submit.textContent.trim() === label
      }
      await new Promise(requestAnimationFrame)
    }
    window.__mcp.toolDelay = () => 0
    if (dialog() === d) {
      d.querySelector('[data-slot="dialog-close"]').click()
      await until(() => !dialog())
    }
    await settle()
    return {name, before: before.join(' '), boxes: [...boxes], spinner, named}
  }
  try {
    const results = []
    results.push(await watch('server', 'Add', () => document.querySelector('header [aria-label="Add server"]').click(), d => {
      type(d.querySelector('#name'), 'pending')
      type(d.querySelector('#address'), 'https://pending.example.com/mcp')
    }))
    results.push(await watch('profile', 'Create', () => document.querySelector('[aria-label="New profile"]').click(), d => {
      type(d.querySelector('#profile-name'), 'pending')
    }))
    results.push(await watch('settings', 'Save', () => {
      ;[...document.querySelectorAll('[data-sidebar="menu-button"]')].find(b => b.textContent.trim() === 'Settings').click()
    }, d => type(d.querySelector('#settings-listen'), '127.0.0.1:7778')))
    return JSON.stringify(results)
  } finally {
    window.__mcp.toolDelay = () => 0
  }
})()
