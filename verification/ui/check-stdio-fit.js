// The open stdio form at this viewport: how much of its first variable's name shows, and whether with
// a dozen variables the fields scroll while the dialog, Cancel and Add stay on screen. Then, with the
// fields scrolled to the top, a repeated name and a refusal each focus a field and show their reason
// inside the scrolling fields, and removing a row clears the reason.
// Without fields that scroll inside the dialog, the readings say so; a reason then shows nowhere inside them.
(async () => {
  const settle = async () => {
    await new Promise(requestAnimationFrame)
    await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {})))
  }
  // Query notifications reach React in a zero-delay timer, and timers of one delay run in order:
  // a timer set after a save ends runs once the page has rendered how it ended.
  const rendered = () => new Promise(resolve => setTimeout(resolve))
  // The page's query client, held by the provider under React's root.
  const client = (() => {
    const root = document.getElementById('root')
    for (let fiber = root?.[Object.keys(root).find(key => key.startsWith('__reactContainer$'))]; fiber; fiber = fiber.child)
      if (fiber.memoizedProps?.client?.refetchQueries) return fiber.memoizedProps.client
    throw new Error('check-stdio-fit: no query client under the React root')
  })()
  // Resolves once no save is running and the page shows how the last one ended.
  const saved = async () => {
    if (client.isMutating()) await new Promise(resolve => {
      const stop = client.getMutationCache().subscribe(() => { if (!client.isMutating()) { stop(); resolve() } })
    })
    await rendered()
  }
  const dialog = document.querySelector('[data-slot="dialog-content"]')
  // A save that went through at an earlier size took the form with it.
  if (!dialog) return JSON.stringify({twice: null, refused: null, removed: null, nameShown: [null, 0], dialog: false, footer: [], scrolls: false})
  const rows = () => dialog.querySelectorAll('[data-env]')
  const names = () => [...rows()].map(row => row.querySelector('input'))
  const type = (el, value) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, value)
    el.dispatchEvent(new Event('input', {bubbles: true}))
  }
  const onScreen = el => {
    const {top, bottom} = el.getBoundingClientRect()
    return top >= 0 && bottom <= innerHeight
  }
  await settle()
  // The share of the name that shows: 1 when it fits.
  const name = names()[0]
  const nameShown = name ? [name.value, Math.min(1, Math.round(name.clientWidth / name.scrollWidth * 100) / 100)] : null
  const add = [...dialog.querySelectorAll('button')].find(b => b.textContent.trim() === 'Add variable')
  while (add && rows().length < 12) add.click(), await new Promise(requestAnimationFrame)
  await settle()
  // The fields that scroll: inside the dialog, never the dialog itself.
  const scroller = [...dialog.querySelectorAll('*')].find(el =>
    getComputedStyle(el).overflowY === 'auto' && el.scrollHeight > el.clientHeight) ?? null
  // Which name rows are red, which field has focus, and whether the reason shows inside the scrolling fields.
  const rejected = async () => {
    if (scroller) scroller.scrollTop = 0
    await settle()
    dialog.querySelector('button[type="submit"]').click()
    await saved()
    await settle()
    const error = dialog.querySelector('[data-slot="field-error"]')
    const box = scroller?.getBoundingClientRect()
    const at = error?.getBoundingClientRect()
    const focused = names().indexOf(document.activeElement)
    return {
      reason: error?.textContent.trim() ?? null,
      shows: Boolean(box && at && at.top >= Math.max(0, box.top) && at.bottom <= Math.min(innerHeight, box.bottom)),
      // A row is red when it is marked invalid or its text takes the reason's color.
      red: names().flatMap((el, i) => el.getAttribute('aria-invalid') === 'true' || (error && getComputedStyle(el).color === getComputedStyle(error).color) ? [i] : []),
      focus: focused >= 0 ? focused : document.activeElement?.id || null,
    }
  }
  names().slice(1).forEach((el, i) => type(el, `V${i + 1}`))
  type(names()[11], 'V4')
  const twice = await rejected()
  type(names()[11], 'V11')
  window.__mcp.fail = {text: '"X-Y" is not a variable name', field: 'env'}
  const refused = await rejected()
  window.__mcp.fail = null
  // Removing a row above the repeat leaves no row red and no stale reason.
  type(names()[11], 'V4')
  await rejected()
  rows()[1].querySelector('button[aria-label^="Remove"]').click()
  await settle()
  const removed = {
    reason: dialog.querySelector('[data-slot="field-error"]')?.textContent.trim() ?? null,
    red: names().flatMap((el, i) => el.getAttribute('aria-invalid') === 'true' ? [i] : []),
  }
  type(names()[10], '')
  await settle()
  return JSON.stringify({
    twice,
    refused,
    removed,
    nameShown,
    dialog: onScreen(dialog),
    footer: [...dialog.querySelectorAll('[data-slot="dialog-footer"] button')].map(b => `${b.textContent.trim()} ${onScreen(b) ? 'shows' : 'hidden'}`),
    scrolls: Boolean(scroller),
  })
})()
