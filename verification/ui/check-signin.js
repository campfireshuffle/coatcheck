// Sign out of relay from its row, then press its Sign in at once: only the sign-in is sent, and
// once the undo window has long ended the row still shows relay signed in.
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
  const trigger = await until(() => document.querySelector('[aria-label="Actions for relay"]'))
  trigger.focus()
  trigger.dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true}))
  const menu = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
  ;[...menu.querySelectorAll('[data-slot="dropdown-menu-item"]')].find(el => el.textContent.trim() === 'Sign out')?.click()
  const signIn = await until(() => document.querySelector('[aria-label="Sign in to relay"]'), 1000)
  signIn?.click()
  await new Promise(resolve => setTimeout(resolve, 8000))
  const row = document.querySelector('[aria-label="Actions for relay"]')?.closest('tr')
  return JSON.stringify({offered: Boolean(signIn), sent, shown: row?.querySelector('[data-status]')?.dataset.status ?? null})
})()
