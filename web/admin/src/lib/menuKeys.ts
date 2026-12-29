export function menuItemsIn(container: HTMLElement | undefined | null): HTMLElement[] {
  return [
    ...(container?.querySelectorAll<HTMLElement>('[role="menuitem"], [role="menuitemradio"]') ?? []),
  ]
}

function repeatsActivation(event: KeyboardEvent) {
  if (!event.repeat || (event.key !== 'Enter' && event.key !== ' ')) return false
  event.preventDefault()
  return true
}

export function handleMenuTriggerKeydown(event: KeyboardEvent, open: (index: number) => void): void {
  if (repeatsActivation(event)) return
  if (event.key === 'ArrowDown' || event.key === 'Enter' || event.key === ' ') {
    event.preventDefault()
    open(0)
    return
  }
  if (event.key === 'ArrowUp') {
    event.preventDefault()
    open(-1)
  }
}

export function handleMenuItemKeydown(
  event: KeyboardEvent,
  container: HTMLElement | undefined | null,
  close: (returnFocus: boolean) => void,
): void {
  if (repeatsActivation(event)) return
  const items = menuItemsIn(container)
  if (items.length === 0) return
  const current = Math.max(0, items.indexOf(event.currentTarget as HTMLElement))
  let next: number | null = null
  if (event.key === 'ArrowDown') next = (current + 1) % items.length
  if (event.key === 'ArrowUp') next = (current - 1 + items.length) % items.length
  if (event.key === 'Home') next = 0
  if (event.key === 'End') next = items.length - 1
  if (next !== null) {
    event.preventDefault()
    items[next]?.focus()
    return
  }
  if (event.key === 'Escape') {
    event.preventDefault()
    close(true)
    return
  }
  if (event.key === 'Tab') {
    close(false)
    return
  }
  if (event.key.length !== 1 || event.key === ' ' || event.ctrlKey || event.metaKey || event.altKey) return
  const letter = event.key.toLocaleLowerCase()
  const match = [...items.slice(current + 1), ...items.slice(0, current + 1)].find((item) => item.textContent?.trim().toLocaleLowerCase().startsWith(letter))
  if (!match) return
  event.preventDefault()
  match.focus()
}
