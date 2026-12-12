// The open stdio form at this viewport: how much of its first variable's name shows, and whether with
// a dozen variables the fields scroll while the dialog, Cancel and Add stay on screen. Then, with the
// fields scrolled to the top, a repeated name and a refusal each focus a field and show their reason.
(async () => {
  const settle = async () => {
    await new Promise(requestAnimationFrame)
    await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {})))
  }
  const dialog = document.querySelector('[data-slot="dialog-content"]')
  const rows = () => dialog.querySelectorAll('[data-env]')
  await settle()
  const name = rows()[0]?.querySelector('input')
  // The share of the name that shows: 1 when it fits.
  const nameShown = name ? [name.value, Math.min(1, Math.round(name.clientWidth / name.scrollWidth * 100) / 100)] : null
  const add = [...dialog.querySelectorAll('button')].find(b => b.textContent.trim() === 'Add variable')
  while (rows().length < 12) add?.click(), await new Promise(requestAnimationFrame)
  await settle()
  const onScreen = el => {
    const {top, bottom} = el.getBoundingClientRect()
    return top >= 0 && bottom <= innerHeight
  }
  const scroller = [...dialog.querySelectorAll('*')].find(el =>
    getComputedStyle(el).overflowY === 'auto' && el.scrollHeight > el.clientHeight)
  const type = (el, value) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, value)
    el.dispatchEvent(new Event('input', {bubbles: true}))
  }
  const names = () => [...rows()].map(row => row.querySelector('input'))
  // Which name rows are red, which field has focus, and whether the reason shows inside the fields.
  const rejected = async () => {
    scroller.scrollTop = 0
    await settle()
    const before = dialog.querySelector('[data-slot="field-error"]')
    dialog.querySelector('button[type="submit"]').click()
    const deadline = performance.now() + 3000
    while (dialog.querySelector('[data-slot="field-error"]') === before && performance.now() < deadline)
      await new Promise(requestAnimationFrame)
    await settle()
    const error = dialog.querySelector('[data-slot="field-error"]')
    const shown = scroller.getBoundingClientRect()
    const at = error?.getBoundingClientRect()
    const focused = names().indexOf(document.activeElement)
    return {
      reason: error?.textContent.trim() ?? null,
      shows: Boolean(at && at.top >= Math.max(0, shown.top) && at.bottom <= Math.min(innerHeight, shown.bottom)),
      red: names().flatMap((el, i) => el.getAttribute('aria-invalid') === 'true' ? [i] : []),
      focus: focused >= 0 ? focused : document.activeElement?.id || null,
    }
  }
  names().slice(1).forEach((el, i) => type(el, `V${i + 1}`))
  type(names()[11], 'V4')
  const twice = await rejected()
  type(names()[11], 'V11')
  window.__mcp.fail = 'server memory-2: env: "X-Y" is not a variable name'
  const refused = await rejected()
  window.__mcp.fail = null
  type(names()[11], '')
  await settle()
  return JSON.stringify({
    twice,
    refused,
    nameShown,
    dialog: onScreen(dialog),
    footer: [...dialog.querySelectorAll('[data-slot="dialog-footer"] button')].map(b => `${b.textContent.trim()} ${onScreen(b) ? 'shows' : 'hidden'}`),
    scrolls: Boolean(scroller),
  })
})()
