// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { getPierreWorkerPool } from '~/lib/pierreWorkerPool'
import { syntaxThemePair } from '~/lib/syntaxThemeState'
import { setSyntaxTheme, syntaxCodePolarity } from '~/lib/syntaxThemeStore'
import { holdWorkerReplies, recordWorkerRequests } from '~/test-support/fakeWorker'

afterEach(() => {
  document.body.replaceChildren()
})

function appendPopoverInput() {
  const popover = document.createElement('div')
  popover.setAttribute('popover', 'auto')
  const input = document.createElement('input')
  popover.append(input)
  document.body.append(popover)
  return { popover, input }
}

describe('popover test stubs', () => {
  it('allows focus inside an open popover and refuses focus after it closes', () => {
    const { popover, input } = appendPopoverInput()

    input.focus()
    expect(document.activeElement).not.toBe(input)

    popover.showPopover()
    input.focus()
    expect(document.activeElement).toBe(input)

    input.blur()
    popover.hidePopover()
    input.focus()
    expect(document.activeElement).not.toBe(input)
  })

  it.each(['showPopover', 'togglePopover'] as const)('keeps a cancelled %s hidden and allows the next opening', (method) => {
    const { popover, input } = appendPopoverInput()
    const onToggle = vi.fn()
    popover.addEventListener('toggle', onToggle)
    popover.addEventListener('beforetoggle', event => event.preventDefault(), { once: true })

    popover[method]()
    expect(popover.matches(':popover-open')).toBe(false)
    expect(onToggle).not.toHaveBeenCalled()
    input.focus()
    expect(document.activeElement).not.toBe(input)

    popover.showPopover()
    expect(onToggle).toHaveBeenCalledExactlyOnceWith(expect.any(Event))
    input.focus()
    expect(document.activeElement).toBe(input)
  })

  it('hides closed popovers via display none and reveals them when opened', () => {
    const { popover } = appendPopoverInput()

    expect(getComputedStyle(popover).display).toBe('none')

    popover.showPopover()
    expect(getComputedStyle(popover).display).not.toBe('none')

    popover.hidePopover()
    expect(getComputedStyle(popover).display).toBe('none')
  })
})

describe('clipboard test stub', () => {
  it('allows tests to assign a mock clipboard onto navigator', () => {
    const original = navigator.clipboard
    const writeText = vi.fn(async () => {})
    try {
      Object.assign(navigator, {
        clipboard: { writeText },
      })
      expect(navigator.clipboard.writeText).toBe(writeText)
    }
    finally {
      Object.assign(navigator, { clipboard: original })
    }
  })
})

// The global hooks reset this state around each test. Each run below checks the
// state at its start, then leaves it changed, so the second run proves the reset
// after a test that changed it:
// - A hold or a record that stays refuses a second one for its worker module.
// - The Pierre worker pool is terminated and recreated cleanly across runs.
// - Explicit syntax code polarity resets back to the UI theme's polarity.
describe('per-test state of the setup', () => {
  let firstPool: ReturnType<typeof getPierreWorkerPool> | undefined

  it.each([1, 2])('resets worker stand-ins, Pierre worker pool, and syntax polarity (run %i)', async (run) => {
    expect(() => holdWorkerReplies('components/chat/diff/diffWorker.ts')).not.toThrow()
    expect(() => recordWorkerRequests('lib/markdownWorker.ts')).not.toThrow()

    const pool = getPierreWorkerPool()
    expect(pool).toBeDefined()
    if (run === 1)
      firstPool = pool
    else
      expect(pool).not.toBe(firstPool)

    expect(syntaxCodePolarity()).toBe('light')
    expect(document.documentElement.getAttribute('data-code-variant')).toBeNull()
    expect(document.documentElement.getAttribute('data-code-polarity')).toBeNull()
    await setSyntaxTheme({
      pair: syntaxThemePair(),
      variant: { id: 'default-dark', polarity: 'dark' },
    })
    expect(syntaxCodePolarity()).toBe('dark')
    expect(document.documentElement.getAttribute('data-code-variant')).toBe('default-dark')
    expect(document.documentElement.getAttribute('data-code-polarity')).toBe('dark')
  })
})
