// The open stdio form at this viewport: how much of its first variable's name shows, and whether with
// a dozen variables the fields scroll while the dialog, Cancel and Add stay on screen.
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
  const scrolls = [...dialog.querySelectorAll('*')].some(el =>
    getComputedStyle(el).overflowY === 'auto' && el.scrollHeight > el.clientHeight)
  return JSON.stringify({
    nameShown,
    dialog: onScreen(dialog),
    footer: [...dialog.querySelectorAll('[data-slot="dialog-footer"] button')].map(b => `${b.textContent.trim()} ${onScreen(b) ? 'shows' : 'hidden'}`),
    scrolls,
  })
})()
