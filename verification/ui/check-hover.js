// The sidebar's rows: where each sits, the colour it shows over the sidebar, and whether its ⋯ shows.
(() => {
  const canvas = new OffscreenCanvas(1, 1).getContext('2d', {willReadFrequently: true})
  const paint = (...colors) => {
    canvas.clearRect(0, 0, 1, 1)
    for (const color of colors) { canvas.fillStyle = color; canvas.fillRect(0, 0, 1, 1) }
    return [...canvas.getImageData(0, 0, 1, 1).data.slice(0, 3)]
  }
  const sidebar = getComputedStyle(document.querySelector('[data-slot="sidebar"]')).backgroundColor
  return JSON.stringify(Object.fromEntries([...document.querySelectorAll('[data-sidebar="menu-item"]')].map(item => {
    const button = item.querySelector('[data-sidebar="menu-button"]')
    const action = item.querySelector('[data-sidebar="menu-action"]')
    const {top, bottom} = item.getBoundingClientRect()
    return [item.dataset.profile ?? button.textContent.replace(/\d+$/, '').trim(),
      {top, bottom, color: paint(sidebar, getComputedStyle(button).backgroundColor), action: action ? getComputedStyle(action).opacity : null}]
  })))
})()
