// Status dots by keyboard: run with focus on a row's status dot after a real Tab. It reads where focus is and
// the tooltip it opened, and which dots take focus at all: those with a reason or skipped skills.
(async () => {
  for (let i = 0; i < 60 && !document.querySelector('[data-slot="tooltip-content"]'); i++) await new Promise(requestAnimationFrame)
  const el = document.activeElement
  const dot = name => document.querySelector(`[aria-label="Actions for ${name}"]`)?.closest('tr')?.querySelector('[data-status]')
  const amber = el => el?.querySelector('[aria-hidden]')?.classList.contains('bg-amber-500') ?? null
  return JSON.stringify({
    focus: el?.matches('[data-status]') ? `${el.closest('tr')?.querySelector('.font-name')?.textContent.trim()} ${el.dataset.status}` : el?.getAttribute('aria-label') ?? el?.tagName,
    tooltip: [...(document.querySelector('[data-slot="tooltip-content"]')?.querySelectorAll('p') ?? [])].map(p => p.textContent.trim()),
    stops: Object.fromEntries(['memory', 'broken', 'slow', 'team'].map(name => [name, dot(name)?.tabIndex ?? null])),
    team: {text: dot('team')?.textContent.trim() ?? null, amber: amber(dot('team'))},
    memory: {text: dot('memory')?.textContent.trim() ?? null, amber: amber(dot('memory'))},
  })
})()
