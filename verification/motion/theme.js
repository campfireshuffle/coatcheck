// A system theme switch: the first run starts listening; each later run waits for the page to
// settle and reports what moved since the last one. A transition the browser cancels at 0 ms
// never paints, so only transitions that end, or are cancelled after they started, count,
// along with any keyframe animation that runs.
(async () => {
  const frame = () => new Promise(requestAnimationFrame)
  const name = (event) => `${event.target?.tagName?.toLowerCase()} ${event.propertyName}`
  if (!window.themeMotion) {
    window.themeMotion = []
    document.addEventListener('transitionend', (event) => window.themeMotion.push(name(event)), true)
    document.addEventListener('transitioncancel', (event) => {
      if (event.elapsedTime > 0) window.themeMotion.push(name(event))
    }, true)
    const sample = () => {
      for (const animation of document.getAnimations()) {
        if (animation instanceof CSSTransition || animation.playState !== 'running') continue
        window.themeMotion.push(`${animation.effect?.target?.tagName?.toLowerCase()} ${animation.animationName ?? animation.constructor.name}`)
      }
      requestAnimationFrame(sample)
    }
    requestAnimationFrame(sample)
  }
  for (let i = 0; i < 30; i++) await frame()
  const ran = window.themeMotion.splice(0)
  return {dark: matchMedia('(prefers-color-scheme: dark)').matches, ran}
})()
