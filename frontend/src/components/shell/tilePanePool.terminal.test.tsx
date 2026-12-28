// @vitest-environment jsdom
import type { TerminalInstance } from '~/lib/terminal'
import type { TerminalTab } from '~/stores/tab.types'
import { render, waitFor } from '@solidjs/testing-library'
import { batch, createMemo, createSignal } from 'solid-js'
import { beforeAll, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { localStorageClearForTests } from '~/lib/browserStorage'
import { createTerminalResizer } from '~/lib/terminalResizer'
import { webglPool } from '~/lib/webglTerminalPool'
import { tabKey } from '~/stores/tab.helpers'
import { stubMatchMedia } from '~/test-support/matchMediaStub'
import { createMockXtermDom } from '~/test-support/xtermDom'
import { createTilePanePool } from './tilePanePool'

const mockCreateTerminalInstance = vi.fn()

vi.mock('~/lib/clipboard', () => ({
  copyTextToClipboard: vi.fn(async () => true),
}))

vi.mock('~/lib/terminal', async () => {
  const actual = await vi.importActual<typeof import('~/lib/terminal')>('~/lib/terminal')
  return {
    ...actual,
    createTerminalInstance: (...args: unknown[]) => mockCreateTerminalInstance(...args),
  }
})

vi.mock('~/lib/terminalCellBackground', async importOriginal => ({
  ...await importOriginal<typeof import('~/lib/terminalCellBackground')>(),
  matchDomCellBackground: vi.fn(),
}))

const {
  TerminalView,
  disposeTerminalInstance,
  getTerminalInstance,
} = await import('~/components/terminal/TerminalView')

beforeAll(() => {
  globalThis.ResizeObserver ??= class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver
  stubMatchMedia()
})

function makeMockTerminalInstance(): TerminalInstance {
  const { element, textarea } = createMockXtermDom()
  const terminal = {
    element: undefined as HTMLElement | undefined,
    textarea,
    attachCustomKeyEventHandler: vi.fn(),
    onData: vi.fn(() => ({ dispose: () => {} })),
    onUserInput: vi.fn(() => ({ dispose: () => {} })),
    onTitleChange: vi.fn(),
    onBell: vi.fn(),
    open: vi.fn((parent: HTMLElement) => {
      terminal.element = element
      parent.appendChild(element)
    }),
    reset: vi.fn(),
    write: vi.fn((_data: string | Uint8Array, cb?: () => void) => {
      cb?.()
    }),
    focus: vi.fn(),
    selectAll: vi.fn(),
    hasSelection: vi.fn(() => false),
    getSelection: vi.fn(() => ''),
    scrollPages: vi.fn(),
    loadAddon: vi.fn(),
    clearTextureAtlas: vi.fn(),
    options: {},
    buffer: {
      active: {
        type: 'normal',
        length: 0,
        getLine: () => null,
      },
    },
    cols: 80,
    rows: 24,
    resize: vi.fn((cols: number, rows: number) => Object.assign(terminal, { cols, rows })),
    parser: {
      registerOscHandler: vi.fn(),
    },
    dispose: vi.fn(),
  } as any

  return {
    terminal,
    fitAddon: {
      proposeDimensions: vi.fn(() => ({ cols: terminal.cols, rows: terminal.rows })),
    } as any,
    serializeAddon: {
      serialize: vi.fn(),
    } as any,
    replaying: false,
    resizer: createTerminalResizer(terminal),
    webglAllowed: false,
    fontsReady: Promise.resolve(),
    setConfirmLink: vi.fn(),
    dispose: vi.fn(),
  }
}

function makeTerminalTab(id: string, tileId: string): TerminalTab {
  return {
    type: TabType.TERMINAL,
    id,
    title: `Terminal ${id}`,
    workspaceId: 'ws-1',
    tileId,
    position: id,
    pinned: false,
    workerId: 'worker-1',
    workingDir: '/repo',
    screen: new Uint8Array(),
    cols: 80,
    rows: 24,
    hasNotification: false,
  }
}

describe('createTilePanePool cross-tile terminal reparenting', () => {
  beforeEach(() => {
    localStorageClearForTests()
    mockCreateTerminalInstance.mockReset()
    webglPool.disposeAll()
  })

  it('preserves the original TerminalInstance when moving an active terminal tab across tiles', async () => {
    const inst1 = makeMockTerminalInstance()
    const inst2 = makeMockTerminalInstance()
    const instOther = makeMockTerminalInstance()
    mockCreateTerminalInstance
      .mockReturnValueOnce(inst1)
      .mockReturnValueOnce(inst2)
      .mockReturnValueOnce(instOther)

    const term1Tile1 = makeTerminalTab('term-1', 'tile-1')
    const termOtherTile1 = makeTerminalTab('term-other', 'tile-1')
    const term2Tile2 = makeTerminalTab('term-2', 'tile-2')

    const [tile1Tabs, setTile1Tabs] = createSignal<TerminalTab[]>([term1Tile1, termOtherTile1])
    const [tile1ActiveId, setTile1ActiveId] = createSignal<string | null>('term-1')
    const [tile2Tabs, setTile2Tabs] = createSignal<TerminalTab[]>([term2Tile2])
    const [tile2ActiveId, setTile2ActiveId] = createSignal<string | null>('term-2')

    const pool = createTilePanePool({
      isPinnedVisible: (key) => {
        const active1 = tile1ActiveId()
        const active2 = tile2ActiveId()
        return (active1 !== null && key === `${TabType.TERMINAL}:${active1}`)
          || (active2 !== null && key === `${TabType.TERMINAL}:${active2}`)
      },
    })

    const resolveMounted = (tileId: string, tabs: TerminalTab[], current: string | null) => {
      const byKey = new Map(tabs.map(t => [tabKey(t), t]))
      const activeKey = current !== null
        ? `${TabType.TERMINAL}:${current}`
        : null
      return pool.mountedIdsForTile(tileId, tabs.map(tabKey), activeKey)
        .flatMap((key) => {
          const tab = byKey.get(key)
          return tab
            ? [tab]
            : []
        })
    }

    const onInput = vi.fn()
    const onResize = vi.fn(async () => {})
    const onContentReady = vi.fn()

    onTestFinished(() => {
      disposeTerminalInstance('term-1', { captureScreen: false })
      disposeTerminalInstance('term-2', { captureScreen: false })
      disposeTerminalInstance('term-other', { captureScreen: false })
    })

    const { container } = render(() => {
      const tile1Mounted = createMemo(() => resolveMounted('tile-1', tile1Tabs(), tile1ActiveId()))
      const tile2Mounted = createMemo(() => resolveMounted('tile-2', tile2Tabs(), tile2ActiveId()))
      return (
        <PreferencesProvider>
          <div data-testid="tile-1">
            <TerminalView
              terminals={tile1Mounted()}
              isWorkerStreamOnline={() => true}
              activeTerminalId={tile1ActiveId()}
              visible
              tileFocused
              onInput={onInput}
              onResize={onResize}
              onContentReady={onContentReady}
            />
          </div>
          <div data-testid="tile-2">
            <TerminalView
              terminals={tile2Mounted()}
              isWorkerStreamOnline={() => true}
              activeTerminalId={tile2ActiveId()}
              visible
              tileFocused={false}
              onInput={onInput}
              onResize={onResize}
              onContentReady={onContentReady}
            />
          </div>
        </PreferencesProvider>
      )
    })

    const tile1El = container.querySelector<HTMLElement>('[data-testid="tile-1"]')!
    const tile2El = container.querySelector<HTMLElement>('[data-testid="tile-2"]')!

    await waitFor(() => expect(getTerminalInstance('term-1')).toBe(inst1))
    expect(getTerminalInstance('term-2')).toBe(inst2)
    expect(getTerminalInstance('term-other')).toBeUndefined()
    expect(tile1El.contains(inst1.terminal.element!)).toBe(true)
    expect(mockCreateTerminalInstance).toHaveBeenCalledTimes(2)

    // Move term-1 from tile-1 to tile-2 and activate it in tile-2 in one batch.
    const term1Tile2 = makeTerminalTab('term-1', 'tile-2')
    batch(() => {
      setTile1Tabs([termOtherTile1])
      setTile1ActiveId('term-other')
      setTile2Tabs([term2Tile2, term1Tile2])
      setTile2ActiveId('term-1')
    })

    // Flush TerminalView's unmount microtask reparenting check.
    await Promise.resolve()
    await Promise.resolve()

    expect(getTerminalInstance('term-1')).toBe(inst1)
    expect(inst1.dispose).not.toHaveBeenCalled()
    // Only term-other was lazily created on tile-1; term-1 was reparented without recreating.
    expect(mockCreateTerminalInstance).toHaveBeenCalledTimes(3)
    expect(tile2El.contains(inst1.terminal.element!)).toBe(true)
    expect(tile1El.contains(inst1.terminal.element!)).toBe(false)
  })
})
