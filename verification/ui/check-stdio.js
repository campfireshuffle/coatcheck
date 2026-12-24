// stdio servers: memory runs, broken keeps exiting and slow is being checked. Each row shows its command and its state,
// and team's reason stacks its skipped skills;
// Add server takes a command, variables and a folder; an empty command and the daemon's reasons show under their fields;
// Edit memory starts from what it has; Duplicate names it alone. It ends with Add server open
// on stdio with one variable, for the accessibility rules and the screenshots.
(async () => {
  const sent = window.__mcp.sent = []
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
  const press = (el, key) => el.dispatchEvent(new KeyboardEvent('keydown', {key, bubbles: true, cancelable: true}))
  const type = (el, value) => {
    if (!el) return
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, value)
    el.dispatchEvent(new Event('input', {bubbles: true}))
  }
  const dialog = () => document.querySelector('[data-slot="dialog-content"]')
  const closed = async () => { await until(() => !dialog()); await settle() }
  const button = text => [...(dialog()?.querySelectorAll('button') ?? [])].find(b => b.textContent.trim() === text)
  const fieldOf = el => el?.closest('[data-slot="field"]')
  const errorIn = field => field?.querySelector('[data-slot="field-error"]')?.textContent.trim() ?? null
  const errors = () => ({
    address: errorIn(fieldOf(dialog()?.querySelector('#address'))),
    env: errorIn(fieldOf(dialog()?.querySelector('[aria-labelledby="env-label"]'))),
    cwd: errorIn(fieldOf(dialog()?.querySelector('#cwd'))),
  })
  const envRows = () => [...(dialog()?.querySelectorAll('[data-env]') ?? [])].map(row => [...row.querySelectorAll('input')])
  const submit = async () => {
    const before = JSON.stringify(errors())
    dialog()?.querySelector('button[type="submit"]')?.click()
    await until(() => !dialog() || JSON.stringify(errors()) !== before || sent.length)
    await settle()
  }
  const openAdd = async () => {
    document.querySelector('header [aria-label="Add server"]')?.click()
    await until(() => dialog()?.querySelector('#name'))
    await settle()
    ;[...dialog().querySelectorAll('[role="radio"]')].find(el => el.textContent.trim() === 'stdio')?.click()
    await until(() => dialog()?.querySelector('#cwd'))
  }
  const rowMenu = async (name, text) => {
    const trigger = document.querySelector(`[aria-label="Actions for ${name}"]`)
    if (!trigger) return
    trigger.focus()
    press(trigger, 'Enter')
    const menu = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
    await settle()
    ;[...(menu?.querySelectorAll('[role="menuitem"]') ?? [])].find(el => el.textContent.trim() === text)?.click()
  }
  const body = call => call ? JSON.parse(call.slice(call.indexOf(' ') + 1)) : null

  // 1. The rows.
  const rows = Object.fromEntries(['memory', 'broken', 'slow', 'solo'].map(name => {
    const row = document.querySelector(`[aria-label="Actions for ${name}"]`)?.closest('tr')
    const status = row?.querySelector('[data-status]')
    const icon = row?.querySelector('[data-type]')
    return [name, {type: icon?.getAttribute('aria-label') ?? null, icon: icon?.textContent || (icon?.querySelector('svg') ? 'glyph' : null),
      source: row?.querySelector('[data-source]')?.textContent ?? null,
      status: status && `${status.dataset.status} | ${status.getAttribute('aria-label')} | ${status.getAttribute('aria-description') ?? ''}`}]
  }))

  // The skipped skills' reasons under the pointer: one line each, stacked. The pointer comes from outside the page
  // and goes back to the body: React's enter and leave events come from pointerover and pointerout.
  const team = document.querySelector('[aria-label="Actions for team"]')?.closest('tr')?.querySelector('[data-status]')
  team?.dispatchEvent(new PointerEvent('pointerover', {bubbles: true, pointerType: 'mouse'}))
  const tip = await until(() => document.querySelector('[data-reason]'))
  const lines = [...(tip?.querySelectorAll('p') ?? [])].map(p => ({text: p.textContent, left: Math.round(p.getBoundingClientRect().left), top: Math.round(p.getBoundingClientRect().top)}))
  const skipped = {lines: lines.map(l => l.text),
    stacked: lines.length > 1 && lines.every((l, i) => l.left === lines[0].left && (i === 0 || l.top > lines[i - 1].top))}
  team?.dispatchEvent(new PointerEvent('pointerout', {bubbles: true, pointerType: 'mouse', relatedTarget: document.body}))
  skipped.left = Boolean(await until(() => !document.querySelector('[data-reason]')))

  // 2. Add a command: each field says what is wrong with it, then one set_server.
  await openAdd()
  const types = [...dialog().querySelectorAll('[role="radio"]')].map(el => el.textContent.trim())
  const label = dialog().querySelector('label[for="address"]')?.textContent ?? null
  type(dialog()?.querySelector('#name'), 'time')
  // No command: the form says so itself and sends nothing.
  await submit()
  const noCommand = errors()
  const noCommandSent = [...sent]
  type(dialog()?.querySelector('#address'), 'uvx mcp-server-time')
  button('Add variable')?.click()
  await until(() => envRows().length === 1)
  const newRowFocus = document.activeElement?.getAttribute('aria-label') ?? null
  type(envRows()[0]?.[0], '1X')
  type(envRows()[0]?.[1], 'UTC')
  window.__mcp.fail = {text: '"1X" is not a variable name', field: 'env'}
  await submit()
  const badName = errors()
  window.__mcp.fail = null
  sent.length = 0
  type(envRows()[0]?.[0], 'TZ')
  button('Add variable')?.click()
  await until(() => envRows().length === 2)
  type(envRows()[1]?.[0], 'TZ')
  type(envRows()[1]?.[1], 'GMT')
  await submit()
  const twice = errors()
  const twiceSent = [...sent]
  dialog()?.querySelectorAll('[aria-label="Remove TZ"]')[1]?.click()
  await until(() => envRows().length === 1)
  type(dialog()?.querySelector('#cwd'), 'work')
  window.__mcp.fail = {text: 'cwd must be absolute or under ~/', field: 'cwd'}
  await submit()
  const badCwd = errors()
  window.__mcp.fail = null
  sent.length = 0
  type(dialog()?.querySelector('#cwd'), '~/work')
  await submit()
  const added = body(sent.find(call => call.startsWith('set_server ')))
  await closed()

  // 3. The daemon's reason about a variable shows under the variables.
  await openAdd()
  type(dialog()?.querySelector('#name'), 'q')
  type(dialog()?.querySelector('#address'), 'x')
  window.__mcp.fail = {text: '"X-Y" is not a variable name', field: 'env'}
  await submit()
  const refused = errors()
  window.__mcp.fail = {text: "unquoted |: run it with sh -c '…'", field: 'command'}
  await submit()
  const refusedCommand = errors()
  window.__mcp.fail = null
  dialog()?.querySelector('[data-slot="dialog-close"]')?.click()
  await closed()

  // 4. Edit memory: it opens on what it has; one variable removed, one changed.
  sent.length = 0
  await rowMenu('memory', 'Edit…')
  await until(() => dialog()?.querySelector('#cwd'))
  await settle()
  const opened = {
    type: dialog()?.querySelector('[role="radio"][aria-checked="true"]')?.textContent.trim() ?? null,
    command: dialog()?.querySelector('#address')?.value ?? null,
    env: envRows().map(([name, value]) => `${name.value}=${value.value}`),
    cwd: dialog()?.querySelector('#cwd')?.value ?? null,
  }
  dialog()?.querySelector('[aria-label="Remove DEBUG"]')?.click()
  await until(() => envRows().length === 1)
  type(envRows()[0]?.[1], 'y')
  await submit()
  const edited = body(sent.find(call => call.startsWith('set_server ')))
  const editCalls = sent.length
  await closed()

  // 5. Duplicate memory.
  sent.length = 0
  await rowMenu('memory', 'Duplicate')
  await until(() => sent.length)
  const duplicated = [...sent]
  await until(() => !document.querySelector('[data-slot="dropdown-menu-content"]'))
  await settle()

  // 6. Left open: stdio with one variable.
  await openAdd()
  type(dialog()?.querySelector('#name'), 'memory-2')
  type(dialog()?.querySelector('#address'), 'npx -y @modelcontextprotocol/server-memory')
  button('Add variable')?.click()
  await until(() => envRows().length === 1)
  type(envRows()[0]?.[0], 'MEMORY_FILE_PATH')
  type(envRows()[0]?.[1], '~/memory.json')
  await settle()
  // Every control of the stdio form: its smallest side, an input group's for its input.
  const sizes = Object.fromEntries([...dialog().querySelectorAll('button, input:not([type=hidden], [type=radio], [aria-hidden=true])')].map(el => {
    const {width, height} = (el.closest('[data-slot="input-group"]') ?? el).getBoundingClientRect()
    return [el.getAttribute('aria-label') || el.id || el.textContent.trim(), Math.round(Math.min(width, height) * 100) / 100]
  }))
  const overflow = dialog().scrollWidth - dialog().clientWidth

  return JSON.stringify({rows, skipped, types, label, noCommand, noCommandSent, newRowFocus, badName, twice, twiceSent, badCwd, added, refused, refusedCommand, opened, edited, editCalls, duplicated, sizes, overflow})
})()
