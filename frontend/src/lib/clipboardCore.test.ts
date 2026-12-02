import { afterEach, describe, expect, it, vi } from 'vitest'
import { copyWithTemporaryTextArea } from './clipboardCore'

describe('copyWithTemporaryTextArea', () => {
  afterEach(() => {
    Reflect.deleteProperty(document, 'execCommand')
    document.body.replaceChildren()
    vi.restoreAllMocks()
  })

  it('mounts a readonly aria-hidden 1px textarea inside the requested container and restores focus', () => {
    const dialog = document.createElement('dialog')
    dialog.setAttribute('open', '')
    const button = document.createElement('button')
    dialog.appendChild(button)
    document.body.appendChild(dialog)
    button.focus()

    let observedParent: Element | null = null
    let observedAttrs: { readOnly: boolean, ariaHidden: string | null, width: string, height: string } | null = null
    Object.defineProperty(document, 'execCommand', {
      configurable: true,
      value: vi.fn((cmd: string) => {
        if (cmd !== 'copy')
          return false
        const ta = document.activeElement
        if (ta instanceof HTMLTextAreaElement) {
          observedParent = ta.parentElement
          observedAttrs = {
            readOnly: ta.readOnly,
            ariaHidden: ta.getAttribute('aria-hidden'),
            width: ta.style.width,
            height: ta.style.height,
          }
        }
        return true
      }),
    })

    const afterCopy = vi.fn()
    const beforeCopy = vi.fn(() => afterCopy)

    expect(copyWithTemporaryTextArea('diagram source', {
      container: dialog,
      beforeCopy,
      restoreFocusTo: button,
    })).toBe(true)

    expect(observedParent).toBe(dialog)
    expect(observedAttrs).toEqual({
      readOnly: true,
      ariaHidden: 'true',
      width: '1px',
      height: '1px',
    })
    expect(beforeCopy).toHaveBeenCalledTimes(1)
    expect(afterCopy).toHaveBeenCalledTimes(1)
    expect(dialog.querySelector('textarea')).toBeNull()
    expect(document.activeElement).toBe(button)
  })

  it('returns false without throwing when execCommand is absent or throws, and still cleans up', () => {
    expect(copyWithTemporaryTextArea('text')).toBe(false)

    Object.defineProperty(document, 'execCommand', {
      configurable: true,
      value: vi.fn(() => {
        throw new Error('blocked')
      }),
    })
    const cleanup = vi.fn()
    expect(copyWithTemporaryTextArea('text', {
      beforeCopy: () => cleanup,
    })).toBe(false)
    expect(cleanup).toHaveBeenCalledTimes(1)
    expect(document.querySelector('textarea')).toBeNull()
  })

  it('defaults to document.body, selects the full text range, and restores focus to the active input', () => {
    const input = document.createElement('input')
    document.body.appendChild(input)
    input.focus()

    let observedParent: Element | null = null
    let observedValue: string | null = null
    let observedStart: number | null = null
    let observedEnd: number | null = null
    Object.defineProperty(document, 'execCommand', {
      configurable: true,
      value: vi.fn((cmd: string) => {
        if (cmd !== 'copy')
          return false
        const ta = document.activeElement
        if (ta instanceof HTMLTextAreaElement) {
          observedParent = ta.parentElement
          observedValue = ta.value
          observedStart = ta.selectionStart
          observedEnd = ta.selectionEnd
        }
        return true
      }),
    })

    expect(copyWithTemporaryTextArea('hello world')).toBe(true)

    expect(observedParent).toBe(document.body)
    expect(observedValue).toBe('hello world')
    expect(observedStart).toBe(0)
    expect(observedEnd).toBe(11)
    expect(document.querySelector('textarea')).toBeNull()
    expect(document.activeElement).toBe(input)
  })

  it('cleans up, invokes afterCopy, and restores focus when execCommand returns false', () => {
    const input = document.createElement('input')
    document.body.appendChild(input)
    input.focus()

    Object.defineProperty(document, 'execCommand', {
      configurable: true,
      value: vi.fn(() => false),
    })
    const afterCopy = vi.fn()

    expect(copyWithTemporaryTextArea('declined', {
      beforeCopy: () => afterCopy,
    })).toBe(false)

    expect(afterCopy).toHaveBeenCalledTimes(1)
    expect(document.querySelector('textarea')).toBeNull()
    expect(document.activeElement).toBe(input)
  })

  it('still copies, cleans up, and restores focus when beforeCopy throws', () => {
    const input = document.createElement('input')
    document.body.appendChild(input)
    input.focus()

    const execCommand = vi.fn(() => true)
    Object.defineProperty(document, 'execCommand', {
      configurable: true,
      value: execCommand,
    })

    expect(copyWithTemporaryTextArea('hello', {
      beforeCopy: () => {
        throw new Error('capture failed')
      },
    })).toBe(true)

    expect(execCommand).toHaveBeenCalledWith('copy')
    expect(document.querySelector('textarea')).toBeNull()
    expect(document.activeElement).toBe(input)
  })

  it('swallows afterCopy errors after removing the textarea', () => {
    Object.defineProperty(document, 'execCommand', {
      configurable: true,
      value: vi.fn(() => true),
    })

    let textareaPresentDuringAfterCopy: boolean | null = null
    expect(copyWithTemporaryTextArea('hello', {
      beforeCopy: () => () => {
        textareaPresentDuringAfterCopy = document.querySelector('textarea') !== null
        throw new Error('restore failed')
      },
    })).toBe(true)

    expect(textareaPresentDuringAfterCopy).toBe(false)
    expect(document.querySelector('textarea')).toBeNull()
  })

  it('skips focus restoration when restoreFocusTo is null or disconnected', () => {
    const input = document.createElement('input')
    document.body.appendChild(input)
    input.focus()
    const inputFocusSpy = vi.spyOn(input, 'focus')

    Object.defineProperty(document, 'execCommand', {
      configurable: true,
      value: vi.fn(() => true),
    })

    expect(copyWithTemporaryTextArea('hello', { restoreFocusTo: null })).toBe(true)
    expect(inputFocusSpy).not.toHaveBeenCalled()
    expect(document.activeElement).not.toBe(input)

    const detached = document.createElement('button')
    const detachedFocusSpy = vi.spyOn(detached, 'focus')
    expect(copyWithTemporaryTextArea('hello', { restoreFocusTo: detached })).toBe(true)
    expect(detachedFocusSpy).not.toHaveBeenCalled()
  })

  it('returns false without throwing or calling beforeCopy when document.body is null and no container is provided', () => {
    const execCommand = vi.fn(() => true)
    Object.defineProperty(document, 'execCommand', {
      configurable: true,
      value: execCommand,
    })
    Object.defineProperty(document, 'body', {
      configurable: true,
      get: () => null,
    })
    const beforeCopy = vi.fn()

    try {
      expect(copyWithTemporaryTextArea('hello', { beforeCopy })).toBe(false)
      expect(beforeCopy).not.toHaveBeenCalled()
      expect(execCommand).not.toHaveBeenCalled()
    }
    finally {
      Reflect.deleteProperty(document, 'body')
    }
  })

  it('selects an empty (0, 0) range and calls execCommand for an empty string', () => {
    const setSelectionRangeSpy = vi.spyOn(HTMLTextAreaElement.prototype, 'setSelectionRange')
    const execCommand = vi.fn(() => true)
    Object.defineProperty(document, 'execCommand', {
      configurable: true,
      value: execCommand,
    })

    expect(copyWithTemporaryTextArea('')).toBe(true)
    expect(setSelectionRangeSpy).toHaveBeenCalledWith(0, 0)
    expect(execCommand).toHaveBeenCalledWith('copy')
    expect(document.querySelector('textarea')).toBeNull()
  })
})
