import { fireEvent } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ignoreRepeatsUntilRelease } from './heldKey'

afterEach(() => {
  fireEvent(window, new Event('blur'))
  document.body.replaceChildren()
})

function button() {
  const element = document.body.appendChild(document.createElement('button'))
  const onKeyDown = vi.fn()
  element.addEventListener('keydown', onKeyDown)
  /** Whether the browser may act on the press. */
  const press = (key: string, repeat: boolean) => fireEvent.keyDown(element, { key, repeat })
  return { element, onKeyDown, press }
}

describe('ignoreRepeatsUntilRelease', () => {
  it('stops the repeats of the key for every control, and passes other keys', () => {
    const { onKeyDown, press } = button()
    ignoreRepeatsUntilRelease({ key: 'Enter' })
    expect(press('Enter', true)).toBe(false)
    expect(onKeyDown).not.toHaveBeenCalled()
    expect(press('a', true)).toBe(true)
    expect(onKeyDown).toHaveBeenCalledOnce()
  })

  it('ends with the release of the key, and not with that of another one', () => {
    const { element, press } = button()
    ignoreRepeatsUntilRelease({ key: 'Enter' })
    fireEvent.keyUp(element, { key: 'Shift' })
    expect(press('Enter', true)).toBe(false)
    fireEvent.keyUp(element, { key: 'Enter' })
    expect(press('Enter', true)).toBe(true)
  })

  it('lets a new press through when the release went to another window', () => {
    const { press } = button()
    ignoreRepeatsUntilRelease({ key: 'Enter' })
    expect(press('Enter', false)).toBe(true)
    expect(press('Enter', true)).toBe(true)
    ignoreRepeatsUntilRelease({ key: 'Enter' })
    fireEvent(window, new Event('blur'))
    expect(press('Enter', true)).toBe(true)
  })
})
