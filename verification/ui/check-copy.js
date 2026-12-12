// Copy MCP JSON from the page header (every server), work's ⋯ and right-click menus (its
// servers) and the action bar (the selection, demo and relay). Then Delete in the bar moves
// focus to Select all. The clipboard is recorded, so nothing leaves the page.
(async () => {
  const copied = []
  navigator.clipboard.write = async ([item]) => { copied.push(JSON.parse(await (await item.getType('text/plain')).text())) }
  const until = (find, ms = 3000) => new Promise(resolve => {
    const deadline = performance.now() + ms
    const poll = () => {
      const found = find()
      if (found || performance.now() > deadline) resolve(found || null)
      else requestAnimationFrame(poll)
    }
    poll()
  })
  const press = (el, key) => el.dispatchEvent(new KeyboardEvent('keydown', {key, bubbles: true, cancelable: true}))
  const pick = async (content, item) => {
    const menu = await until(() => document.querySelector(`[data-slot="${content}"][data-state="open"]`))
    ;[...(menu?.querySelectorAll('[role="menuitem"]') ?? [])].find(el => el.textContent.trim() === 'Copy MCP JSON')?.click()
    await until(() => !document.querySelector(`[data-slot="${content}"]`))
    await until(() => copied.length === item)
  }
  const fromMenu = async (trigger, item) => {
    trigger.focus()
    press(trigger, 'Enter')
    await pick('dropdown-menu-content', item)
  }
  document.querySelector('header [aria-label="Copy MCP JSON"]').click()
  await until(() => copied.length === 1)
  await fromMenu(document.querySelector('[aria-label="Actions for work"]'), 2)
  const work = document.querySelector('[data-profile="work"] [data-sidebar="menu-button"]')
  const {left, top} = work.getBoundingClientRect()
  work.dispatchEvent(new MouseEvent('contextmenu', {bubbles: true, cancelable: true, clientX: left + 20, clientY: top + 10, button: 2}))
  await pick('context-menu-content', 3)
  for (const name of ['demo', 'relay']) {
    document.querySelector(`[aria-label="Select ${name}"]`).click()
    await new Promise(requestAnimationFrame)
  }
  const bar = await until(() => document.querySelector('[data-bar]'))
  bar.querySelector('[aria-label="Copy MCP JSON"]').click()
  await until(() => copied.length === 4)
  const remove = bar.querySelector('[aria-label="Delete"]')
  remove.focus()
  remove.click()
  await until(() => !document.querySelector('[data-bar]'))
  const focus = document.activeElement.getAttribute('aria-label') ?? document.activeElement.tagName
  return JSON.stringify({copied: copied.map(json => Object.keys(json.mcpServers ?? {})), focus})
})()
