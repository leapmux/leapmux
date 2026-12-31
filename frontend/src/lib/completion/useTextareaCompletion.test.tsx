import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { setCompletionMentionsProviderForTests } from './sources/mentionSource'
import { loadEmojiDataset, loadEntityDataset, setUnicodeChunkLoadersForTests } from './unicodeLoader'
import { useTextareaCompletion } from './useTextareaCompletion'

describe('useTextareaCompletion', () => {
  afterEach(() => {
    setCompletionMentionsProviderForTests(undefined)
    document.body.innerHTML = ''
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

  it('completes deferred cold-chunk entity auto-replace only when caret and text remain unchanged', async () => {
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
            getTarget: () => ({}),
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

      resolveChunk(actualEntities)
      await loadEntityDataset()
      await Promise.resolve()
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
})
