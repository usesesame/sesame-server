export function menuItemsIn(container: HTMLElement | undefined | null): HTMLElement[] {
  return [
    ...(container?.querySelectorAll<HTMLElement>('[role="menuitem"], [role="menuitemradio"]') ?? []),
  ]
}

export function handleMenuTriggerKeydown(event: KeyboardEvent, open: (index: number) => void): void {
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
  if (event.key === 'Tab') close(false)
}
