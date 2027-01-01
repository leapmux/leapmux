// @vitest-environment jsdom
import type { SideChatsFixture } from '~/test-support/sideChats'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { Terminal } from '@xterm/xterm'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { copyTextToClipboard } from '~/lib/clipboard'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { SideChatsContext } from '~/stores/sideChats.store'
import { fakeDraftCommentsStore } from '~/test-support/fileReview'
import { stubMatchMedia } from '~/test-support/matchMediaStub'
import { sideChatsFixture } from '~/test-support/sideChats'
import { scrollBufferToTop } from '~/test-support/xtermScroll'
import { TerminalSelectionToolbar } from './TerminalSelectionToolbar'

vi.mock('~/lib/clipboard', () => ({ copyTextToClipboard: vi.fn(async () => true) }))

describe('TerminalSelectionToolbar', () => {
  let f: SideChatsFixture
  let terminal: Terminal
  let host: HTMLDivElement
  const insert = vi.fn(() => true)
  const addComment = vi.fn(async () => ({} as never))
  const [enabled, setEnabled] = createSignal(true)
  const [archived, setArchived] = createSignal(false)

  const write = (text: string) => new Promise<void>(resolve => terminal.write(text, resolve))

  beforeEach(async () => {
    stubMatchMedia()
    HTMLElement.prototype.showPopover ??= () => {}
    setEnabled(true)
    setArchived(false)
    insert.mockReset().mockReturnValue(true)
    addComment.mockClear()
    vi.mocked(copyTextToClipboard).mockClear()
    // jsdom has no layout, and xterm gives a mouse event a cell only after it measured a character: 32 of them in a
    // row, here with 10 px by 20 px for each one.
    vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockImplementation(function (this: HTMLElement) {
      return this.classList.contains('xterm-char-measure-element') ? 320 : 0
    })
    vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockImplementation(function (this: HTMLElement) {
      return this.classList.contains('xterm-char-measure-element') ? 20 : 0
    })
    f = sideChatsFixture()
    host = document.createElement('div')
    document.body.appendChild(host)
    terminal = new Terminal({ cols: 40, rows: 6, scrollback: 100 })
    terminal.open(host)
    host.getBoundingClientRect = () => new DOMRect(0, 0, 400, 120)
    const xtermScreen = terminal.element!.querySelector<HTMLElement>('.xterm-screen')!
    xtermScreen.getBoundingClientRect = () => new DOMRect(0, 0, 400, 120)
    xtermScreen.style.padding = '0px'
    await write('FAIL TestBackoff\r\n  got 87ms\r\nok')
    render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={fakeDraftCommentsStore({ addComment })}>
          <ContextSelectionComposer.Provider value={() => ({ title: 'Planner', insert, formatSourcePath: path => path })}>
            <SideChatsContext.Provider value={f.store}>
              <TerminalSelectionToolbar
                terminal={terminal}
                host={host}
                source={{ workerId: 'worker', terminalId: 't-1', title: 'zsh', workingDir: '/repo' }}
                enabled={enabled()}
                workspaceArchived={archived()}
              />
            </SideChatsContext.Provider>
          </ContextSelectionComposer.Provider>
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))
  })
  afterEach(() => {
    cleanup()
    f.dispose()
    terminal.dispose()
    document.body.replaceChildren()
    vi.restoreAllMocks()
  })

  const TEXT = 'FAIL TestBackoff\n  got 87ms'
  const selectFailure = () => terminal.selectLines(0, 1)
  const toolbar = () => screen.queryByTestId('quote-selection-popover')
  const click = (action: string) => fireEvent.click(screen.getByTestId(`${action}-selection-button`))
  /** A mouse event in the middle of the first row, at the left edge of a column. */
  const mouseAt = (column: number, init: MouseEventInit = {}) => ({ clientX: column * 10, clientY: 10, detail: 1, ...init })
  const press = (column: number, init?: MouseEventInit) => fireEvent.mouseDown(terminal.element!, mouseAt(column, init))
  const release = (column: number, init?: MouseEventInit) => fireEvent.mouseUp(document, mouseAt(column, init))
  /** Selects the columns from `start` up to `end` of the first row with the mouse. */
  const drag = (start: number, end: number) => {
    press(start)
    fireEvent.mouseMove(document, mouseAt(end))
    release(end)
  }

  it('opens on a selection, closes without one, and closes at the next press', () => {
    expect(toolbar()).not.toBeInTheDocument()
    selectFailure()
    expect(toolbar()).toBeInTheDocument()
    terminal.clearSelection()
    expect(toolbar()).not.toBeInTheDocument()
    selectFailure()
    fireEvent.mouseDown(host)
    expect(toolbar()).not.toBeInTheDocument()
  })

  it('opens again after a drag over the same cells, for which xterm reports no change', async () => {
    const onSelectionChange = vi.fn()
    drag(0, 4)
    expect(toolbar()).toBeInTheDocument()
    click('copy')
    expect(copyTextToClipboard).toHaveBeenCalledExactlyOnceWith('FAIL')
    await waitFor(() => expect(toolbar()).not.toBeInTheDocument())

    terminal.onSelectionChange(onSelectionChange)
    press(0)
    fireEvent.mouseMove(document, mouseAt(4))
    expect(toolbar()).not.toBeInTheDocument()
    release(4)
    expect(onSelectionChange).not.toHaveBeenCalled()
    expect(terminal.getSelection()).toBe('FAIL')
    expect(toolbar()).toBeInTheDocument()
    click('quote')
    expect(insert).toHaveBeenCalledExactlyOnceWith('```\nFAIL\n```')
  })

  it('stays open during a right press and a middle press, which keep the selection', () => {
    drag(0, 4)
    for (const button of [1, 2]) {
      press(2, { button })
      expect(terminal.getSelection()).toBe('FAIL')
      expect(toolbar()).toBeInTheDocument()
      release(2, { button })
      expect(toolbar()).toBeInTheDocument()
    }
  })

  it('stays closed after a press that ends the selection, and after one that Find or another tab interrupts', () => {
    drag(0, 4)
    press(2)
    release(2)
    expect(terminal.hasSelection()).toBe(false)
    expect(toolbar()).not.toBeInTheDocument()

    press(0)
    fireEvent.mouseMove(document, mouseAt(4))
    setEnabled(false)
    release(4)
    expect(terminal.getSelection()).toBe('FAIL')
    expect(toolbar()).not.toBeInTheDocument()
    setEnabled(true)
    expect(toolbar()).toBeInTheDocument()
  })

  it('hides while the rows are out of view, and shows again when they come back', async () => {
    selectFailure()
    await write('\r\n'.repeat(20))
    // xterm draws nothing in jsdom, so it reports no render. A scroll places the toolbar in the same way.
    fireEvent.scroll(host)
    await waitFor(() => expect(toolbar()).toHaveStyle({ visibility: 'hidden' }))
    scrollBufferToTop(terminal)
    fireEvent.scroll(host)
    await waitFor(() => expect(toolbar()).not.toHaveStyle({ visibility: 'hidden' }))
  })

  it('hides while Find is open or the panel is off screen', () => {
    selectFailure()
    setEnabled(false)
    expect(toolbar()).not.toBeInTheDocument()
    setEnabled(true)
    expect(toolbar()).toBeInTheDocument()
    terminal.clearSelection()
    setEnabled(false)
    selectFailure()
    expect(toolbar()).not.toBeInTheDocument()
  })

  it.each(['quote', 'paste'])('inserts the text as a code block with %s, and keeps the selection after a refusal', (action) => {
    selectFailure()
    insert.mockReturnValueOnce(false)
    click(action)
    expect(terminal.hasSelection()).toBe(true)
    expect(toolbar()).toBeInTheDocument()
    click(action)
    expect(insert).toHaveBeenLastCalledWith(`\`\`\`\n${TEXT}\n\`\`\``)
    expect(terminal.hasSelection()).toBe(false)
    expect(toolbar()).not.toBeInTheDocument()
  })

  it('uses the text of the selection after a program draws over the rows', async () => {
    selectFailure()
    await write('\x1B[1;1Hredrawn by a program')
    click('copy')
    expect(copyTextToClipboard).toHaveBeenCalledExactlyOnceWith(TEXT)
    await waitFor(() => expect(terminal.hasSelection()).toBe(false))
  })

  it('asks in a floating side chat about the terminal', () => {
    selectFailure()
    click('side-chat')
    const [chat] = f.store.floating()
    expect(chat?.source).toMatchObject({
      workerId: 'worker',
      excerpt: TEXT,
      subject: { case: 'anchor', value: { target: { case: 'terminal', value: { terminalId: 't-1', terminalTitle: 'zsh', workingDir: '/repo', lineCount: 2 } } } },
    })
    expect(terminal.hasSelection()).toBe(false)
  })

  it('comments on the selection in a floating editor that shows the text', async () => {
    selectFailure()
    click('comment')
    const editor = screen.getByTestId('floating-comment-popover')
    expect(editor).toHaveTextContent('Terminal zsh, 2 lines')
    expect(editor.querySelector('blockquote')?.textContent).toBe(TEXT)
    expect(toolbar()).not.toBeInTheDocument()
    fireEvent.click(screen.getByTestId('floating-comment-close'))
    expect(screen.queryByTestId('floating-comment-popover')).not.toBeInTheDocument()
  })

  it('disables Comment in an archived workspace, and keeps Copy', () => {
    setArchived(true)
    selectFailure()
    expect(screen.getByTestId('comment-selection-button')).toBeDisabled()
    expect(screen.getByTestId('copy-selection-button')).toBeEnabled()
  })
})
