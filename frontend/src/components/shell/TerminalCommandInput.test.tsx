import type { CachedToken } from '~/lib/tokenCache'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TerminalCommandInput } from '~/components/shell/TerminalCommandInput'
import { usePreferences } from '~/context/PreferencesContext'
import { tokenizeUncached } from '~/lib/highlightWorkerClient'
import { resolveTerminalTheme } from '~/lib/terminal'
import { withPreferences } from '~/test-support/preferencesProvider'

vi.mock('~/lib/highlightWorkerClient', () => ({
  tokenizeUncached: vi.fn(async () => null),
}))

const mockTokenizeUncached = vi.mocked(tokenizeUncached)

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function visibleText(el: HTMLElement): string {
  return (el.textContent ?? '').replaceAll('\u200B', '')
}

describe('TerminalCommandInput', () => {
  beforeEach(() => {
    mockTokenizeUncached.mockReset()
    mockTokenizeUncached.mockResolvedValue(null)
  })

  afterEach(() => {
    vi.clearAllMocks()
  })

  it('applies the resolved terminal theme colors and polarity independently of UI polarity', () => {
    let capturedPrefs!: ReturnType<typeof usePreferences>
    render(withPreferences(() => {
      capturedPrefs = usePreferences()
      return <TerminalCommandInput value="" shell="/bin/zsh" onInput={() => {}} />
    }))

    // Default UI is light/system; pin UI to light and terminal to Tokyo Night dark.
    capturedPrefs.dual.theme.setBrowser({ name: 'default', mode: 'light' })
    capturedPrefs.dual.terminalTheme.setBrowser({ name: 'tokyo-night', mode: 'dark' })

    const box = screen.getByTestId('terminal-command-box')
    const expected = resolveTerminalTheme(
      { name: 'tokyo-night', mode: 'dark' },
      { name: 'default', mode: 'light' },
      false,
    )
    expect(box.getAttribute('data-theme')).toBe('dark')
    expect(box.style.getPropertyValue('--term-cmd-bg')).toBe(expected.background)
    expect(box.style.getPropertyValue('--term-cmd-fg')).toBe(expected.foreground)
    expect(box.style.getPropertyValue('--term-cmd-cursor')).toBe(expected.cursor)
    expect(box.style.getPropertyValue('--term-cmd-selection')).toBe(expected.selectionBackground)
    expect(box.style.getPropertyValue('--term-cmd-selection-fg')).toBe(expected.selectionForeground)

    // Switching terminal theme to light updates polarity and palette vars.
    capturedPrefs.dual.terminalTheme.setBrowser({ name: 'github', mode: 'light' })
    const expectedLight = resolveTerminalTheme(
      { name: 'github', mode: 'light' },
      { name: 'default', mode: 'light' },
      false,
    )
    expect(box.getAttribute('data-theme')).toBe('light')
    expect(box.style.getPropertyValue('--term-cmd-bg')).toBe(expectedLight.background)
    expect(box.style.getPropertyValue('--term-cmd-fg')).toBe(expectedLight.foreground)
  })

  it('shows PS> for PowerShell and $ for POSIX shells', () => {
    const [shell, setShell] = createSignal('/bin/zsh')
    render(withPreferences(() => (
      <TerminalCommandInput value="" shell={shell()} onInput={() => {}} />
    )))

    expect(screen.getByTestId('terminal-command-prompt').textContent).toBe('$')
    setShell('/usr/local/bin/pwsh')
    expect(screen.getByTestId('terminal-command-prompt').textContent).toBe('PS>')
    setShell('C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe')
    expect(screen.getByTestId('terminal-command-prompt').textContent).toBe('PS>')
  })

  it('skips tokenization when empty and renders highlighted spans once worker replies', async () => {
    mockTokenizeUncached.mockResolvedValue([
      [
        { content: 'git', className: 'hl-cmd' },
        { content: ' status ' },
        { content: '-sb', className: 'hl-flag' },
      ],
    ])
    const [value, setValue] = createSignal('')
    render(withPreferences(() => (
      <TerminalCommandInput value={value()} shell="/bin/zsh" onInput={setValue} />
    )))

    expect(mockTokenizeUncached).not.toHaveBeenCalled()

    const input = screen.getByTestId('terminal-initial-command') as HTMLTextAreaElement
    setValue('git status -sb')
    input.setSelectionRange(14, 14)
    fireEvent.select(input)

    await waitFor(() => {
      const spans = screen.getByTestId('terminal-command-highlight').querySelectorAll('span[data-syntax-token]')
      expect(spans).toHaveLength(2)
      expect(spans[0]!.className).toBe('hl-cmd')
      expect(spans[0]!.textContent).toBe('git')
      expect(spans[1]!.className).toBe('hl-flag')
      expect(spans[1]!.textContent).toBe('-sb')
    })
    expect(visibleText(screen.getByTestId('terminal-command-highlight'))).toBe('git status -sb')
  })

  it('re-tokenizes when the selected shell or terminal syntax theme changes', async () => {
    mockTokenizeUncached.mockResolvedValue([
      [
        { content: 'ls', className: 'hl-cmd' },
      ],
    ])
    let capturedPrefs!: ReturnType<typeof usePreferences>
    const [shell, setShell] = createSignal('/bin/zsh')
    render(withPreferences(() => {
      capturedPrefs = usePreferences()
      return <TerminalCommandInput value="ls" shell={shell()} onInput={() => {}} />
    }))

    await waitFor(() => {
      expect(mockTokenizeUncached).toHaveBeenCalledWith('bash', 'ls', expect.any(Object))
    })

    setShell('/opt/homebrew/bin/fish')
    await waitFor(() => {
      expect(mockTokenizeUncached).toHaveBeenCalledWith('fish', 'ls', expect.any(Object))
    })
    expect(screen.getByTestId('terminal-command-highlight').getAttribute('data-lang')).toBe('fish')

    capturedPrefs.dual.terminalTheme.setBrowser({ name: 'tokyo-night', mode: 'dark' })
    await waitFor(() => {
      expect(mockTokenizeUncached).toHaveBeenCalledWith(
        'fish',
        'ls',
        { light: 'tokyo-night', dark: 'tokyo-night' },
      )
    })
  })

  it('keeps highlighted prefix with plain appended tail while the next tokenize call is in flight', async () => {
    const first = deferred<CachedToken[][] | null>()
    const second = deferred<CachedToken[][] | null>()
    mockTokenizeUncached
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise)

    const [value, setValue] = createSignal('git')
    render(withPreferences(() => (
      <TerminalCommandInput value={value()} shell="bash" onInput={setValue} />
    )))

    const input = screen.getByTestId('terminal-initial-command') as HTMLTextAreaElement
    input.setSelectionRange(3, 3)
    fireEvent.select(input)

    // Before first reply, plain text keeps character alignment.
    const highlight = screen.getByTestId('terminal-command-highlight')
    expect(visibleText(highlight)).toBe('git')
    expect(highlight.querySelectorAll('span[data-syntax-token]')).toHaveLength(0)

    first.resolve([
      [
        { content: 'git', className: 'hl-cmd' },
      ],
    ])
    await waitFor(() => {
      expect(highlight.querySelectorAll('span[data-syntax-token]')).toHaveLength(1)
    })

    // Typing ahead retains the highlighted prefix and appends plain tail.
    setValue('git status')
    input.setSelectionRange(10, 10)
    fireEvent.select(input)
    expect(highlight.querySelector('span.hl-cmd')?.textContent).toBe('git')
    expect(visibleText(highlight)).toBe('git status')

    second.resolve([
      [
        { content: 'git', className: 'hl-cmd' },
        { content: ' status', className: 'hl-arg' },
      ],
    ])
    await waitFor(() => {
      expect(highlight.querySelectorAll('span[data-syntax-token]')).toHaveLength(2)
    })
  })

  it('falls back cleanly to plain text when tokenization returns null or fails', async () => {
    mockTokenizeUncached.mockRejectedValueOnce(new Error('worker unavailable'))
    render(withPreferences(() => (
      <TerminalCommandInput value="echo hi" shell="bash" onInput={() => {}} />
    )))

    await waitFor(() => {
      expect(mockTokenizeUncached).toHaveBeenCalledTimes(1)
    })
    const highlight = screen.getByTestId('terminal-command-highlight')
    expect(visibleText(highlight)).toBe('echo hi')
    expect(highlight.querySelectorAll('span[data-syntax-token]')).toHaveLength(0)
  })

  it('renders a trailing line sentinel after a trailing newline so line height matches textarea', async () => {
    mockTokenizeUncached.mockResolvedValue([
      [
        { content: 'echo a \\', className: 'hl-cmd' },
      ],
      [],
    ])
    render(withPreferences(() => (
      <TerminalCommandInput value={'echo a \\\n'} shell="bash" onInput={() => {}} />
    )))

    const input = screen.getByTestId('terminal-initial-command') as HTMLTextAreaElement
    input.setSelectionRange(9, 9)
    fireEvent.select(input)

    await waitFor(() => {
      expect(screen.getByTestId('terminal-command-highlight').querySelectorAll('span[data-syntax-token]')).toHaveLength(1)
    })
    expect(screen.getByTestId('terminal-command-highlight').textContent).toBe('echo a \\\n\u200B')
  })

  it('renders an xterm-style blinking block cursor when focused, outline when unfocused, and splits mid-line characters', async () => {
    mockTokenizeUncached.mockResolvedValue([
      [
        { content: 'git', className: 'hl-cmd' },
        { content: ' status' },
      ],
    ])
    const [value, setValue] = createSignal('')
    render(withPreferences(() => (
      <TerminalCommandInput value={value()} shell="bash" onInput={setValue} />
    )))

    const input = screen.getByTestId('terminal-initial-command') as HTMLTextAreaElement
    expect(input.getAttribute('rows')).toBe('3')

    // Unfocused empty state shows an outline EOL block cursor next to the placeholder.
    const emptyCursor = screen.getByTestId('terminal-command-cursor')
    expect(emptyCursor.getAttribute('data-cursor-state')).toBe('outline')
    expect(emptyCursor.getAttribute('data-cursor-kind')).toBe('eol')
    expect(screen.getByTestId('terminal-command-highlight').textContent).toContain('Run a command on start (optional)')

    // Focusing switches the cursor to blinking.
    fireEvent.focus(input)
    expect(screen.getByTestId('terminal-command-cursor').getAttribute('data-cursor-state')).toBe('blinking')

    // Moving the caret onto a highlighted character wraps only that character and keeps its syntax class.
    setValue('git status')
    await waitFor(() => {
      expect(screen.getByTestId('terminal-command-highlight').querySelectorAll('span[data-syntax-token]').length).toBeGreaterThan(0)
    })
    input.setSelectionRange(1, 1)
    fireEvent.select(input)
    const charCursor = screen.getByTestId('terminal-command-cursor')
    expect(charCursor.getAttribute('data-cursor-kind')).toBe('char')
    expect(charCursor.textContent).toBe('i')
    expect(charCursor.className).toContain('hl-cmd')
    expect(visibleText(screen.getByTestId('terminal-command-highlight'))).toBe('git status')

    // Range selection hides the custom block cursor so native selection renders cleanly.
    input.setSelectionRange(0, 3)
    fireEvent.select(input)
    expect(screen.queryByTestId('terminal-command-cursor')).toBeNull()

    // Collapsing selection restores it; IME composition hides it and enables the native caret.
    input.setSelectionRange(10, 10)
    fireEvent.select(input)
    expect(screen.getByTestId('terminal-command-cursor').getAttribute('data-cursor-kind')).toBe('eol')

    fireEvent.compositionStart(input)
    expect(screen.queryByTestId('terminal-command-cursor')).toBeNull()
    expect(input.getAttribute('data-native-caret')).toBe('true')

    fireEvent.compositionEnd(input)
    expect(screen.getByTestId('terminal-command-cursor')).toBeTruthy()
    expect(input.getAttribute('data-native-caret')).toBeNull()

    // Blurring switches back to the unfocused outline cursor.
    fireEvent.blur(input)
    expect(screen.getByTestId('terminal-command-cursor').getAttribute('data-cursor-state')).toBe('outline')
  })

  it('focuses the textarea when clicking the prompt chrome', () => {
    render(withPreferences(() => (
      <TerminalCommandInput value="" shell="bash" onInput={() => {}} />
    )))

    const input = screen.getByTestId('terminal-initial-command')
    const prompt = screen.getByTestId('terminal-command-prompt')
    fireEvent.mouseDown(prompt)
    expect(document.activeElement).toBe(input)
  })

  it('coalesces rapid edits into a single follow-up tokenize request while one is in flight', async () => {
    const first = deferred<CachedToken[][] | null>()
    const second = deferred<CachedToken[][] | null>()
    mockTokenizeUncached
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise)

    const [value, setValue] = createSignal('g')
    render(withPreferences(() => (
      <TerminalCommandInput value={value()} shell="bash" onInput={setValue} />
    )))
    expect(mockTokenizeUncached).toHaveBeenCalledTimes(1)

    // Three edits arrive before the first worker call finishes; only the latest runs next.
    setValue('gi')
    setValue('git')
    setValue('git status')
    expect(mockTokenizeUncached).toHaveBeenCalledTimes(1)

    first.resolve([
      [
        { content: 'g', className: 'hl-cmd' },
      ],
    ])
    await waitFor(() => expect(mockTokenizeUncached).toHaveBeenCalledTimes(2))
    expect(mockTokenizeUncached.mock.calls[1]?.[1]).toBe('git status')

    second.resolve([
      [
        { content: 'git', className: 'hl-cmd' },
        { content: ' status' },
      ],
    ])
    await waitFor(() => {
      expect(screen.getByTestId('terminal-command-highlight').querySelector('span[data-syntax-token]')?.textContent).toBe('git')
    })
  })

  it('renders an EOL cursor before a newline and keeps surrogate-pair characters intact under the block cursor', () => {
    const [value, setValue] = createSignal('echo a \\\n  🚀')
    render(withPreferences(() => (
      <TerminalCommandInput value={value()} shell="bash" onInput={setValue} />
    )))

    const input = screen.getByTestId('terminal-initial-command') as HTMLTextAreaElement
    // Caret right before `\n` on line 1 renders an EOL block without swallowing the newline.
    input.setSelectionRange(8, 8)
    fireEvent.select(input)
    expect(screen.getByTestId('terminal-command-cursor').getAttribute('data-cursor-kind')).toBe('eol')
    expect(visibleText(screen.getByTestId('terminal-command-highlight'))).toBe('echo a \\\n  🚀')

    // Caret on the surrogate-pair emoji wraps the whole code point, not a lone UTF-16 half.
    input.setSelectionRange(11, 11)
    fireEvent.select(input)
    const emojiCursor = screen.getByTestId('terminal-command-cursor')
    expect(emojiCursor.getAttribute('data-cursor-kind')).toBe('char')
    expect(emojiCursor.textContent).toBe('🚀')
    expect(visibleText(screen.getByTestId('terminal-command-highlight'))).toBe('echo a \\\n  🚀')
  })

  it('hides the block cursor and ignores prompt clicks while disabled', () => {
    render(withPreferences(() => (
      <TerminalCommandInput value="git status" shell="bash" disabled onInput={() => {}} />
    )))

    const box = screen.getByTestId('terminal-command-box')
    expect(box.getAttribute('data-disabled')).toBe('true')
    expect(screen.queryByTestId('terminal-command-cursor')).toBeNull()

    fireEvent.mouseDown(screen.getByTestId('terminal-command-prompt'))
    expect(document.activeElement).not.toBe(screen.getByTestId('terminal-initial-command'))
  })

  it('keeps multi-codepoint grapheme clusters intact under the block cursor and resets composing on blur or disable', () => {
    const [value, setValue] = createSignal('echo e\u0301 👨‍👩‍👧‍👦')
    const [disabled, setDisabled] = createSignal(false)
    render(withPreferences(() => (
      <TerminalCommandInput value={value()} shell="bash" disabled={disabled()} onInput={setValue} />
    )))

    const input = screen.getByTestId('terminal-initial-command') as HTMLTextAreaElement
    // Caret on NFD combining character keeps base + combining mark together.
    input.setSelectionRange(5, 5)
    fireEvent.select(input)
    expect(screen.getByTestId('terminal-command-cursor').textContent).toBe('e\u0301')

    // Caret on ZWJ family emoji keeps the entire grapheme cluster together.
    input.setSelectionRange(8, 8)
    fireEvent.select(input)
    expect(screen.getByTestId('terminal-command-cursor').textContent).toBe('👨‍👩‍👧‍👦')

    // Blurring mid-composition clears composing so the custom block cursor returns.
    fireEvent.compositionStart(input)
    expect(input.getAttribute('data-native-caret')).toBe('true')
    fireEvent.blur(input)
    expect(input.getAttribute('data-native-caret')).toBeNull()
    expect(screen.getByTestId('terminal-command-cursor')).toBeTruthy()

    // Disabling mid-composition clears composing so re-enabling restores the block cursor.
    fireEvent.compositionStart(input)
    expect(input.getAttribute('data-native-caret')).toBe('true')
    setDisabled(true)
    expect(input.getAttribute('data-native-caret')).toBeNull()
    setDisabled(false)
    expect(screen.getByTestId('terminal-command-cursor')).toBeTruthy()
  })
})

