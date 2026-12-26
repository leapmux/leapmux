// @vitest-environment jsdom
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { cleanup, render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { setSoftKeyboardVisible } from '~/lib/softKeyboard'
import { isInteractiveTerminalWrapper, TERMINAL_HOST_SELECTOR, terminalKeyBarStore } from '~/lib/terminalKeyBar'

interface MockTerminalFixture {
  id: string
  wrapper: HTMLDivElement
  element: HTMLDivElement
  textarea: HTMLTextAreaElement
  modes: { applicationCursorKeysMode: boolean }
  focus: ReturnType<typeof vi.fn>
}

const mockInstances = new Map<string, { terminal: { element: HTMLElement, textarea: HTMLTextAreaElement, modes: { applicationCursorKeysMode: boolean }, focus: () => void } }>()
const mockWriteToTerminalInstance = vi.fn<(id: string, data: string) => void>()
const mockDeactivatedListeners = new Set<(id: string) => void>()

function emitTerminalDeactivated(id: string): void {
  terminalKeyBarStore.clearForTerminal(id)
  for (const cb of mockDeactivatedListeners)
    cb(id)
}

vi.mock('~/components/terminal/TerminalView', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/components/terminal/TerminalView')>()
  return {
    ...actual,
    addTerminalDeactivatedListener: (cb: (id: string) => void) => {
      mockDeactivatedListeners.add(cb)
      return () => mockDeactivatedListeners.delete(cb)
    },
    isTerminalInteractive: (id: string) => {
      const wrapper = mockInstances.get(id)?.terminal.element.closest<HTMLElement>(TERMINAL_HOST_SELECTOR)
      return isInteractiveTerminalWrapper(wrapper)
    },
    isTerminalApplicationCursorKeysMode: (id: string) =>
      Boolean(mockInstances.get(id)?.terminal.modes.applicationCursorKeysMode),
    focusTerminalInstance: (id: string) => {
      const inst = mockInstances.get(id)
      if (inst && document.activeElement !== inst.terminal.textarea)
        inst.terminal.focus()
    },
    blurTerminalInstance: (id: string) => {
      const textarea = mockInstances.get(id)?.terminal.textarea
      if (textarea && document.activeElement === textarea)
        textarea.blur()
    },
    writeToTerminalInstance: (id: string, data: string) => mockWriteToTerminalInstance(id, data),
  }
})

const { TerminalKeyBar } = await import('./TerminalKeyBar')

function mountTerminalFixture(
  id: string,
  opts: { active?: boolean, applicationCursorKeysMode?: boolean } = {},
): MockTerminalFixture {
  const wrapper = document.createElement('div')
  wrapper.dataset.terminalId = id
  wrapper.dataset.active = opts.active === false
    ? 'false'
    : 'true'
  const element = document.createElement('div')
  element.className = 'xterm'
  const screen = document.createElement('div')
  screen.className = 'xterm-screen'
  const helpers = document.createElement('div')
  helpers.className = 'xterm-helpers'
  const textarea = document.createElement('textarea')
  textarea.className = 'xterm-helper-textarea'
  helpers.appendChild(textarea)
  screen.appendChild(helpers)
  element.appendChild(screen)
  wrapper.appendChild(element)
  document.body.appendChild(wrapper)

  const modes = { applicationCursorKeysMode: opts.applicationCursorKeysMode ?? false }
  const focus = vi.fn(() => {
    textarea.focus()
  })
  mockInstances.set(id, {
    terminal: { element, textarea, modes, focus },
  })
  return { id, wrapper, element, textarea, modes, focus }
}

beforeEach(() => {
  mockInstances.clear()
  mockDeactivatedListeners.clear()
  mockWriteToTerminalInstance.mockReset()
  terminalKeyBarStore.clear()
  setSoftKeyboardVisible(false)
})

afterEach(() => {
  cleanup()
  terminalKeyBarStore.clear()
  setSoftKeyboardVisible(false)
  mockInstances.clear()
  mockDeactivatedListeners.clear()
  document.body.innerHTML = ''
})

