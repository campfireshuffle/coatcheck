// With demo and relay selected, the action bar: inside the viewport with every button whole, and
// its dividers as tall as the buttons, centred on them, with even space on each side.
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
  const click = async el => {
    el.click()
    await new Promise(requestAnimationFrame)
    await new Promise(requestAnimationFrame)
  }
  await click(document.querySelector('[aria-label="Select demo"]'))
  await click(document.querySelector('[aria-label="Select relay"]'))
  const bar = await until(() => document.querySelector('[data-bar]'))
  await new Promise(requestAnimationFrame)
  await Promise.all(document.getAnimations().map(a => a.finished.catch(() => {})))
  const box = el => { const {left, top, right, bottom, width, height} = el.getBoundingClientRect(); return {left, top, right, bottom, width, height} }
  const buttons = [...bar.querySelectorAll('button')].map(b => ({name: b.getAttribute('aria-label'), ...box(b)}))
  const parts = [...bar.children].map(el => ({separator: el.matches('[data-slot="separator"]'), ...box(el)}))
  const dividers = parts.flatMap((part, i) => part.separator ? [{
    height: part.height, middle: (part.top + part.bottom) / 2, before: part.left - parts[i - 1].right, after: parts[i + 1].left - part.right}] : [])
  return JSON.stringify({viewport: [innerWidth, innerHeight], bar: box(bar), buttons, dividers,
    button: {height: buttons[0].height, middle: (buttons[0].top + buttons[0].bottom) / 2}})
})()
