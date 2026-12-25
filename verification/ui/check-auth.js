// URL servers at each sign-in state (run.sh's signin fixture). Each row shows its status word; Sign in on a row whose
// sign-in needs a change opens the server dialog at the field that gives it (focused, or on touch marked), with why, and
// sends nothing. Edit acme
// shows its sign-in fields and its secret only as set; a secret typed in is sent once and never lands in the page,
// the URL, storage or the console; Clear clears it; API key replaces the OAuth fields; a refused field unfolds and
// takes focus. It ends with Edit acme open, Sign-in and Advanced unfolded, for how it fits this viewport, the
// accessibility rules and the screenshots.
(async () => {
  const sent = window.__mcp.sent = []
  const logged = []
  for (const level of ['log', 'info', 'warn', 'error', 'debug']) {
    const original = console[level]
    // Objects as JSON, so a secret inside one shows.
    const line = args => args.map(arg => { try { return typeof arg === 'string' ? arg : JSON.stringify(arg) } catch { return String(arg) } }).join(' ')
    console[level] = (...args) => { logged.push(line(args)); original.apply(console, args) }
  }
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
    if (!el) return
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, value)
    el.dispatchEvent(new Event('input', {bubbles: true}))
  }
  const press = (el, key) => el.dispatchEvent(new KeyboardEvent('keydown', {key, bubbles: true, cancelable: true}))
  const dialog = () => document.querySelector('[data-slot="dialog-content"]')
  const closed = async () => { await until(() => !dialog()); await settle() }
  const close = async () => { dialog()?.querySelector('[data-slot="dialog-close"]')?.click(); await closed() }
  const button = text => [...(dialog()?.querySelectorAll('button') ?? [])].find(b => b.textContent.trim() === text)
  const signIn = () => dialog()?.querySelector('[data-signin]')
  const trigger = () => signIn()?.querySelector(':scope > [data-slot="collapsible-trigger"]')
  const advanced = () => button('Advanced')
  const unfold = async el => { if (el && el.getAttribute('aria-expanded') !== 'true') el.click(); await settle() }
  const radio = text => [...(signIn()?.querySelectorAll('[role="radio"]') ?? [])].find(el => el.textContent.trim() === text)
  const rowOf = name => document.querySelector(`[aria-label="Actions for ${name}"]`)?.closest('tr')
  const idOf = name => rowOf(name)?.dataset.row
  const submit = async () => {
    const before = sent.length
    dialog()?.querySelector('button[type="submit"]')?.click()
    await until(() => !dialog() || sent.length > before || dialog().querySelector('[data-slot="field-error"]'))
    await settle()
  }
  const edit = async name => {
    const menu = document.querySelector(`[aria-label="Actions for ${name}"]`)
    if (!menu) return
    menu.focus()
    press(menu, 'Enter')
    const open = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
    await settle()
    ;[...(open?.querySelectorAll('[role="menuitem"]') ?? [])].find(el => el.textContent.trim() === 'Edit…')?.click()
    await until(() => dialog()?.querySelector('#address'))
    await settle()
  }
  // Where a secret could leak: the page's markup (attributes included), its URL, storage and the console.
  const secret = `pa55-${Math.random().toString(36).slice(2)}`
  const body = call => call ? JSON.parse(call.slice(call.indexOf(' ') + 1)) : null
  // The last save's arguments, the secret typed in written as <typed>: the check's own output never holds it.
  const last = () => (sent.at(-1) ?? '').startsWith('set_server ') ? JSON.parse(JSON.stringify(body(sent.at(-1))).replaceAll(secret, '<typed>')) : null
  // The fields that scroll inside the dialog, and whether an element shows whole inside them.
  const scroller = () => [...(dialog()?.querySelectorAll('*') ?? [])].find(el => getComputedStyle(el).overflowY === 'auto') ?? null
  const shows = el => {
    const box = scroller()?.getBoundingClientRect()
    const at = el?.getBoundingClientRect()
    return Boolean(box && at && at.height > 0 && at.top >= Math.max(0, box.top) - .5 && at.bottom <= Math.min(innerHeight, box.bottom) + .5)
  }
  const leaks = () => [
    document.documentElement.outerHTML.includes(secret) && 'page',
    location.href.includes(secret) && 'url',
    [localStorage, sessionStorage].some(store => Object.keys(store).some(key => key.includes(secret) || store.getItem(key).includes(secret))) && 'storage',
    logged.some(line => line.includes(secret)) && 'console',
  ].filter(Boolean)

  // 1. The rows: each its status word, on the dot, the Sign in button or both (drive's sign-in is offered, not needed:
  // its dot stays green).
  const rows = Object.fromEntries(['gmail', 'legacy', 'keyed', 'vault', 'acme', 'drive'].map(name => {
    const row = rowOf(name)
    const signInButton = row?.querySelector(`[aria-label="Sign in to ${name}"]`)
    const dot = row?.querySelector('[data-status]')
    const green = dot?.querySelector('[aria-hidden]')?.classList.contains('bg-emerald-500')
    const parts = [dot && `dot | ${dot.getAttribute('aria-label')}${green ? '' : ' (not green)'}`, signInButton && `button | ${signInButton.getAttribute('aria-description') ?? ''}`]
    return [name, parts.filter(Boolean).join(', ') || null]
  }))
  // The word shows in the bubble a hover opens, as a failed try's reason does.
  const bubble = rowOf('gmail')?.querySelector('[aria-label="Sign in to gmail"]')
  bubble?.dispatchEvent(new PointerEvent('pointerover', {bubbles: true, pointerType: 'mouse'}))
  const reason = (await until(() => document.querySelector('[data-reason]')))?.textContent ?? null
  bubble?.dispatchEvent(new PointerEvent('pointerout', {bubbles: true, pointerType: 'mouse', relatedTarget: document.body}))
  await until(() => !document.querySelector('[data-reason]'))

  // 2. Sign in where a change is needed: the dialog opens at that field, its reason under it, and nothing is sent.
  const needs = {}
  for (const [name, field] of [['gmail', 'client_id'], ['legacy', 'authorization_server'], ['keyed', 'api_key_value']]) {
    rowOf(name)?.querySelector(`[aria-label="Sign in to ${name}"]`)?.click()
    await until(() => dialog()?.querySelector('#address'))
    await settle()
    const el = dialog()?.querySelector(`#${field}`)
    const line = document.getElementById(el?.getAttribute('aria-describedby') ?? '')
    // On touch the dialog keeps focus, as any edit does there, so no keyboard comes up; the field is marked instead.
    const active = document.activeElement
    needs[name] = {
      focus: active === dialog() ? 'dialog' : active?.id || active?.tagName || null,
      marked: el?.hasAttribute('data-need') ?? null,
      why: line?.textContent ?? null,
      // Every line under the field: the reason alone explains it.
      lines: [...(el?.closest('[data-slot="field"]')?.querySelectorAll('[data-slot="field-description"]') ?? [])].map(d => d.textContent),
      shows: shows(el) && shows(line),
      method: signIn()?.querySelector('[role="radio"][aria-checked="true"]')?.textContent.trim() ?? null,
    }
    await close()
  }
  const needSent = sent.splice(0)

  // 3. Edit acme: its fields, folded; its secret only as set. A secret typed in goes once, with nothing else changed.
  await edit('acme')
  const folded = {sectionOpen: trigger()?.getAttribute('aria-expanded') ?? null, summary: trigger()?.textContent.trim() ?? null}
  await unfold(trigger())
  const secretField = () => dialog()?.querySelector('#client_secret')
  const fields = {
    advancedOpen: advanced()?.getAttribute('aria-expanded') ?? null,
    clientId: dialog()?.querySelector('#client_id')?.value ?? null,
    scopes: dialog()?.querySelector('#scopes')?.value ?? null,
    issuer: dialog()?.querySelector('#authorization_server')?.value ?? null,
    secret: secretField() && `${secretField().type} | ${secretField().value} | ${secretField().placeholder}`,
    clear: Boolean(dialog()?.querySelector('[aria-label="Clear client secret"]')),
  }
  type(secretField(), secret)
  const typed = leaks()
  // Folding the section keeps what was typed.
  trigger()?.click()
  await settle()
  trigger()?.click()
  await settle()
  const kept = secretField()?.value === secret
  await submit()
  const saveSecret = last()
  const savedLeaks = leaks()

  // 4. Clear sends an empty secret and keeps focus in its field.
  await edit('acme')
  await unfold(trigger())
  dialog()?.querySelector('[aria-label="Clear client secret"]')?.click()
  await settle()
  const cleared = {focus: document.activeElement?.id ?? null, placeholder: secretField()?.placeholder ?? null, clear: Boolean(dialog()?.querySelector('[aria-label="Clear client secret"]'))}
  await submit()
  const saveClear = last()

  // 5. API key instead: the header starts at Authorization; the OAuth fields are cleared.
  await edit('acme')
  await unfold(trigger())
  radio('API key')?.click()
  await until(() => dialog()?.querySelector('#api_key_value'))
  const header = dialog()?.querySelector('#api_key')?.value ?? null
  type(dialog()?.querySelector('#api_key_value'), secret)
  await submit()
  const saveKey = last()

  // 6. Add a server with an API key in another header.
  document.querySelector('header [aria-label="Add server"]')?.click()
  await until(() => dialog()?.querySelector('#name'))
  await settle()
  type(dialog()?.querySelector('#name'), 'fresh')
  type(dialog()?.querySelector('#address'), 'https://fresh.example.com/mcp')
  await unfold(trigger())
  radio('API key')?.click()
  await until(() => dialog()?.querySelector('#api_key_value'))
  type(dialog()?.querySelector('#api_key'), 'X-API-Key')
  type(dialog()?.querySelector('#api_key_value'), secret)
  await submit()
  const saveAdd = last()
  const addLeaks = leaks()

  // 7. A refused sign-in field, folded away, unfolds and takes focus with its reason.
  await edit('acme')
  window.__mcp.fail = {text: 'client_id must be printable ASCII', field: 'client_id'}
  type(dialog()?.querySelector('#client_id'), 'bad id')
  await submit()
  window.__mcp.fail = null
  const refusedError = dialog()?.querySelector('#client_id')?.closest('[data-slot="field"]')?.querySelector('[data-slot="field-error"]')
  const refused = {
    sectionOpen: trigger()?.getAttribute('aria-expanded') ?? null,
    focus: document.activeElement?.id ?? null,
    error: refusedError?.textContent.trim() ?? null,
    shows: shows(refusedError),
  }
  await close()

  // 8. Edit acme, everything unfolded: how it fits this viewport. Nothing is wider than the dialog or scrolls
  // sideways; each control reaches the floor; the footer stays on screen.
  await edit('acme')
  await unfold(trigger())
  await unfold(advanced())
  const d = dialog()
  const box = d?.getBoundingClientRect()
  const floor = matchMedia('(pointer: coarse)').matches ? 44 : 40
  // Radix's hidden radio inputs, which only carry the value for a form, are no control.
  const controls = [...(signIn()?.querySelectorAll('button, input:not([aria-hidden="true"])') ?? [])].filter(el => el.getClientRects().length)
  const fit = {
    viewport: innerWidth,
    dialog: Boolean(box && box.left >= 0 && box.right <= innerWidth),
    sideways: scroller() ? scroller().scrollWidth - scroller().clientWidth : null,
    outside: controls.filter(el => { const r = el.getBoundingClientRect(); return r.left < box.left - .5 || r.right > box.right + .5 })
      .map(el => el.id || el.getAttribute('aria-label') || el.textContent.trim()),
    small: controls.filter(el => { const r = el.getBoundingClientRect(); return Math.round(Math.min(r.width, r.height)) < floor })
      .map(el => `${el.id || el.getAttribute('aria-label') || el.textContent.trim()} ${Math.round(el.getBoundingClientRect().width)}x${Math.round(el.getBoundingClientRect().height)}`),
    footer: [...(d?.querySelectorAll('[data-slot="dialog-footer"] button') ?? [])].map(b => {
      const r = b.getBoundingClientRect()
      return `${b.textContent.trim()} ${r.top >= 0 && r.bottom <= innerHeight ? 'shows' : 'hidden'}`
    }),
    scrolls: Boolean(scroller() && scroller().scrollHeight > scroller().clientHeight),
  }
  await settle()
  return JSON.stringify({
    touch: matchMedia('(pointer: coarse)').matches, rows, reason, needs, needSent, folded, fields, typed, kept, saveSecret, savedLeaks, cleared, saveClear, header, saveKey, saveAdd, addLeaks,
    refused, fit, ids: {acme: idOf('acme')},
  })
})()
