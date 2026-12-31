import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { setCompletionMentionsProviderForTests } from './sources/mentionSource'
import { loadEmojiDataset, loadEntityDataset, setUnicodeChunkLoadersForTests } from './unicodeLoader'
import { measureTextareaCaretRect, useTextareaCompletion } from './useTextareaCompletion'

describe('useTextareaCompletion', () => {
  afterEach(() => {
    setCompletionMentionsProviderForTests(undefined)
    document.body.innerHTML = ''
  })

  it('requires the preference provider when no explicit setting is supplied', () => {
    expect(() => render(() => {
      useTextareaCompletion({
        element: () => undefined,
        value: () => '',
        setValue: vi.fn(),
        config: () => undefined,
      })
      return <input />
    })).toThrow(/PreferencesProvider/)
  })

  it('registers native keydown preventing enclosing dialog submit on Enter and dialog close on Escape, and supports auto-replace + 1-Backspace revert', async () => {
    await Promise.all([loadEmojiDataset(), loadEntityDataset()])
    setCompletionMentionsProviderForTests(() => [
      { kind: 'memory', id: 'mem_1', label: 'Release Policy' },
    ])

    const dialogKeyDown = vi.fn()
    const [val, setVal] = createSignal('')
    let inputEl: HTMLInputElement | undefined

    render(() => {
      const [el, setEl] = createSignal<HTMLInputElement | undefined>(undefined)
      const completion = useTextareaCompletion({
        element: el,
        value: val,
        setValue: setVal,
        config: () => ({
          triggers: ['mention', 'emoji', 'character'],
          getTarget: () => ({}),
        }),
        autoReplace: () => true,
      })

      return (
        <div
          data-testid="dialog-shell"
          ref={(div) => {
            div.addEventListener('keydown', dialogKeyDown)
          }}
        >
          <input
            ref={(node) => {
              inputEl = node
              setEl(node)
            }}
            type="text"
            data-testid="native-input"
            value={val()}
            onInput={e => setVal(e.currentTarget.value)}
          />
          <completion.Popover />
        </div>
      )
    })

    const input = screen.getByTestId('native-input') as HTMLInputElement
    const dialog = screen.getByTestId('dialog-shell')
    expect(dialog.contains(screen.getByTestId('completion-popover'))).toBe(true)

    // Open @ mention popup.
    input.value = 'see @Rel'
    input.setSelectionRange(8, 8)
    fireEvent.input(input)
    await screen.findByRole('option')

    input.setSelectionRange(0, 0)
    fireEvent.keyDown(input, { key: 'Tab' })
    expect(input.value).toBe('see @Rel')
    input.setSelectionRange(8, 8)
    fireEvent.input(input)
    await screen.findByRole('option')

    // Pressing Enter accepts mention and stops propagation so enclosing dialog never submits.
    const enterEvent = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    input.dispatchEvent(enterEvent)
    expect(enterEvent.defaultPrevented).toBe(true)
    expect(dialogKeyDown).not.toHaveBeenCalled()
    expect(input.value).toBe('see [Release Policy](leapmux:memory/mem_1) ')

    // Open again and verify Escape closes popup without bubbling to dialog.
    input.value = '@Rel'
    input.setSelectionRange(4, 4)
    fireEvent.input(input)
    await screen.findByRole('option')
    const escEvent = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    input.dispatchEvent(escEvent)
    expect(escEvent.defaultPrevented).toBe(true)
    expect(dialogKeyDown).not.toHaveBeenCalled()

    // Closing-delimiter auto-replace `:laugh:` -> `😆` + 1-Backspace revert.
    input.value = ':laugh:'
    input.setSelectionRange(7, 7)
    fireEvent.input(input)
    expect(inputEl!.value).toBe('😆')

    const bsEvent = new KeyboardEvent('keydown', { key: 'Backspace', bubbles: true, cancelable: true })
    input.dispatchEvent(bsEvent)
    expect(bsEvent.defaultPrevented).toBe(true)
    expect(inputEl!.value).toBe(':laugh:')

    // Invisible entity `&nbsp;` never auto-replaces.
    input.value = '&nbsp;'
    input.setSelectionRange(6, 6)
    fireEvent.input(input)
    expect(inputEl!.value).toBe('&nbsp;')

    // Passive Enter on `:` does not steal Enter until arrowed; IME keyCode 229 is ignored.
    input.value = 'Note :sm'
    input.setSelectionRange(8, 8)
    fireEvent.input(input)
    expect((await screen.findAllByRole('option')).length).toBeGreaterThan(0)
    const imeEsc = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    Object.defineProperty(imeEsc, 'keyCode', { value: 229 })
    input.dispatchEvent(imeEsc)
    expect(imeEsc.defaultPrevented).toBe(false)

    const passiveEnter = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    input.dispatchEvent(passiveEnter)
    expect(passiveEnter.defaultPrevented).toBe(false)
    expect(inputEl!.value).toBe('Note :sm')
  })

  it.each(['unchanged', 'blur', 'retarget'])('checks the field before a deferred entity replacement (%s)', async (change) => {
    let workerId = 'first'
    const actualEntities = await loadEntityDataset()
    let resolveChunk!: (data: typeof actualEntities) => void
    setUnicodeChunkLoadersForTests({
      entity: () => new Promise((resolve) => {
        resolveChunk = resolve
      }),
    })

    const [val, setVal] = createSignal('')
    try {
      render(() => {
        const [el, setEl] = createSignal<HTMLTextAreaElement | undefined>(undefined)
        const completion = useTextareaCompletion({
          element: el,
          value: val,
          setValue: setVal,
          config: () => ({
            triggers: ['character'],
            getTarget: () => ({ workerId }),
          }),
          autoReplace: () => true,
        })
        return (
          <div>
            <textarea
              ref={setEl}
              data-testid="cold-textarea"
              value={val()}
              onInput={e => setVal(e.currentTarget.value)}
            />
            <completion.Popover />
          </div>
        )
      })

      const textarea = screen.getByTestId('cold-textarea') as HTMLTextAreaElement
      textarea.value = '&middot;'
      textarea.setSelectionRange(8, 8)
      fireEvent.input(textarea)
      expect(textarea.value).toBe('&middot;')

      if (change === 'blur')
        fireEvent.blur(textarea)
      if (change === 'retarget')
        workerId = 'second'
      resolveChunk(actualEntities)
      await loadEntityDataset()
      await Promise.resolve()
      if (change !== 'unchanged') {
        expect(textarea.value).toBe('&middot;')
        return
      }
      expect(textarea.value).toBe('·')

      const bs = new KeyboardEvent('keydown', { key: 'Backspace', bubbles: true, cancelable: true })
      textarea.dispatchEvent(bs)
      expect(bs.defaultPrevented).toBe(true)
      expect(textarea.value).toBe('&middot;')
    }
    finally {
      setUnicodeChunkLoadersForTests()
    }
  })

  it('reactively syncs combobox ARIA attributes on async open/close and pointermove selection changes', async () => {
    await loadEmojiDataset()
    const [val, setVal] = createSignal('')
    let listboxId = ''

    render(() => {
      const [el, setEl] = createSignal<HTMLTextAreaElement | undefined>(undefined)
      const completion = useTextareaCompletion({
        element: el,
        value: val,
        setValue: setVal,
        config: () => ({
          triggers: ['emoji'],
          getTarget: () => ({}),
        }),
        autoReplace: () => true,
      })
      listboxId = completion.listboxId
      return (
        <div>
          <textarea
            ref={setEl}
            data-testid="aria-textarea"
            value={val()}
            onInput={e => setVal(e.currentTarget.value)}
          />
          <completion.Popover />
        </div>
      )
    })

    const textarea = screen.getByTestId('aria-textarea') as HTMLTextAreaElement
    textarea.value = ':sm'
    textarea.setSelectionRange(3, 3)
    fireEvent.input(textarea)

    const options = await screen.findAllByRole('option')
    expect(options.length).toBeGreaterThan(1)
    expect(textarea.getAttribute('role')).toBe('combobox')
    expect(textarea.getAttribute('aria-expanded')).toBe('true')
    expect(textarea.getAttribute('aria-controls')).toBe(listboxId)
    expect(textarea.getAttribute('aria-activedescendant')).toBe(`${listboxId}-opt-0`)

    // Pointer movement changes activeIndex and must reactively update aria-activedescendant.
    fireEvent.pointerMove(options[1]!, { clientX: 10, clientY: 10 })
    fireEvent.pointerMove(options[1]!, { clientX: 24, clientY: 18 })
    expect(textarea.getAttribute('aria-activedescendant')).toBe(`${listboxId}-opt-1`)

    // Async zero-match resolution closes popup and must clear ARIA combobox attributes.
    textarea.value = ':smzzzzzz'
    textarea.setSelectionRange(9, 9)
    fireEvent.input(textarea)
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(textarea.getAttribute('role')).toBeNull()
    expect(textarea.getAttribute('aria-expanded')).toBeNull()
    expect(textarea.getAttribute('aria-activedescendant')).toBeNull()
  })

  it('suppresses triggers and closing-delimiter auto-replace inside inline code, fenced code blocks, Markdown links, URLs, and non-typing input events, and refreshes on click/arrow keyup', async () => {
    await Promise.all([loadEmojiDataset(), loadEntityDataset()])
    setCompletionMentionsProviderForTests(() => [
      { kind: 'memory', id: 'mem_1', label: 'Release Policy' },
    ])

    const [val, setVal] = createSignal('')
    let syncHandle!: () => void

    render(() => {
      const [el, setEl] = createSignal<HTMLTextAreaElement | undefined>(undefined)
      const completion = useTextareaCompletion({
        element: el,
        value: val,
        setValue: setVal,
        config: () => ({
          triggers: ['mention', 'emoji', 'character'],
          getTarget: () => ({}),
        }),
        autoReplace: () => true,
      })
      syncHandle = () => completion.syncFromElement()
      return (
        <div>
          <textarea
            ref={setEl}
            data-testid="guard-textarea"
            value={val()}
            onInput={e => setVal(e.currentTarget.value)}
          />
          <completion.Popover />
        </div>
      )
    })

    const textarea = screen.getByTestId('guard-textarea') as HTMLTextAreaElement
    const dispatchTypedInput = (value: string, caret = value.length, inputType = 'insertText') => {
      textarea.value = value
      textarea.setSelectionRange(caret, caret)
      textarea.dispatchEvent(new InputEvent('input', { bubbles: true, inputType }))
    }

    dispatchTypedInput('> ~~~text\n> :laugh:')
    expect(textarea.value).toBe('> ~~~text\n> :laugh:')

    // 1. Inline code backticks suppress both triggers and auto-replace.
    dispatchTypedInput('run `:laugh:')
    expect(textarea.value).toBe('run `:laugh:')
    dispatchTypedInput('run `@Rel')
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(screen.queryByRole('option')).toBeNull()

    // 2. Fenced code block (even with an inner backtick making total backtick count even) suppresses triggers and auto-replace.
    const fencedWithInnerBacktick = '```ts\nconst s = `hello :laugh:'
    dispatchTypedInput(fencedWithInnerBacktick)
    expect(textarea.value).toBe(fencedWithInnerBacktick)
    const fencedMention = '```ts\nconst s = `hello @Rel'
    dispatchTypedInput(fencedMention)
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(screen.queryByRole('option')).toBeNull()

    // 3. Markdown links `[label](url)` and unclosed destinations suppress triggers and auto-replace.
    const insideLinkLabel = 'See [:laugh:](https://example.com)'
    dispatchTypedInput(insideLinkLabel, 'See [:laugh:'.length)
    expect(textarea.value).toBe(insideLinkLabel)
    const insideLinkDest = 'See [docs](https://example.com/(:laugh:'
    dispatchTypedInput(insideLinkDest)
    expect(textarea.value).toBe(insideLinkDest)
    const insideLinkMention = 'See [@Rel](https://example.com)'
    dispatchTypedInput(insideLinkMention, 'See [@Rel'.length)
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(screen.queryByRole('option')).toBeNull()

    // Bare URL suppresses auto-replace, while text after a closed fence still auto-replaces.
    const bareUrl = 'https://example.com/(:laugh:'
    dispatchTypedInput(bareUrl)
    expect(textarea.value).toBe(bareUrl)
    dispatchTypedInput('```ts\nconst x = 1\n```\n:laugh:')
    expect(textarea.value).toBe('```ts\nconst x = 1\n```\n😆')

    // 4. `insertFromPaste`, `deleteContentBackward`, `historyUndo`, and programmatic sync never auto-replace;
    //    `insertFromPaste` also suppresses triggers.
    dispatchTypedInput(':laugh:', 7, 'insertFromPaste')
    expect(textarea.value).toBe(':laugh:')
    dispatchTypedInput('@Rel', 4, 'insertFromPaste')
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(screen.queryByRole('option')).toBeNull()

    dispatchTypedInput(':laugh:', 7, 'deleteContentBackward')
    expect(textarea.value).toBe(':laugh:')

    dispatchTypedInput(':laugh:', 7, 'historyUndo')
    expect(textarea.value).toBe(':laugh:')

    textarea.value = ':laugh:'
    textarea.setSelectionRange(7, 7)
    syncHandle()
    expect(textarea.value).toBe(':laugh:')

    // 5. Caret movement via click and ArrowLeft closes an open popup without firing auto-replace.
    dispatchTypedInput('hello @Rel')
    await screen.findByRole('option')
    // Move caret out of `@Rel` onto `hello` via ArrowLeft keyup.
    textarea.setSelectionRange(2, 2)
    fireEvent.keyUp(textarea, { key: 'ArrowLeft' })
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(screen.queryByRole('option')).toBeNull()

    // Clicking back into `@Rel` opens popup again, and clicking away closes it.
    textarea.setSelectionRange(10, 10)
    fireEvent.click(textarea)
    await screen.findByRole('option')
    textarea.setSelectionRange(0, 0)
    fireEvent.click(textarea)
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(screen.queryByRole('option')).toBeNull()
  })

  it('computes mirror-div caret rect adjusted for scroll offsets, cleans up the mirror div, and falls back when layout is zero', () => {
    const textarea = document.createElement('textarea')
    textarea.value = 'line 1\nhello @world'
    textarea.style.fontFamily = 'monospace'
    textarea.style.fontSize = '14px'
    textarea.style.lineHeight = '20px'
    textarea.style.padding = '8px'
    document.body.appendChild(textarea)
    textarea.setSelectionRange(13, 13)
    textarea.scrollTop = 10
    textarea.scrollLeft = 4

    // Zero-dimension element falls back directly without appending a mirror div.
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect')
    try {
      rectSpy.mockImplementation(() => ({
        top: 0,
        bottom: 0,
        left: 0,
        right: 0,
        width: 0,
        height: 0,
        x: 0,
        y: 0,
        toJSON: () => ({}),
      }))
      expect(measureTextareaCaretRect(textarea)).toEqual({ top: 0, bottom: 0, left: 0, right: 0 })

      // Non-zero element builds an off-screen mirror div + marker span, subtracts scroll offsets, and cleans up.
      let observedMirrorStyle: { width: string, whiteSpace: string, text: string } | undefined
      rectSpy.mockImplementation(function (this: HTMLElement) {
        if (this === textarea) {
          return { top: 100, bottom: 260, left: 20, right: 320, width: 300, height: 160, x: 20, y: 100, toJSON: () => ({}) }
        }
        if (this.tagName === 'DIV' && this.getAttribute('aria-hidden') === 'true') {
          observedMirrorStyle = {
            width: this.style.width,
            whiteSpace: this.style.whiteSpace,
            text: this.firstChild?.textContent ?? '',
          }
          return { top: 0, bottom: 80, left: -9999, right: -9699, width: 300, height: 80, x: -9999, y: 0, toJSON: () => ({}) }
        }
        if (this.tagName === 'SPAN') {
          return { top: 44, bottom: 64, left: -9999 + 72, right: -9999 + 80, width: 8, height: 20, x: -9999 + 72, y: 44, toJSON: () => ({}) }
        }
        return { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) }
      })

      const measured = measureTextareaCaretRect(textarea)
      expect(observedMirrorStyle).toEqual({
        width: '300px',
        whiteSpace: 'pre-wrap',
        text: 'line 1\nhello ',
      })
      // top: 100 + (44 - 0) - 10 = 134, bottom: 134 + 20 = 154
      // left: 20 + (72 - 0) - 4 = 88, right: 88 + 8 = 96
      expect(measured).toEqual({ top: 134, bottom: 154, left: 88, right: 96 })
      expect(document.body.querySelectorAll('div[aria-hidden="true"]')).toHaveLength(0)
    }
    finally {
      rectSpy.mockRestore()
    }
  })
})
