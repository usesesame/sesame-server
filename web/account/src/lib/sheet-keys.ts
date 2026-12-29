const LINE = 40

function distance(event: KeyboardEvent, sheet: HTMLElement): number | null {
  const page = sheet.clientHeight * 0.875
  switch (event.key) {
    case 'PageDown': return page
    case 'PageUp': return -page
    case ' ': return event.shiftKey ? -page : page
    case 'ArrowDown': return LINE
    case 'ArrowUp': return -LINE
    case 'Home': return -sheet.scrollHeight
    case 'End': return sheet.scrollHeight
    default: return null
  }
}

export function scrollSheetByKey(event: KeyboardEvent, sheet: HTMLElement | undefined): void {
  if (!sheet || event.defaultPrevented || event.target !== document.body) return
  if (event.ctrlKey || event.metaKey || event.altKey || (event.shiftKey && event.key !== ' ')) return
  if (getComputedStyle(sheet).overflowY !== 'auto' || sheet.scrollHeight <= sheet.clientHeight) return
  const top = distance(event, sheet)
  if (top === null) return
  event.preventDefault()
  sheet.scrollTop += top
}
