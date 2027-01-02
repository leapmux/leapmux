// @vitest-environment jsdom
import { afterEach, describe, expect, it } from 'vitest'
import { attachRemoteTextInput } from './remoteTextInput'

function attach(options: { mac?: boolean, takes?: (e: KeyboardEvent) => boolean } = {}) {
  const viewport = document.createElement('div')
  viewport.tabIndex = -1
  const textarea = document.createElement('textarea')
  const button = document.createElement('button')
  viewport.append(textarea, button)
  document.body.append(viewport)
  const sent: string[] = []
  const detach = attachRemoteTextInput(textarea, {
    viewport,
    isMac: () => options.mac ?? false,
    onKey: (e) => {
      if (!(options.takes?.(e) ?? true))
        return false
      sent.push(`key ${e.key}`)
      return true
    },
    onText: text => sent.push(`text ${text}`),
    onBackspace: () => sent.push('backspace'),
  })
  const key = (init: KeyboardEventInit, target: Element = textarea) => target.dispatchEvent(new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init }))
  const type = (value: string) => {
    textarea.value = value
    textarea.dispatchEvent(new InputEvent('input', { bubbles: true }))
  }
  const paste = (text: string) => {
    const event = new Event('paste', { bubbles: true, cancelable: true })
    Object.defineProperty(event, 'clipboardData', { value: { getData: () => text } })
    return textarea.dispatchEvent(event)
  }
  return { button, detach, key, paste, sent, textarea, type, viewport }
}

afterEach(() => {
  document.body.replaceChildren()
})

describe('attachRemoteTextInput', () => {
  it('sends a committed composition as one text, and none of its keys', () => {
    const { key, sent, textarea, type } = attach()
    expect(key({ key: 'Process', keyCode: 229 })).toBe(true)
    textarea.dispatchEvent(new CompositionEvent('compositionstart'))
    type('ㅎ')
    textarea.dispatchEvent(new CompositionEvent('compositionupdate', { data: '한' }))
    type('한글')
    textarea.dispatchEvent(new CompositionEvent('compositionend', { data: '한글' }))
    expect(sent).toEqual(['text 한글'])
    expect(textarea.value).toBe('')
  })

  it('sends nothing for a cancelled composition', () => {
    const { sent, textarea } = attach()
    textarea.dispatchEvent(new CompositionEvent('compositionstart'))
    textarea.dispatchEvent(new CompositionEvent('compositionend', { data: '' }))
    expect(sent).toEqual([])
  })

  it('leaves a dead key to the browser, so that it composes the next character', () => {
    const { key, sent } = attach()
    expect(key({ key: 'Dead', code: 'BracketLeft' })).toBe(true)
    expect(sent).toEqual([])
  })

  it('sends the edits of an input method that reports no composition', () => {
    const { key, sent, textarea, type } = attach()
    type('ㅎ')
    type('하')
    type('한')
    expect(sent).toEqual(['text ㅎ', 'backspace', 'text 하', 'backspace', 'text 한'])
    key({ key: 'Enter' })
    expect(textarea.value).toBe('')
    type('a')
    expect(sent.slice(5)).toEqual(['key Enter', 'text a'])
  })

  it.each([
    ['Ctrl', false, { ctrlKey: true }],
    ['Cmd', true, { metaKey: true }],
  ])('sends the pasted text of the user and not the %s+V chord', (_name, mac, modifiers) => {
    const { key, paste, sent } = attach({ mac })
    expect(key({ key: 'v', ...modifiers })).toBe(true)
    expect(paste('two\nlines')).toBe(false)
    expect(sent).toEqual(['text two\nlines'])
    paste('')
    expect(sent).toHaveLength(1)
  })

  it('stops a taken key at the viewport, and lets every other key pass', () => {
    const { key, sent } = attach({ takes: e => e.key !== 'AltGraph' })
    const outside: string[] = []
    const listener = (e: KeyboardEvent) => outside.push(e.key)
    document.body.addEventListener('keydown', listener)
    try {
      expect(key({ key: 'x' })).toBe(false)
      expect(key({ key: 'AltGraph' })).toBe(true)
      expect(key({ key: '@' })).toBe(false)
    }
    finally {
      document.body.removeEventListener('keydown', listener)
    }
    expect(sent).toEqual(['key x', 'key @'])
    expect(outside).toEqual(['AltGraph'])
  })

  it('takes the keys of the viewport, and leaves those of a control inside it alone', () => {
    const { button, key, sent, viewport } = attach()
    expect(key({ key: 'a' }, viewport)).toBe(false)
    expect(key({ key: 'Enter' }, button)).toBe(true)
    expect(sent).toEqual(['key a'])
  })

  it('takes no key that a shortcut already handled', () => {
    const { sent, textarea } = attach()
    const handled = new KeyboardEvent('keydown', { key: 'u', bubbles: true, cancelable: true })
    handled.preventDefault()
    textarea.dispatchEvent(handled)
    expect(sent).toEqual([])
  })

  it('leaves no text in the textarea after a blur or a detach', () => {
    const { detach, key, sent, textarea, type } = attach()
    type('secr')
    textarea.dispatchEvent(new FocusEvent('blur'))
    expect(textarea.value).toBe('')
    type('secr')
    detach()
    expect(textarea.value).toBe('')
    expect(key({ key: 'x' })).toBe(true)
    expect(sent).toEqual(['text secr', 'text secr'])
  })
})