describe('TerminalKeyBar', () => {
  it('renders nothing when visible is false even if a terminal holds focus', () => {
    const term = mountTerminalFixture('term-1')
    term.textarea.focus()

    const { queryByTestId } = render(() => <TerminalKeyBar visible={false} />)
    expect(queryByTestId('terminal-key-bar')).toBeNull()
  })

  it('renders nothing when visible is true and focus is outside terminals', () => {
    mountTerminalFixture('term-1')
    const chatInput = document.createElement('textarea')
    document.body.appendChild(chatInput)
    chatInput.focus()

    const { queryByTestId } = render(() => <TerminalKeyBar visible />)
    expect(queryByTestId('terminal-key-bar')).toBeNull()

    chatInput.blur()
    expect(queryByTestId('terminal-key-bar')).toBeNull()
  })

  it('renders all ordered keys and Hide Keyboard when visible and a terminal is focused', () => {
    const term = mountTerminalFixture('term-1')
    term.textarea.focus()

    const { getByTestId } = render(() => <TerminalKeyBar visible />)
    const bar = getByTestId('terminal-key-bar')
    expect(bar.getAttribute('role')).toBe('toolbar')
    expect(bar.getAttribute('aria-label')).toBe('Terminal keys')
    expect(bar.hasAttribute('data-terminal-key-bar')).toBe(true)

    const strip = getByTestId('terminal-key-bar-scroll')
    const keyLabels = Array.from(strip.querySelectorAll('button')).map(btn => btn.textContent)
    expect(keyLabels).toEqual(['Esc', 'Tab', '^C', 'Ctrl', 'Alt', '←', '↑', '↓', '→', '|', '/', '-', '~'])
    expect(getByTestId('terminal-key-pipe').getAttribute('aria-label')).toBe('Pipe')
    expect(getByTestId('terminal-key-slash').getAttribute('aria-label')).toBe('Slash')
    expect(getByTestId('terminal-key-dash').getAttribute('aria-label')).toBe('Dash')
    expect(getByTestId('terminal-key-tilde').getAttribute('aria-label')).toBe('Tilde')

    const hideBtn = getByTestId('terminal-key-bar-hide')
    expect(hideBtn.getAttribute('aria-label')).toBe('Hide Keyboard')
    expect(hideBtn.hasAttribute('data-terminal-key-bar-hide')).toBe(true)
  })

  it('cancels pointerdown and mousedown to preserve terminal focus without blocking touchstart scrolling', () => {
    const term = mountTerminalFixture('term-1')
    term.textarea.focus()

    const { getByTestId } = render(() => <TerminalKeyBar visible />)
    const escBtn = getByTestId('terminal-key-esc')
    const strip = getByTestId('terminal-key-bar-scroll')
    const hideBtn = getByTestId('terminal-key-bar-hide')

    for (const target of [escBtn, strip, hideBtn]) {
      const pointerDown = new Event('pointerdown', { bubbles: true, cancelable: true })
      target.dispatchEvent(pointerDown)
      expect(pointerDown.defaultPrevented).toBe(true)

      const mouseDown = new MouseEvent('mousedown', { bubbles: true, cancelable: true })
      target.dispatchEvent(mouseDown)
      expect(mouseDown.defaultPrevented).toBe(true)
    }

    const touchStart = new Event('touchstart', { bubbles: true, cancelable: true })
    escBtn.dispatchEvent(touchStart)
    expect(touchStart.defaultPrevented).toBe(false)
  })

  it('sends encoded bytes for Esc, Tab, ^C, arrows in normal and DECCKM modes, and symbols while keeping focus', () => {
    const term = mountTerminalFixture('term-1')
    term.textarea.focus()

    const { getByTestId } = render(() => <TerminalKeyBar visible />)

    getByTestId('terminal-key-esc').click()
    getByTestId('terminal-key-tab').click()
    getByTestId('terminal-key-ctrl-c').click()
    getByTestId('terminal-key-arrow-left').click()
    getByTestId('terminal-key-arrow-up').click()
    getByTestId('terminal-key-arrow-down').click()
    getByTestId('terminal-key-arrow-right').click()
    getByTestId('terminal-key-pipe').click()
    getByTestId('terminal-key-slash').click()
    getByTestId('terminal-key-dash').click()
    getByTestId('terminal-key-tilde').click()

    term.modes.applicationCursorKeysMode = true
    getByTestId('terminal-key-arrow-left').click()
    getByTestId('terminal-key-arrow-up').click()
    getByTestId('terminal-key-arrow-down').click()
    getByTestId('terminal-key-arrow-right').click()

    expect(mockWriteToTerminalInstance.mock.calls).toEqual([
      ['term-1', '\x1B'],
      ['term-1', '\t'],
      ['term-1', '\x03'],
      ['term-1', '\x1B[D'],
      ['term-1', '\x1B[A'],
      ['term-1', '\x1B[B'],
      ['term-1', '\x1B[C'],
      ['term-1', '|'],
      ['term-1', '/'],
      ['term-1', '-'],
      ['term-1', '~'],
      ['term-1', '\x1BOD'],
      ['term-1', '\x1BOA'],
      ['term-1', '\x1BOB'],
      ['term-1', '\x1BOC'],
    ])
    expect(document.activeElement).toBe(term.textarea)
  })

  it('toggles one-shot Ctrl and Alt modifiers and applies them to chords and ^C', () => {
    const term = mountTerminalFixture('term-1')
    term.textarea.focus()

    const { getByTestId } = render(() => <TerminalKeyBar visible />)
    const ctrlBtn = getByTestId('terminal-key-ctrl')
    const altBtn = getByTestId('terminal-key-alt')

    expect(ctrlBtn.getAttribute('aria-pressed')).toBe('false')
    ctrlBtn.click()
    expect(ctrlBtn.getAttribute('aria-pressed')).toBe('true')
    ctrlBtn.click()
    expect(ctrlBtn.getAttribute('aria-pressed')).toBe('false')

    // Ctrl + Right emits CSI 1;5C and clears Ctrl.
    ctrlBtn.click()
    getByTestId('terminal-key-arrow-right').click()
    expect(ctrlBtn.getAttribute('aria-pressed')).toBe('false')

    // Ctrl + Alt + Up emits CSI 1;7A and clears both.
    ctrlBtn.click()
    altBtn.click()
    expect(ctrlBtn.getAttribute('aria-pressed')).toBe('true')
    expect(altBtn.getAttribute('aria-pressed')).toBe('true')
    getByTestId('terminal-key-arrow-up').click()
    expect(ctrlBtn.getAttribute('aria-pressed')).toBe('false')
    expect(altBtn.getAttribute('aria-pressed')).toBe('false')

    // ^C with Alt active still emits \x03 and clears Alt.
    altBtn.click()
    getByTestId('terminal-key-ctrl-c').click()
    expect(altBtn.getAttribute('aria-pressed')).toBe('false')

    expect(mockWriteToTerminalInstance.mock.calls).toEqual([
      ['term-1', '\x1B[1;5C'],
      ['term-1', '\x1B[1;7A'],
      ['term-1', '\x03'],
    ])
  })

  it('hides the bar and clears modifiers when switching terminals, hiding, or blurring to body or another input', async () => {
    const term1 = mountTerminalFixture('term-1')
    const term2 = mountTerminalFixture('term-2')
    const chatInput = document.createElement('textarea')
    document.body.appendChild(chatInput)
    const [visible, setVisible] = createSignal(true)

    term1.textarea.focus()
    const { getByTestId, queryByTestId } = render(() => <TerminalKeyBar visible={visible()} />)
    getByTestId('terminal-key-ctrl').click()
    expect(terminalKeyBarStore.modifiersFor('term-1').ctrl).toBe(true)

    // Switch focus to a second terminal: clears term-1 modifiers.
    term2.textarea.focus()
    expect(terminalKeyBarStore.modifiersFor('term-1').ctrl).toBe(false)
    expect(getByTestId('terminal-key-ctrl').getAttribute('aria-pressed')).toBe('false')

    // Arm modifier on term-2, then hide bar: clears modifiers and unmounts bar.
    getByTestId('terminal-key-alt').click()
    expect(terminalKeyBarStore.modifiersFor('term-2').alt).toBe(true)
    setVisible(false)
    expect(queryByTestId('terminal-key-bar')).toBeNull()
    expect(terminalKeyBarStore.modifiersFor('term-2').alt).toBe(false)

    // Show again while term-2 is focused, then blur to chat input.
    setVisible(true)
    expect(queryByTestId('terminal-key-bar')).not.toBeNull()
    getByTestId('terminal-key-ctrl').click()
    chatInput.focus()
    await Promise.resolve()
    expect(queryByTestId('terminal-key-bar')).toBeNull()
    expect(terminalKeyBarStore.modifiersFor('term-2').ctrl).toBe(false)

    // Refocus term-1, then blur to document.body.
    term1.textarea.focus()
    expect(queryByTestId('terminal-key-bar')).not.toBeNull()
    term1.textarea.blur()
    await Promise.resolve()
    expect(queryByTestId('terminal-key-bar')).toBeNull()
  })

  it('hides immediately on terminal deactivation without focusout, re-shows on refocus, and guards inert ancestors on click', () => {
    const term = mountTerminalFixture('term-1')
    term.textarea.focus()

    const { getByTestId, queryByTestId } = render(() => <TerminalKeyBar visible />)
    expect(queryByTestId('terminal-key-bar')).not.toBeNull()

    // Deactivation without focusout hides the bar immediately.
    emitTerminalDeactivated('term-1')
    expect(queryByTestId('terminal-key-bar')).toBeNull()

    // Re-focusing the same terminal shows the bar again (prior deactivation does not re-hide it).
    term.textarea.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    expect(queryByTestId('terminal-key-bar')).not.toBeNull()

    // Marking an ancestor inert without firing focusout prevents writes, clears armed modifiers, and hides the bar.
    getByTestId('terminal-key-ctrl').click()
    expect(terminalKeyBarStore.modifiersFor('term-1').ctrl).toBe(true)
    const escBtn = getByTestId('terminal-key-esc')
    term.wrapper.setAttribute('inert', '')
    escBtn.click()
    expect(mockWriteToTerminalInstance).not.toHaveBeenCalled()
    expect(terminalKeyBarStore.modifiersFor('term-1').ctrl).toBe(false)
    expect(queryByTestId('terminal-key-bar')).toBeNull()
  })

  it('clears armed modifiers and hides the bar on click when the tracked terminal wrapper detaches', () => {
    const term = mountTerminalFixture('term-1')
    term.textarea.focus()

    const { getByTestId, queryByTestId } = render(() => <TerminalKeyBar visible />)
    getByTestId('terminal-key-alt').click()
    expect(terminalKeyBarStore.modifiersFor('term-1').alt).toBe(true)

    term.wrapper.remove()
    getByTestId('terminal-key-esc').click()
    expect(mockWriteToTerminalInstance).not.toHaveBeenCalled()
    expect(terminalKeyBarStore.modifiersFor('term-1').alt).toBe(false)
    expect(queryByTestId('terminal-key-bar')).toBeNull()
  })

  it('ignores background terminal deactivations, reconciles focus on deactivation, and guards inactive wrappers on click', () => {
    const term1 = mountTerminalFixture('term-1')
    const term2 = mountTerminalFixture('term-2')
    term1.textarea.focus()

    const { getByTestId, queryByTestId } = render(() => <TerminalKeyBar visible />)
    getByTestId('terminal-key-ctrl').click()
    expect(terminalKeyBarStore.modifiersFor('term-1').ctrl).toBe(true)

    // Deactivating a non-focused background terminal leaves the active bar and its modifiers intact.
    emitTerminalDeactivated('term-2')
    expect(queryByTestId('terminal-key-bar')).not.toBeNull()
    expect(terminalKeyBarStore.modifiersFor('term-1').ctrl).toBe(true)

    // Multiple synchronous deactivations in one flush never overwrite the active terminal's deactivation.
    emitTerminalDeactivated('term-1')
    emitTerminalDeactivated('term-2')
    expect(queryByTestId('terminal-key-bar')).toBeNull()

    // Re-focus term-1, then move focus to term-2 before focusin reaches TerminalKeyBar:
    // deactivating term-1 reconciles activeTerminalId directly to term-2.
    term1.textarea.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
    expect(queryByTestId('terminal-key-bar')).not.toBeNull()
    const blockFocusIn = (e: Event) => e.stopImmediatePropagation()
    document.addEventListener('focusin', blockFocusIn, true)
    try {
      term2.textarea.focus()
    }
    finally {
      document.removeEventListener('focusin', blockFocusIn, true)
    }
    emitTerminalDeactivated('term-1')
    expect(queryByTestId('terminal-key-bar')).not.toBeNull()
    getByTestId('terminal-key-esc').click()
    expect(mockWriteToTerminalInstance).toHaveBeenCalledWith('term-2', '\x1B')

    // Marking the tracked wrapper inactive without firing focusout prevents writes, clears modifiers, and hides the bar.
    mockWriteToTerminalInstance.mockClear()
    getByTestId('terminal-key-ctrl').click()
    expect(terminalKeyBarStore.modifiersFor('term-2').ctrl).toBe(true)
    term2.wrapper.dataset.active = 'false'
    getByTestId('terminal-key-tab').click()
    expect(mockWriteToTerminalInstance).not.toHaveBeenCalled()
    expect(terminalKeyBarStore.modifiersFor('term-2').ctrl).toBe(false)
    expect(queryByTestId('terminal-key-bar')).toBeNull()
  })

  it('blurs the terminal, clears modifiers, and hides the bar when clicking Hide Keyboard', () => {
    const term = mountTerminalFixture('term-1')
    setSoftKeyboardVisible(true)
    term.textarea.focus()

    const { getByTestId, queryByTestId } = render(() => <TerminalKeyBar visible />)
    getByTestId('terminal-key-ctrl').click()
    expect(terminalKeyBarStore.modifiersFor('term-1').ctrl).toBe(true)

    getByTestId('terminal-key-bar-hide').click()

    expect(document.activeElement).not.toBe(term.textarea)
    expect(terminalKeyBarStore.modifiersFor('term-1').ctrl).toBe(false)
    expect(queryByTestId('terminal-key-bar')).toBeNull()
  })

  it('supports keyboard activation on Hide Keyboard and key buttons without unmounting before click', async () => {
    const term = mountTerminalFixture('term-1')
    setSoftKeyboardVisible(true)
    term.textarea.focus()

    const { getByTestId, queryByTestId } = render(() => <TerminalKeyBar visible />)

    // Moving focus onto a key button keeps the bar mounted and returns focus to the terminal after emission.
    const escBtn = getByTestId('terminal-key-esc')
    escBtn.focus()
    await Promise.resolve()
    expect(queryByTestId('terminal-key-bar')).not.toBeNull()
    escBtn.click()
    expect(mockWriteToTerminalInstance).toHaveBeenCalledWith('term-1', '\x1B')
    expect(term.focus).toHaveBeenCalled()
    expect(document.activeElement).toBe(term.textarea)

    // Keyboard activation of a modifier key also arms it and returns focus to the terminal.
    term.focus.mockClear()
    const ctrlBtn = getByTestId('terminal-key-ctrl')
    ctrlBtn.focus()
    await Promise.resolve()
    expect(queryByTestId('terminal-key-bar')).not.toBeNull()
    ctrlBtn.click()
    expect(terminalKeyBarStore.modifiersFor('term-1').ctrl).toBe(true)
    expect(term.focus).toHaveBeenCalled()
    expect(document.activeElement).toBe(term.textarea)

    // Focusing Hide Keyboard and activating it blurs the button, clears modifiers, and hides the bar.
    getByTestId('terminal-key-alt').click()
    const hideBtn = getByTestId('terminal-key-bar-hide')
    hideBtn.focus()
    await Promise.resolve()
    expect(document.activeElement).toBe(hideBtn)
    hideBtn.click()
    expect(document.activeElement).not.toBe(hideBtn)
    expect(terminalKeyBarStore.modifiersFor('term-1').alt).toBe(false)
    expect(queryByTestId('terminal-key-bar')).toBeNull()
  })

  it('blurs the active terminal on Hide Keyboard even when softKeyboardVisible is false', () => {
    const term = mountTerminalFixture('term-1')
    setSoftKeyboardVisible(false)
    term.textarea.focus()

    const { getByTestId, queryByTestId } = render(() => <TerminalKeyBar visible />)
    getByTestId('terminal-key-bar-hide').click()

    expect(document.activeElement).not.toBe(term.textarea)
    expect(queryByTestId('terminal-key-bar')).toBeNull()
  })

  it('preserves high-contrast active styling on armed modifier buttons and horizontal safe-area insets in CSS', () => {
    const cssSource = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), 'TerminalKeyBar.css.ts'),
      'utf8',
    )
    expect(cssSource).toMatch(/export const bar = style\(\{[\s\S]*?env\(safe-area-inset-left, 0px\)[\s\S]*?env\(safe-area-inset-right, 0px\)/)
    expect(cssSource).toMatch(/export const keyButtonActive = style\(\{[\s\S]*?'&:active':\s*\{[\s\S]*?backgroundColor:\s*'var\(--primary-hover\)'[\s\S]*?color:\s*'var\(--primary-foreground\)'/)
  })
})
