(async () => {
  const coarse = matchMedia('(pointer: coarse)').matches
  const reduced = matchMedia('(prefers-reduced-motion: reduce)').matches
  const trigger = document.querySelector('[data-slot="dialog-trigger"]')
  const selector = 'button[data-size], input[data-slot="input"]'
  const controls = []
  const overlaps = []
  const measure = root => {
    const elements = [...root.querySelectorAll(selector)].map(el => {
      const rect = el.getBoundingClientRect()
      const name = el.id || el.getAttribute('aria-label') || el.textContent.trim()
      const {width, height} = rect
      const transition = el.tagName === 'BUTTON' ? getComputedStyle(el).transitionProperty : null
      controls.push({name, width, height, transition})
      return {el, name, rect}
    })
    for (const [i, a] of elements.entries()) {
      for (const b of elements.slice(i + 1)) {
        if (Math.min(a.rect.right, b.rect.right) > Math.max(a.rect.left, b.rect.left) &&
            Math.min(a.rect.bottom, b.rect.bottom) > Math.max(a.rect.top, b.rect.top)) {
          overlaps.push([a.name, b.name])
        }
      }
    }
    for (const [i, {el}] of elements.entries()) {
      el.scrollIntoView({block: 'nearest', inline: 'nearest'})
      const {top, right, bottom, left} = el.getBoundingClientRect()
      const x = (left + right) / 2
      const y = (top + bottom) / 2
      controls[controls.length - elements.length + i].hits = [[left + 1, y], [right - 1, y], [x, top + 1], [x, bottom - 1]]
        .every(([px, py]) => el.contains(document.elementFromPoint(px, py)))
    }
  }
  measure(document)
  const onAnimation = state => new Promise(resolve => {
    const observer = new MutationObserver(() => {
      const dialog = document.querySelector(`[data-slot="dialog-content"][data-state="${state}"]`)
      if (!dialog) return
      observer.disconnect()
      const style = getComputedStyle(dialog)
      const prefix = state === 'open' ? '--tw-enter-' : '--tw-exit-'
      const scale = style.getPropertyValue(prefix + 'scale').trim()
      const translation = ['translate-x', 'translate-y'].map(prop => style.getPropertyValue(prefix + prop).trim())
      resolve({dialog, scale, translation, animations: dialog.getAnimations()})
    })
    observer.observe(document.body, {subtree: true, attributes: true, childList: true})
  })
  const opening = onAnimation('open')
  trigger.click()
  const open = await opening
  await Promise.all(open.animations.map(animation => animation.finished))
  measure(open.dialog)
  const closing = onAnimation('closed')
  open.dialog.querySelector('[data-slot="dialog-close"]').click()
  const close = await closing
  return {coarse, reduced, controls, overlaps, scale: [open.scale, close.scale], motionTranslation: [...open.translation, ...close.translation]}
})()
