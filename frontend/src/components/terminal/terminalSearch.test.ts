import type { Terminal } from '@xterm/xterm'
import type { TerminalInstance } from '~/lib/terminal'
import type { TerminalTab } from '~/stores/tab.types'
import { cleanup, render, screen } from '@solidjs/testing-library'
import { createComponent, createSignal } from 'solid-js'
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { createTerminalResizer } from '~/lib/terminalResizer'
import { createManualFrames } from '~/test-support/manualFrames'
import { stubMatchMedia } from '~/test-support/matchMediaStub'
import { createMockXtermDom } from '~/test-support/xtermDom'
import { highlightTerminalMatch, searchTerminalBuffer } from './terminalSearch'

const mockCreateTerminalInstance = vi.fn()
vi.mock('~/lib/terminal', async () => {
  const actual = await vi.importActual<typeof import('~/lib/terminal')>('~/lib/terminal')
  return {
    ...actual,
    createTerminalInstance: (...args: unknown[]) => mockCreateTerminalInstance(...args),
  }
})

const { TerminalView, disposeTerminalInstance, openTerminalFind } = await import('./TerminalView')

beforeAll(() => {
  globalThis.ResizeObserver ??= class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver
  stubMatchMedia()
})

afterEach(() => {
  cleanup()
  disposeTerminalInstance('term-find-focus')
  vi.unstubAllGlobals()
  mockCreateTerminalInstance.mockReset()
})

function makeFakeTerminal(lines: string[]) {
  const scrollToLine = vi.fn()
  const select = vi.fn()
  const disposed: string[] = []
  const registerMarker = vi.fn((offset: number) => ({
    line: offset,
    dispose: () => { disposed.push('marker') },
  }))
  const registerDecoration = vi.fn(() => ({
    dispose: () => { disposed.push('deco') },
  }))
  const terminal = {
    buffer: {
      active: {
        length: lines.length,
        baseY: 0,
        cursorY: 0,
        getLine: (y: number) => (lines[y] !== undefined
          ? { translateToString: () => lines[y]! }
          : undefined),
      },
    },
    scrollToLine,
    select,
    registerMarker,
    registerDecoration,
  } as unknown as Terminal
  return { terminal, scrollToLine, select, registerMarker, registerDecoration, disposed }
}

function makeMockTerminalViewInstance(lines: string[]): TerminalInstance {
  const { element, textarea } = createMockXtermDom()
  const { terminal: baseTerm } = makeFakeTerminal(lines)
  const terminal = Object.assign(baseTerm as unknown as Record<string, unknown>, {
    element: undefined as HTMLElement | undefined,
    textarea,
    attachCustomKeyEventHandler: vi.fn(),
    onData: vi.fn(() => ({ dispose: () => {} })),
    onUserInput: vi.fn(() => ({ dispose: () => {} })),
    onTitleChange: vi.fn(),
    onSelectionChange: vi.fn(() => ({ dispose: () => {} })),
    onRender: vi.fn(() => ({ dispose: () => {} })),
    onResize: vi.fn(() => ({ dispose: () => {} })),
    onBell: vi.fn(),
    open: vi.fn((parent: HTMLElement) => {
      ;(terminal as { element?: HTMLElement }).element = element
      parent.appendChild(element)
    }),
    reset: vi.fn(),
    write: vi.fn((_data: unknown, cb?: () => void) => { cb?.() }),
    focus: vi.fn(() => { textarea.focus() }),
    selectAll: vi.fn(),
    hasSelection: vi.fn(() => false),
    getSelection: vi.fn(() => ''),
    scrollPages: vi.fn(),
    loadAddon: vi.fn(),
    clearTextureAtlas: vi.fn(),
    options: {},
    cols: 80,
    rows: 24,
    resize: vi.fn(),
    parser: { registerOscHandler: vi.fn() },
    dispose: vi.fn(),
  }) as unknown as Terminal
  return {
    terminal,
    fitAddon: {
      proposeDimensions: vi.fn(() => ({ cols: 80, rows: 24 })),
    } as never,
    serializeAddon: {
      serialize: vi.fn(),
    } as never,
    replaying: false,
    resizer: createTerminalResizer(terminal),
    webglSupported: false,
    setConfirmLink: vi.fn(),
    dispose: vi.fn(),
  } as unknown as TerminalInstance
}

