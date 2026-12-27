export function focusField(node: HTMLElement) {
  node.focus()
}

export function activateRow(event: KeyboardEvent, open: () => void) {
  if (event.key !== 'Enter' && event.key !== ' ') return
  event.preventDefault()
  open()
}
