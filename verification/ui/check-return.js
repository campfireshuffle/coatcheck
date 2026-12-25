// Where focus goes once a row's Sign in has done its work, step by step between real key presses (run.sh's signin
// fixture): run once to define window.__return, then call its steps. Each step decides on the page's state (the
// dialog gone, the row's new state, a toast), never on time.
//   view(label): show the sidebar item labelled label, as a click on it does (on a phone, through its sheet).
//   focus(name): focus name's Sign in, for a real Enter to press it.
//   fill(name, field, fields): in the dialog Sign in opened, type a value into field (by id), and answer status from
//     then on with name's fields changed, as the daemon would after the save. A real Enter then saves.
//   late(): hold status answers until the dialog has gone, as a daemon slower than the dialog's fade would.
//   hold(): hold sign_in's answer until done() releases it, failing as fail says (window.__mcp.fail), with name's
//     fields changed as given.
//   read(name, done): once the dialog has gone and done(row) holds (row is null once name has left the list), where
//     focus is; the toast and the row's reason too, which never show the CLI's next step.
;(() => {
  const frames = async (n = 2) => { for (let i = 0; i < n; i++) await new Promise(requestAnimationFrame) }
  const until = async (find, n = 240) => { for (let i = 0; i < n && !find(); i++) await frames(1); return Boolean(find()) }
  const settle = async () => {
    await frames()
    await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {})))
  }
  const row = name => document.querySelector(`[aria-label="Actions for ${name}"]`)?.closest('tr')
  const dialog = () => document.querySelector('[data-slot="dialog-content"]')
  const changed = {}
  window.__mcp.edit = status => ({ ...status, servers: status.servers.map(s => ({ ...s, ...changed[s.name] })) })
  // Focus as the user meets it: a control's name, a status with its row, or the page.
  const focus = () => {
    const el = document.activeElement
    if (!el || el === document.body) return 'BODY'
    const where = el.closest('tr') ? ` in ${el.closest('tr').querySelector('.font-name')?.textContent.trim()}` : ''
    return `${el.getAttribute('aria-label') || el.getAttribute('role') || el.tagName}${where}`
  }
  let release = null
  window.__return = {
    async view(label) {
      const item = () => [...document.querySelectorAll('[data-sidebar="menu-button"]')].find(b => b.textContent.includes(label))
      const trigger = document.querySelector('[data-sidebar="trigger"]')
      if (trigger && !document.querySelector('[data-slot="resizable-panel-group"]')) {
        trigger.click()
        await until(item)
        await settle()
      }
      item()?.click()
      await until(() => document.querySelector('[data-title]')?.textContent.trim() === label && !document.querySelector('[data-mobile="true"]'))
      await settle()
      return document.querySelector('[data-title]')?.textContent.trim() ?? null
    },
    focus(name) {
      row(name)?.querySelector(`[aria-label="Sign in to ${name}"]`)?.focus()
      return focus()
    },
    async fill(name, field, fields) {
      await until(() => dialog()?.querySelector(`#${field}`))
      await settle()
      const el = dialog()?.querySelector(`#${field}`)
      if (!el) return null
      el.focus()
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, 'typed-value')
      el.dispatchEvent(new Event('input', { bubbles: true }))
      changed[name] = { ...changed[name], ...fields }
      return focus()
    },
    late() {
      window.__mcp.gates.status = (async () => {
        await until(() => !dialog())
        delete window.__mcp.gates.status
      })()
    },
    hold(name, fields) {
      window.__mcp.gates.sign_in = new Promise(resolve => {
        release = () => {
          changed[name] = { ...changed[name], ...fields }
          resolve()
        }
      })
    },
    // Waits for the held sign-in to show, then releases it.
    async done() {
      await until(() => window.__mcp.sent.some(call => call.startsWith('sign_in ')))
      await frames()
      const waiting = focus()
      release?.()
      delete window.__mcp.gates.sign_in
      return waiting
    },
    async read(name, done) {
      const ready = () => !dialog() && done(row(name) ?? null)
      const reached = await until(ready)
      await settle()
      // A focus handed on waits for the render that replaced the control: a task later it has landed.
      await new Promise(resolve => setTimeout(resolve))
      const toast = document.querySelector('[data-sonner-toast][data-front="true"]')
      const signIn = row(name)?.querySelector(`[aria-label="Sign in to ${name}"]`)
      return JSON.stringify({
        reached,
        focus: focus(),
        toast: toast ? [...toast.querySelectorAll('[data-title], [data-description]')].map(el => el.textContent.trim()) : null,
        reason: signIn?.getAttribute('aria-description') ?? null,
      })
    },
  }
})()