describe('terminalSearch', () => {
  it('finds case-insensitive, case-sensitive, whole-word, and regex matches across scrollback lines', () => {
    const { terminal } = makeFakeTerminal([
      'Starting worker retry loop',
      'RETRY_COUNT=3 retrying',
      'Connection established',
    ])

    const insensitive = searchTerminalBuffer(terminal, 'retry')
    expect(insensitive).toEqual([
      { line: 0, col: 16, length: 5 },
      { line: 1, col: 0, length: 5 },
      { line: 1, col: 14, length: 5 },
    ])

    const sensitive = searchTerminalBuffer(terminal, 'RETRY', { caseSensitive: true })
    expect(sensitive).toEqual([{ line: 1, col: 0, length: 5 }])

    const whole = searchTerminalBuffer(terminal, 'retry', { wholeWord: true })
    expect(whole).toEqual([{ line: 0, col: 16, length: 5 }])

    const regex = searchTerminalBuffer(terminal, 'RETRY_[A-Z]+=[0-9]+', { regex: true })
    expect(regex).toEqual([{ line: 1, col: 0, length: 13 }])
  })

  it('scrolls, selects, registers decorations, and disposes cleanly', () => {
    const { terminal, scrollToLine, select, registerDecoration, disposed } = makeFakeTerminal([
      'first error',
      'second error',
    ])
    const matches = searchTerminalBuffer(terminal, 'error')
    expect(matches).toHaveLength(2)

    const cleanupHighlight = highlightTerminalMatch(terminal, matches[1], matches)
    expect(scrollToLine).toHaveBeenCalledWith(1)
    expect(select).toHaveBeenCalledWith(7, 1, 5)
    expect(registerDecoration).toHaveBeenCalledTimes(2)

    cleanupHighlight()
    expect(disposed.filter(d => d === 'deco')).toHaveLength(2)
  })

  it('handles empty queries, invalid regex, and zero-length regex safely without looping', () => {
    const { terminal } = makeFakeTerminal(['hello world'])
    expect(searchTerminalBuffer(terminal, '')).toEqual([])
    expect(searchTerminalBuffer(terminal, '[unclosed', { regex: true })).toEqual([])
    expect(searchTerminalBuffer(terminal, '^', { regex: true })).toEqual([])
  })

  it('does not steal focus from terminal-find-input while TerminalView Find is open', async () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)

    const instance = makeMockTerminalViewInstance([
      'boot ok',
      'worker error line',
    ])
    mockCreateTerminalInstance.mockReturnValue(instance)

    const [tileFocused, setTileFocused] = createSignal(true)
    const [visible, setVisible] = createSignal(true)
    const tab: TerminalTab = {
      id: 'term-find-focus',
      type: TabType.TERMINAL,
      title: 'Shell',
      workerId: 'w1',
      workspaceId: 'ws-1',
      workingDir: '/repo',
      status: TerminalStatus.READY,
      contentReady: true,
      cols: 80,
      rows: 24,
    }

    render(() =>
      createComponent(PreferencesProvider, {
        get children() {
          return createComponent(TerminalView, {
            terminals: [tab],
            activeTerminalId: tab.id,
            get visible() { return visible() },
            get tileFocused() { return tileFocused() },
            onInput: vi.fn(),
            onResize: vi.fn(async () => {}),
            onContentReady: vi.fn(),
            isWorkerStreamOnline: () => true,
          })
        },
      }),
    )

    // Flush initial mount focus frame, then reset focus spy.
    frames.runFrames()
    vi.mocked(instance.terminal.focus).mockClear()

    expect(openTerminalFind(tab.id, 'error')).toBe(true)
    await Promise.resolve()

    const findInput = screen.getByTestId('terminal-find-input') as HTMLInputElement
    expect(document.activeElement).toBe(findInput)

    // Visibility and tile-focus toggles while Find is open must not call terminal.focus() or steal focus.
    setTileFocused(false)
    setTileFocused(true)
    setVisible(false)
    setVisible(true)
    frames.runFrames()

    expect(instance.terminal.focus).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(findInput)
  })
})
