import { fireEvent, screen, within } from '@testing-library/svelte'

const opened = (field: HTMLElement) => within(field.parentElement!).getAllByRole<HTMLButtonElement>('menuitemradio')

export async function pick(field: HTMLElement, value: string) {
  if (field instanceof HTMLSelectElement) {
    await fireEvent.change(field, { target: { value } })
    return
  }
  await fireEvent.click(field)
  const choice = opened(field).find((item) => item.value === value)
  if (!choice) throw new Error(`There is no choice ${value}`)
  await fireEvent.click(choice)
}

export async function choicesOf(field: HTMLElement) {
  await fireEvent.click(field)
  const values = opened(field).map((item) => item.value)
  await fireEvent.click(field)
  return values
}

export async function choose(label: string, option: string) {
  const field = screen.getByRole('button', { name: label })
  await fireEvent.click(field)
  await fireEvent.click(within(field.parentElement!).getByRole('menuitemradio', { name: option }))
}
