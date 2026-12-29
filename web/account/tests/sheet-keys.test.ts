import { afterEach, expect, test } from 'vitest'
import { scrollSheetByKey } from '../src/lib/sheet-keys'

afterEach(() => { document.body.innerHTML = '' })

function sheet(overflowY = 'auto') {
  const node = document.createElement('main')
  node.style.overflowY = overflowY
  Object.defineProperties(node, { clientHeight: { value: 400 }, scrollHeight: { value: 1200 } })
  document.body.append(node)
  return node
}

function press(node: HTMLElement, init: KeyboardEventInit, target: HTMLElement = document.body) {
  const event = new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init })
  target.addEventListener('keydown', (pressed) => scrollSheetByKey(pressed, node), { once: true })
  target.dispatchEvent(event)
  return event.defaultPrevented
}

test('the scrolling keys move the sheet before anything in it has focus', () => {
  const node = sheet()
  expect(press(node, { key: 'PageDown' })).toBe(true)
  expect(node.scrollTop).toBe(350)
  press(node, { key: 'ArrowDown' })
  expect(node.scrollTop).toBe(390)
  press(node, { key: ' ', shiftKey: true })
  expect(node.scrollTop).toBe(40)
})

test('keys meant for a control, a shortcut or a page that scrolls by itself are left alone', () => {
  const node = sheet()
  const field = document.createElement('input')
  document.body.append(field)
  expect(press(node, { key: ' ' }, field)).toBe(false)
  expect(press(node, { key: 'ArrowDown', altKey: true })).toBe(false)
  expect(press(node, { key: 'a' })).toBe(false)
  expect(press(sheet('visible'), { key: 'PageDown' })).toBe(false)
  expect(node.scrollTop).toBe(0)
})
