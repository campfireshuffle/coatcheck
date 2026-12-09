// API failures identify the failing field, not whichever input happens to be first.
(async () => {
  const fetch = window.fetch
  const results = []
  const until = (find) => new Promise((resolve, reject) => {
    const deadline = performance.now() + 3000
    const poll = () => {
      const found = find()
      if (found) resolve(found)
      else if (performance.now() > deadline) reject(new Error('Profile form did not settle'))
      else requestAnimationFrame(poll)
    }
    poll()
  })
  const fill = (input, value) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(input, value)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  }
  try {
    for (const [field, message, status] of [
      ['icon', 'profile kiss: icon must be at most 64 bytes of text without control characters', 400],
      ['icon', 'profile kiss: icon "book" is a retired icon name', 400],
      ['name', 'profile names must be unique lowercase letters, digits and dashes, not an ID', 400],
      [null, 'could not save config', 500],
    ]) {
      window.fetch = (path, options = {}) => (options.method ?? 'GET') === 'GET'
        ? fetch(path, options)
        : Promise.resolve(new Response(message + '\n', { status }))
      const more = document.querySelector('thead [aria-label="More"]')
      more.focus()
      more.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
      const menu = await until(() => document.querySelector('[data-slot="dropdown-menu-content"][data-state="open"]'))
      ;[...menu.querySelectorAll('[data-slot="dropdown-menu-item"]')].find((el) => el.textContent.trim() === 'New profile').click()
      const dialog = await until(() => document.querySelector('[data-slot="dialog-content"][data-state="open"]'))
      const icon = dialog.querySelector('#profile-icon')
      const name = dialog.querySelector('#profile-name')
      fill(name, 'kiss')
      await new Promise(requestAnimationFrame)
      dialog.querySelector('button[type="submit"]').click()
      const alert = await until(() => dialog.querySelector('[role="alert"]'))
      results.push({ field, actual: alert.dataset.error, message: alert.textContent,
        iconInvalid: icon.getAttribute('aria-invalid') === 'true', nameInvalid: name.getAttribute('aria-invalid') === 'true' })
      ;[...dialog.querySelectorAll('button')].find(b => b.textContent.trim() === 'Cancel').click()
      await until(() => !document.querySelector('[data-slot="dialog-content"]'))
    }
  } finally {
    window.fetch = fetch
  }
  for (const result of results) {
    if (result.actual !== (result.field ?? 'save') || result.iconInvalid !== (result.field === 'icon') || result.nameInvalid !== (result.field === 'name'))
      throw new Error(`Wrong profile error field: ${JSON.stringify(result)}`)
    if (result.field && !result.message.startsWith('profile '))
      throw new Error(`Lost API validation message: ${JSON.stringify(result)}`)
  }
  return JSON.stringify(results)
})()