describe('TerminalCommandInput in another form', () => {
  it('has the name, the hint, the test ID, the height, and the fault of its host', () => {
    render(withPreferences(() => (
      <>
        <TerminalCommandInput value="" shell="/bin/zsh" onInput={() => {}} label="Only if" placeholder="Without a command" testId="condition" maxHeight={320} ariaInvalid ariaDescribedBy="fault" />
        <p id="fault">Too long.</p>
      </>
    )))
    const field = screen.getByLabelText('Only if')
    expect(field).toHaveAttribute('data-testid', 'condition')
    expect(field).toHaveAttribute('placeholder', 'Without a command')
    expect(visibleText(screen.getByTestId('terminal-command-highlight'))).toBe('Without a command')
    expect(field).toHaveAccessibleDescription('Too long.')
    expect(field).toHaveAttribute('aria-invalid', 'true')
    expect(screen.getByTestId('terminal-command-box').style.getPropertyValue('--term-cmd-max-height')).toBe('320px')
  })

  it('keeps the look of the launcher without them', () => {
    render(withPreferences(() => <TerminalCommandInput value="" shell="" onInput={() => {}} />))
    const field = screen.getByTestId('terminal-initial-command')
    expect(field).toHaveAccessibleName('Initial command')
    expect(field).toHaveAttribute('placeholder', 'Run a command on start (optional)')
    expect(field).not.toHaveAttribute('aria-invalid')
    expect(screen.getByTestId('terminal-command-box').style.getPropertyValue('--term-cmd-max-height')).toBe('160px')
  })
})
