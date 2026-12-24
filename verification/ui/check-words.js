// Every status in the grid shows its whole word: no text runs past its control (the status, or Sign in) or its cell.
(() => {
  const cells = [...document.querySelectorAll('[data-slot="table-container"] tbody td:nth-child(3)')]
  return JSON.stringify(cells.filter(td => td.textContent.trim()).map(td => {
    const control = (td.firstElementChild ?? td).getBoundingClientRect()
    const edge = Math.min(control.right, td.getBoundingClientRect().right - parseFloat(getComputedStyle(td).paddingRight))
    const cut = [...td.querySelectorAll('*')].filter(el => !el.children.length && el.textContent.trim()).some(el => {
      const text = document.createRange()
      text.selectNodeContents(el)
      return el.scrollWidth > el.clientWidth + .5 || text.getBoundingClientRect().right > edge + .5
    })
    return [td.textContent.trim(), cut]
  }))
})()
