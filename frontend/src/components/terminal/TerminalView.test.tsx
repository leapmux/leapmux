// @vitest-environment jsdom
import type { TerminalInstance } from '~/lib/terminal'
import type { TerminalTab } from '~/stores/tab.types'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { Terminal } from '@xterm/xterm'
import { batch, createSignal, untrack } from 'solid-js'
import { createStore } from 'solid-js/store'
import { beforeAll, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { UntrustedLinkConfirmProvider } from '~/components/common/untrustedLinkConfirm'
import { PreferencesProvider, usePreferences } from '~/context/PreferencesContext'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { KEY_BROWSER_PREFS, localStorageClearForTests, localStorageSet } from '~/lib/browserStorage'
import { cancelSoftKeyboardTransfer, hasPendingSoftKeyboardTransfer, primeSoftKeyboardForFocusTransfer } from '~/lib/softKeyboard'
import { attachWebgl, detachWebgl, terminalThemeFor } from '~/lib/terminal'
import { terminalKeyBarStore } from '~/lib/terminalKeyBar'
import { createTerminalResizer } from '~/lib/terminalResizer'
import { applyTheme, DEFAULT_THEME_VALUE } from '~/lib/themeStore'
import { webglPool } from '~/lib/webglTerminalPool'
import { endFocusRequest, keepFocusElsewhere } from '~/stores/focusRequest.store'
import { createWorkerOnlineStore } from '~/stores/workerOnline.store'
import { compositionPreview } from '~/test-support/compositionPreview'
import { createManualFrames } from '~/test-support/manualFrames'
import { stubMatchMedia } from '~/test-support/matchMediaStub'
import { createMockXtermDom } from '~/test-support/xtermDom'

const mockCreateTerminalInstance = vi.fn()
const mockCopyTextToClipboard = vi.fn(async () => true)
let mockIsMac = false
// Overridable only where a test needs to drive the disposal-capture guard; the
// default delegates to the real implementation so every other suite is
// unaffected.
const mockBufferHasVisibleContent = vi.fn<(t: unknown) => boolean | undefined>(() => undefined)
const mockSerializeXtermBuffer = vi.fn<(i: unknown) => Uint8Array | undefined>(() => undefined)

vi.mock('~/lib/clipboard', () => ({
  copyTextToClipboard: (...args: unknown[]) => mockCopyTextToClipboard(...(args as [])),
}))

vi.mock('~/lib/shortcuts/platform', async () => {
  const actual = await vi.importActual<typeof import('~/lib/shortcuts/platform')>('~/lib/shortcuts/platform')
  return {
    ...actual,
    isMac: () => mockIsMac,
  }
})

vi.mock('~/lib/terminal', async () => {
  const actual = await vi.importActual<typeof import('~/lib/terminal')>('~/lib/terminal')
  return {
    ...actual,
    createTerminalInstance: (...args: unknown[]) => mockCreateTerminalInstance(...args),
    bufferHasVisibleContent: (t: unknown) => mockBufferHasVisibleContent(t) ?? actual.bufferHasVisibleContent(t as never),
    serializeXtermBuffer: (i: unknown) => mockSerializeXtermBuffer(i) ?? actual.serializeXtermBuffer(i as never),
  }
})

const mockMatchDomCellBackground = vi.fn()
vi.mock('~/lib/terminalCellBackground', async importOriginal => ({
  ...await importOriginal<typeof import('~/lib/terminalCellBackground')>(),
  matchDomCellBackground: (terminal: unknown) => mockMatchDomCellBackground(terminal),
}))

const {
  TerminalView,
  addTerminalDeactivatedListener,
  addTerminalInstanceReadyListener,
  focusedTerminalId,
  getTerminalInstance,
  openTerminalFind,
  disposeTerminalInstance,
  setTerminalScreenSink,
  writeToTerminalInstance,
  writeToFocusedTerminal,
  pageScrollTerminalInstance,
  pageScrollFocusedTerminal,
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
  let bellHandler: (() => void) | undefined
  // Provide xterm's `.xterm > .xterm-screen > .xterm-helpers > textarea` shape
  // so `attachTerminalIme` binds on `terminal.element` and positions its preview
  // against `terminal.textarea`.
  const { element, textarea } = createMockXtermDom()

  const terminal = {
    // Undefined until open(), exactly as real xterm behaves — TerminalView
    // branches on it to tell a first mount from a re-parent.
    element: undefined as HTMLElement | undefined,
    textarea,
    attachCustomKeyEventHandler: vi.fn(),
    // Real xterm's onData returns an IDisposable; the IME layer disposes it.
    onData: vi.fn(() => ({
      dispose: () => {},
    })),
    onUserInput: vi.fn(() => ({
      dispose: () => {},
    })),
    onTitleChange: vi.fn(),
    onSelectionChange: vi.fn(() => ({ dispose: () => {} })),
    onRender: vi.fn(() => ({ dispose: () => {} })),
    onResize: vi.fn(() => ({ dispose: () => {} })),
    onBell: vi.fn((cb: () => void) => {
      bellHandler = cb
    }),
    open: vi.fn((parent: HTMLElement) => {
      terminal.element = element
      parent.appendChild(element)
    }),
    reset: vi.fn(),
    write: vi.fn((data: string | Uint8Array, cb?: () => void) => {
      const text = typeof data === 'string'
        ? data
        : new TextDecoder().decode(data)
      if (text.includes('\x07')) {
        bellHandler?.()
      }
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
      // The container fits the size that the terminal has, until a test changes it.
      proposeDimensions: vi.fn(() => ({ cols: terminal.cols, rows: terminal.rows })),
    } as any,
    serializeAddon: {
      serialize: vi.fn(),
    } as any,
    replaying: false,
    resizer: createTerminalResizer(terminal),
    // WebGL-ineligible so the shared pool never tries to attach a real context
    // to this mock during the on-screen effect; the acquire/release wiring is
    // still exercised and spyable.
    webglAllowed: false,
    fontsReady: Promise.resolve(),
    setConfirmLink: vi.fn(),
    dispose: vi.fn(),
  }
}

describe('TerminalView', () => {
  beforeEach(() => {
    localStorageClearForTests()
    mockCreateTerminalInstance.mockReset()
    // Reset shared pool state between tests (module-level singleton).
    webglPool.disposeAll()
  })

  it('acquires a pooled WebGL context only for the visible terminal', async () => {
    const instanceA = makeMockTerminalInstance()
    const instanceB = makeMockTerminalInstance()
    mockCreateTerminalInstance
      .mockReturnValueOnce(instanceA)
      .mockReturnValueOnce(instanceB)
    const acquireSpy = vi.spyOn(webglPool, 'acquire')
    const releaseSpy = vi.spyOn(webglPool, 'release')

    const baseTab = {
      type: TabType.TERMINAL as const,
      workspaceId: 'ws-1',
      screen: new Uint8Array(),
    }
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            { id: 'vis-A', ...baseTab },
            { id: 'hid-B', ...baseTab },
          ]}
          activeTerminalId="vis-A"
          visible
          tileFocused
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    // The active + visible terminal claims a slot with focus priority.
    await waitFor(() => {
      expect(acquireSpy).toHaveBeenCalledWith('vis-A', instanceA, { focused: true })
    })
    // The hidden sibling never acquires; it releases instead.
    const acquiredIds = acquireSpy.mock.calls.map(call => call[0])
    expect(acquiredIds).not.toContain('hid-B')
    expect(releaseSpy).toHaveBeenCalledWith('hid-B')

    acquireSpy.mockRestore()
    releaseSpy.mockRestore()
  })

  /**
   * A `TerminalTab` is a join result (see tabView), rebuilt whenever any field it
   * derives from `tabMetadata` changes -- an OSC title the shell emits per prompt,
   * a status transition, a cols/rows write, the MRU stamp every click leaves. When
   * the row list was keyed on that OBJECT, each of those disposed the row and
   * mounted a fresh one, tearing down and re-creating the xterm instance and its
   * pooled WebGL context. It LOOKED fine only because teardown serializes the
   * scrollback and the replacement repaints it.
   */
  it('keeps the terminal container mounted when its tab object is rebuilt', async () => {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    const tab = (title: string): TerminalTab => ({
      id: 'term-1',
      type: TabType.TERMINAL,
      workspaceId: 'ws-1',
      title,
      screen: new Uint8Array(),
    })
    const [terminals, setTerminals] = createSignal<TerminalTab[]>([
      tab('bash'),
    ])

    const { container } = render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={terminals()}
          activeTerminalId="term-1"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    const paneFor = (id: string) => container.querySelector(`[data-terminal-id="${id}"]`)
    await waitFor(() => expect(paneFor('term-1')).not.toBeNull())
    const before = paneFor('term-1')
    const createCalls = mockCreateTerminalInstance.mock.calls.length

    // A fresh object with the SAME id -- exactly what the join hands back after any
    // metadata write on this tab.
    setTerminals([
      tab('zsh — ~/repo'),
    ])
    await Promise.resolve()

    expect(paneFor('term-1'), 'the container is the SAME DOM node').toBe(before)
    expect(mockCreateTerminalInstance, 'and no xterm was re-created').toHaveBeenCalledTimes(createCalls)
  })

  it('hands the link prompt to a cached instance on every mount', async () => {
    // The instance outlives the view, and the prompt it must reach belongs to
    // the app shell -- which an error boundary can replace under it. A prompt
    // installed at construction alone would then leave a click waiting on a
    // dialog that nothing renders.
    const instance = makeMockTerminalInstance()
    const setConfirmLink = instance.setConfirmLink as ReturnType<typeof vi.fn>
    mockCreateTerminalInstance.mockReturnValue(instance)
    const tab = (): TerminalTab => ({
      id: 'term-cached',
      type: TabType.TERMINAL,
      workspaceId: 'ws-1',
      screen: new Uint8Array(),
    } as TerminalTab)
    const view = (confirmLink?: () => Promise<boolean>) => {
      const Body = () => (
        <PreferencesProvider>
          <TerminalView
            isWorkerStreamOnline={() => true}
            terminals={[
              tab(),
            ]}
            activeTerminalId="term-cached"
            visible
            tileFocused={false}
            onInput={vi.fn()}
            onResize={vi.fn()}
            onContentReady={vi.fn()}
          />
        </PreferencesProvider>
      )
      return confirmLink === undefined
        ? <Body />
        : (
            <UntrustedLinkConfirmProvider value={{ confirm: confirmLink, policy: () => ({ confirm: true, trustedDomains: [] }) }}>
              <Body />
            </UntrustedLinkConfirmProvider>
          )
    }

    const first = render(() => view())
    await waitFor(() => expect(setConfirmLink).toHaveBeenCalled())
    const defaultInstalled = setConfirmLink.mock.calls.at(-1)?.[0] as { confirm: (r: unknown) => Promise<boolean> }
    expect(await defaultInstalled.confirm({})).toBe(false)
    first.unmount()

    const second = vi.fn(async () => true)
    setConfirmLink.mockClear()
    render(() => view(second))
    await waitFor(() => expect(setConfirmLink).toHaveBeenCalled())

    // The remount installed a prompt, and it routes to the CURRENT provider.
    const installed = setConfirmLink.mock.calls.at(-1)?.[0] as { confirm: (r: unknown) => Promise<boolean> }
    expect(await installed.confirm({})).toBe(true)
    expect(second).toHaveBeenCalled()
  })

  // Bell during snapshot replay is owned by the worker-side test suite
  // (service/terminal_test.go); TerminalView no longer wires xterm onBell.

  it('offers the close of a terminal that failed to start beside its error', () => {
    const run = vi.fn()
    const startupCloseAction = vi.fn(() => ({ disabled: false, run }))
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id: 'term-failed',
              type: TabType.TERMINAL,
              workspaceId: 'ws-1',
              screen: new Uint8Array(),
              status: TerminalStatus.STARTUP_FAILED,
              startupError: 'exec: not found',
            },
          ]}
          activeTerminalId="term-failed"
          visible
          tileFocused
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
          startupCloseAction={startupCloseAction}
        />
      </PreferencesProvider>
    ))
    expect(screen.getByTestId('terminal-startup-error')).toHaveTextContent('exec: not found')
    fireEvent.click(screen.getByRole('button', { name: 'Close Tab' }))
    expect(startupCloseAction).toHaveBeenCalledWith('term-failed')
    expect(run).toHaveBeenCalledOnce()
  })

  // The overlay covers an xterm that hasn't painted content yet. The
  // label comes from the backend's TerminalStatusChange.startup_message
  // (e.g. "Starting zsh…") so users see the resolved shell name, and
  // falls back to "Starting terminal…" when the message is missing
  // (pre-statusChange, legacy callers, etc.).
  it('renders startupMessage in the terminal startup overlay when provided', async () => {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)

    const { findByTestId, findByText } = render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id: 'term-1',
              type: TabType.TERMINAL,
              workspaceId: 'ws-1',
              status: TerminalStatus.STARTING,
              startupMessage: 'Starting zsh…',
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId="term-1"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    await findByTestId('terminal-startup-overlay')
    expect(await findByText('Starting zsh…')).toBeInTheDocument()
  })

  it('falls back to the default label when startupMessage is missing', async () => {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)

    const { findByTestId, findByText } = render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id: 'term-1',
              type: TabType.TERMINAL,
              workspaceId: 'ws-1',
              status: TerminalStatus.STARTING,
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId="term-1"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    await findByTestId('terminal-startup-overlay')
    expect(await findByText('Starting terminal…')).toBeInTheDocument()
  })

  it('does not show the startup overlay for an exited terminal without restored screen bytes', async () => {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)

    const { queryByTestId, queryByText } = render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id: 'term-exited-empty',
              type: TabType.TERMINAL,
              workspaceId: 'ws-1',
              status: TerminalStatus.EXITED,
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId="term-exited-empty"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    await waitFor(() => {
      expect(instance.terminal.open).toHaveBeenCalled()
    })

    expect(queryByTestId('terminal-startup-overlay')).toBeNull()
    expect(queryByText('Starting terminal…')).toBeNull()
  })

  // A READY terminal of an offline worker shows DISCONNECTED, the client's own
  // status. Its buffer is what the user can read, so it gets no "Starting
  // terminal" overlay either, even with no screen bytes restored.
  it('does not show the startup overlay for a disconnected terminal without restored screen bytes', async () => {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)

    const { queryByTestId } = render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={workerId => workerId !== 'w-offline'}
          terminals={[
            {
              id: 'term-disconnected-empty',
              type: TabType.TERMINAL,
              workspaceId: 'ws-1',
              workerId: 'w-offline',
              status: TerminalStatus.READY,
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId="term-disconnected-empty"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    await waitFor(() => {
      expect(instance.terminal.open).toHaveBeenCalled()
    })

    expect(queryByTestId('terminal-startup-overlay')).toBeNull()
  })

  // Only READY becomes DISCONNECTED. A shell that was still starting when the
  // worker went away keeps the overlay that states what it waits for.
  it('keeps the startup overlay of a STARTING terminal of an offline worker', async () => {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)

    const { findByTestId } = render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => false}
          terminals={[
            {
              id: 'term-starting-offline',
              type: TabType.TERMINAL,
              workspaceId: 'ws-1',
              workerId: 'w-offline',
              status: TerminalStatus.STARTING,
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId="term-starting-offline"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    expect(await findByTestId('terminal-startup-overlay')).toBeInTheDocument()
  })

  // A reconnect clears DISCONNECTED with no change to the tab, so the row must
  // follow the store. Before the shell paints, the overlay is back.
  it('follows the worker back online without a change to the tab', async () => {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    const workerOnline = createWorkerOnlineStore()
    workerOnline.setOnline('w-1', false)

    const { findByTestId, queryByTestId } = render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={workerOnline.isOnline}
          terminals={[
            {
              id: 'term-back-online',
              type: TabType.TERMINAL,
              workspaceId: 'ws-1',
              workerId: 'w-1',
              status: TerminalStatus.READY,
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId="term-back-online"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => {
      expect(instance.terminal.open).toHaveBeenCalled()
    })
    expect(queryByTestId('terminal-startup-overlay')).toBeNull()

    workerOnline.setOnline('w-1', true)

    expect(await findByTestId('terminal-startup-overlay')).toBeInTheDocument()
  })

  // Closing a single tab must dispose exactly that terminal's xterm
  // instance (releasing its WebGL context, scrollback, and listener
  // refs) and leave other tabs' instances intact. The disposal is
  // driven by TerminalView's tabs-diff effect, not by the full-unmount
  // onCleanup — a workspace switch is a separate path.
  it('disposes a terminal instance when explicitly closed', async () => {
    const instanceA = makeMockTerminalInstance()
    const instanceB = makeMockTerminalInstance()
    // createTerminalInstance is called once per new terminal; return in
    // the order TerminalContainer mounts them.
    mockCreateTerminalInstance
      .mockReturnValueOnce(instanceA)
      .mockReturnValueOnce(instanceB)

    const baseTab = {
      type: TabType.TERMINAL as const,
      workspaceId: 'ws-1',
      screen: new Uint8Array(),
    }
    const [terminals, setTerminals] = createSignal<TerminalTab[]>([
      { id: 'dispose-test-A', ...baseTab },
      { id: 'dispose-test-B', ...baseTab },
    ])

    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={terminals()}
          activeTerminalId="dispose-test-A"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    await waitFor(() => {
      expect(getTerminalInstance('dispose-test-A')).toBe(instanceA)
      expect(getTerminalInstance('dispose-test-B')).toBe(instanceB)
    })

    // Mirror the production close path: explicit dispose, then drop the
    // tab from the prop list. With per-view ownership tracking, removing
    // alone does not auto-dispose (the id may have moved to another tile).
    const releaseSpy = vi.spyOn(webglPool, 'release')
    disposeTerminalInstance('dispose-test-A')
    setTerminals([
      { id: 'dispose-test-B', ...baseTab },
    ])

    expect(getTerminalInstance('dispose-test-A')).toBeUndefined()
    expect(instanceA.dispose).toHaveBeenCalledTimes(1)
    // Disposal must also relinquish the pool's WebGL slot synchronously.
    expect(releaseSpy).toHaveBeenCalledWith('dispose-test-A', { dispose: true })
    // B stays live — only the closed tab's instance should be disposed.
    expect(getTerminalInstance('dispose-test-B')).toBe(instanceB)
    expect(instanceB.dispose).not.toHaveBeenCalled()
    releaseSpy.mockRestore()
  })

  it('moves the pooled WebGL context when the active terminal changes', async () => {
    const instanceA = makeMockTerminalInstance()
    const instanceB = makeMockTerminalInstance()
    mockCreateTerminalInstance
      .mockReturnValueOnce(instanceA)
      .mockReturnValueOnce(instanceB)

    const baseTab = {
      type: TabType.TERMINAL as const,
      workspaceId: 'ws-1',
      screen: new Uint8Array(),
    }
    const [activeId, setActiveId] = createSignal('switch-A')
    const acquireSpy = vi.spyOn(webglPool, 'acquire')
    const releaseSpy = vi.spyOn(webglPool, 'release')

    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            { id: 'switch-A', ...baseTab },
            { id: 'switch-B', ...baseTab },
          ]}
          activeTerminalId={activeId()}
          visible
          tileFocused
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    // Initially A is the visible tab and claims the slot.
    await waitFor(() => {
      expect(acquireSpy).toHaveBeenCalledWith('switch-A', instanceA, { focused: true })
    })

    // Switch the active tab to B: A must relinquish its slot, B must claim one.
    setActiveId('switch-B')
    await waitFor(() => {
      expect(acquireSpy).toHaveBeenCalledWith('switch-B', instanceB, { focused: true })
    })
    expect(releaseSpy).toHaveBeenCalledWith('switch-A')

    acquireSpy.mockRestore()
    releaseSpy.mockRestore()
  })

  it('keeps focus outside the terminal when its active tab receives new metadata', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    onTestFinished(() => {
      vi.unstubAllGlobals()
    })
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    const [tab, setTab] = createSignal<TerminalTab>({
      id: 'active',
      type: TabType.TERMINAL,
      workspaceId: 'ws-1',
      status: TerminalStatus.READY,
    })
    const [focused, setFocused] = createSignal(true)
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            tab(),
          ]}
          activeTerminalId={tab().id}
          visible={tab().type === TabType.TERMINAL}
          tileFocused={focused()}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))
    frames.runFrames()
    expect(instance.terminal.focus).toHaveBeenCalledOnce()

    setTab(current => ({ ...current, ptyTitle: 'Build host' }))
    frames.runFrames()
    expect(instance.terminal.focus).toHaveBeenCalledOnce()

    setFocused(false)
    frames.runFrames()
    setFocused(true)
    frames.runFrames()
    expect(instance.terminal.focus).toHaveBeenCalledTimes(2)
  })

  it('uses Default Dark and 14 px font size by default even when the UI is light', () => {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    const matchMedia = stubMatchMedia()

    try {
      applyTheme({ ...DEFAULT_THEME_VALUE, mode: 'light' })
      const { container } = render(() => (
        <PreferencesProvider>
          <TerminalView
            isWorkerStreamOnline={() => true}
            terminals={[
              {
                id: 'default-dark-tab',
                type: TabType.TERMINAL as const,
                workspaceId: 'ws-1',
                screen: new Uint8Array(),
              },
            ]}
            activeTerminalId="default-dark-tab"
            visible
            tileFocused
            onInput={vi.fn()}
            onResize={vi.fn()}
            onContentReady={vi.fn()}
          />
        </PreferencesProvider>
      ))

      expect(mockCreateTerminalInstance).toHaveBeenCalledWith(expect.objectContaining({
        fontSize: 14,
        theme: terminalThemeFor('default', 'dark', undefined, true),
      }))
      expect(container.firstElementChild?.getAttribute('data-theme')).toBe('dark')
    }
    finally {
      applyTheme(DEFAULT_THEME_VALUE)
      matchMedia.restore()
    }
  })

  it('re-applies a genuine terminal-theme change to every live instance', async () => {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    localStorageSet(KEY_BROWSER_PREFS, {
      terminalTheme: { name: 'match-ui', mode: 'match-ui' },
    })

    // Drive an OS prefers-color-scheme flip through the change handler the view
    // registers. With match-ui terminal theme + system UI theme the resolved
    // theme follows the OS, so this exercises the (guarded) theme effect end to
    // end. matchMedia starts in light.
    const matchMedia = stubMatchMedia()
    const colorScheme = () => matchMedia.handlersFor('(prefers-color-scheme: dark)')[0]

    try {
      // `themeStore` owns the one prefers-color-scheme subscription and
      // re-subscribes on a UI MODE change -- the seam that lets a host install
      // `matchMedia` after the module was imported. This module is imported
      // statically (through PreferencesContext), so it was built before
      // `stubMatchMedia()` ran and holds no listener until nudged.
      applyTheme({ ...DEFAULT_THEME_VALUE, mode: 'light' })
      applyTheme(DEFAULT_THEME_VALUE)

      const baseTab = {
        type: TabType.TERMINAL as const,
        workspaceId: 'ws-1',
        screen: new Uint8Array(),
      }
      render(() => (
        <PreferencesProvider>
          <TerminalView
            isWorkerStreamOnline={() => true}
            terminals={[
              { id: 'theme-A', ...baseTab },
            ]}
            activeTerminalId="theme-A"
            visible
            tileFocused
            onInput={vi.fn()}
            onResize={vi.fn()}
            onContentReady={vi.fn()}
          />
        </PreferencesProvider>
      ))

      await waitFor(() => expect(colorScheme()).toBeDefined())

      // Flip the OS to dark: the effect's change guard must let a genuine
      // change through and re-apply the dark theme to the live instance.
      colorScheme()!({ matches: true })
      await waitFor(() => {
        expect(instance.terminal.options.theme).toBe(terminalThemeFor('default', 'dark', undefined, true))
      })

      // Flip back to light: a second genuine change must also propagate,
      // proving the guard updates its last-applied theme rather than latching
      // on the first one it saw.
      colorScheme()!({ matches: false })
      await waitFor(() => {
        expect(instance.terminal.options.theme).toBe(terminalThemeFor('default', 'light', undefined, true))
      })
    }
    finally {
      matchMedia.restore()
    }
  })

  it('writes each instance theme once on a change, not once per mounted view', async () => {
    // Two tiles (two TerminalView instances) share the module-level `instances`
    // map, so BOTH views' theme effects iterate BOTH instances on a theme flip.
    // The per-instance guard must collapse that to one write per instance
    // instead of tiles x instances writes (each xterm theme write rebuilds the
    // color table). Count writes via a defined accessor on each mock.
    function withThemeCounter(inst: TerminalInstance): () => number {
      let stored: unknown
      let writes = 0
      Object.defineProperty(inst.terminal, 'options', {
        configurable: true,
        value: Object.defineProperties({} as Record<string, unknown>, {
          theme: {
            configurable: true,
            get: () => stored,
            set: (v: unknown) => {
              stored = v
              writes++
            },
          },
        }),
      })
      return () => writes
    }

    const instanceA = makeMockTerminalInstance()
    const instanceB = makeMockTerminalInstance()
    localStorageSet(KEY_BROWSER_PREFS, {
      terminalTheme: { name: 'match-ui', mode: 'match-ui' },
    })
    const writesA = withThemeCounter(instanceA)
    const writesB = withThemeCounter(instanceB)
    mockCreateTerminalInstance
      .mockReturnValueOnce(instanceA)
      .mockReturnValueOnce(instanceB)

    // Collect every view's prefers-color-scheme handler so we can flip both.
    const matchMedia = stubMatchMedia()
    const colorSchemeHandlers = () => matchMedia.handlersFor('(prefers-color-scheme: dark)')

    try {
      // Same reason as the test above: nudge `themeStore` so its one
      // subscription lands on the stub this test just installed.
      applyTheme({ ...DEFAULT_THEME_VALUE, mode: 'light' })
      applyTheme(DEFAULT_THEME_VALUE)

      const baseTab = {
        type: TabType.TERMINAL as const,
        workspaceId: 'ws-1',
        screen: new Uint8Array(),
      }
      render(() => (
        <PreferencesProvider>
          <TerminalView
            isWorkerStreamOnline={() => true}
            terminals={[
              { id: 'themed-A', ...baseTab },
            ]}
            activeTerminalId="themed-A"
            visible
            tileFocused
            onInput={vi.fn()}
            onResize={vi.fn()}
            onContentReady={vi.fn()}
          />
          <TerminalView
            isWorkerStreamOnline={() => true}
            terminals={[
              { id: 'themed-B', ...baseTab },
            ]}
            activeTerminalId="themed-B"
            visible
            tileFocused
            onInput={vi.fn()}
            onResize={vi.fn()}
            onContentReady={vi.fn()}
          />
        </PreferencesProvider>
      ))

      // Both views mount, both register a handler, both instances exist.
      await waitFor(() => {
        // ONE app-lifetime subscription, not one per tile. Two mounted views
        // used to install two listeners for a question with one answer.
        expect(colorSchemeHandlers()).toHaveLength(1)
        expect(getTerminalInstance('themed-A')).toBe(instanceA)
        expect(getTerminalInstance('themed-B')).toBe(instanceB)
      })

      // The mount-time application (light) already exercised the guard across
      // both views; zero the counters so we measure only the flip below.
      const baselineA = writesA()
      const baselineB = writesB()

      // Flip the OS to dark and drive every view's handler.
      for (const handler of colorSchemeHandlers())
        handler({ matches: true })

      await waitFor(() => {
        expect(instanceA.terminal.options.theme).toBe(terminalThemeFor('default', 'dark', undefined, true))
        expect(instanceB.terminal.options.theme).toBe(terminalThemeFor('default', 'dark', undefined, true))
      })

      // Exactly one write per instance for the flip — the second view finds the
      // theme already applied and skips. Without the guard each instance would
      // be written twice (once per view).
      expect(writesA() - baselineA).toBe(1)
      expect(writesB() - baselineB).toBe(1)
    }
    finally {
      matchMedia.restore()
    }
  })

  // Reached by id, and by the DOM-focus door onto it -- the two entry points
  // that replaced the `pageScrollRef` a tile used to register. The focus form
  // is what makes a quake terminal, which has no tab, scrollable at all.
  it('scrolls a terminal by one page, by id and by focus', async () => {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)

    const { container } = render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id: 'term-1',
              type: TabType.TERMINAL,
              workspaceId: 'ws-1',
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId="term-1"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    await waitFor(() => {
      expect(instance.terminal.open).toHaveBeenCalled()
    })

    pageScrollTerminalInstance('term-1', -1)
    expect(instance.terminal.scrollPages).toHaveBeenCalledWith(-1)

    // Nothing holds focus yet, so the focus form reaches nothing and says so.
    // That `false` is what lets the caller fall through to a chat transcript.
    expect(pageScrollFocusedTerminal(1)).toBe(false)

    const wrapper = container.querySelector('[data-terminal-id="term-1"]')
    const focusable = document.createElement('textarea')
    wrapper!.appendChild(focusable)
    focusable.focus()

    expect(pageScrollFocusedTerminal(1)).toBe(true)
    expect(instance.terminal.scrollPages).toHaveBeenCalledWith(1)
  })

  // Regression: the saved screen snapshot can arrive *after* the
  // TerminalContainer has mounted, e.g. when ListTerminals is queued
  // behind a worker reconnect on a full-restart restore. The component
  // must apply the snapshot reactively when `screen` becomes non-empty,
  // not just inside onMount, or the restored xterm stays blank.
  //
  // Uses a Solid store (mirroring tabStore.updateTab in production) so
  // the terminal object reference stays stable across the screen update
  // — `<For>` would otherwise unmount + remount on a replaced array
  // entry and re-trigger onMount, masking the regression.
  // The empty write orders the reset in xterm's queue. Count screen payloads only.
  function screenWrites(instance: ReturnType<typeof makeMockTerminalInstance>) {
    return vi.mocked(instance.terminal.write).mock.calls.map(([data]) => data).filter(data => data.length > 0)
  }

  it('applies the screen snapshot when it becomes available after mount', async () => {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)

    const initialPayload = new TextEncoder().encode('restored screen')
    const [terminals, setTerminals] = createStore<TerminalTab[]>([
      {
        id: 'term-late-screen',
        type: TabType.TERMINAL,
        workspaceId: 'ws-1',
      // No `screen` key yet — ListTerminals hasn't returned, and an absent
      // optional reads as undefined.
      },
    ])

    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={terminals}
          activeTerminalId="term-late-screen"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    // Mount happens with an undefined screen — nothing is written yet.
    await waitFor(() => {
      expect(instance.terminal.open).toHaveBeenCalled()
    })
    expect(instance.terminal.write).not.toHaveBeenCalled()

    // ListTerminals returns later. tabStore.updateTab mutates the existing
    // tab's screen field in place — the For loop does NOT re-mount.
    setTerminals(0, 'screen', initialPayload)

    await waitFor(() => {
      expect(instance.terminal.write).toHaveBeenCalled()
    })
    expect(screenWrites(instance)).toEqual([initialPayload])
    expect(instance.terminal.reset).toHaveBeenCalledOnce()
  })

  // A ready listener flushes the frames that waited for this instance. The stored
  // screen resets the terminal, so a frame flushed before it would be wiped from
  // the view while the offset still claims that it was applied.
  it('announces a new instance only after it applied the stored screen', async () => {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    const writesAtReady: number[] = []
    const stopListening = addTerminalInstanceReadyListener(() => {
      writesAtReady.push(screenWrites(instance).length)
    })
    onTestFinished(stopListening)

    const screen = new TextEncoder().encode('restored screen')
    const [terminals] = createStore<TerminalTab[]>([
      {
        id: 'term-ready-order',
        type: TabType.TERMINAL,
        workspaceId: 'ws-1',
        screen,
      },
    ])

    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={terminals}
          activeTerminalId="term-ready-order"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    await waitFor(() => {
      expect(writesAtReady).toHaveLength(1)
    })
    expect(writesAtReady).toEqual([1])
  })

  // Counterpart: re-applying the snapshot every time props change would
  // double-paint the restored state on top of any subsequent live data.
  // The instance-level latch must keep the post-mount effect a one-shot.
  it('does not re-apply the snapshot when an unrelated prop changes', async () => {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)

    const screen = new TextEncoder().encode('once')
    const [terminals, setTerminals] = createStore<TerminalTab[]>([
      {
        id: 'term-no-double-write',
        type: TabType.TERMINAL,
        workspaceId: 'ws-1',
        screen,
        title: 'Initial',
      },
    ])

    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={terminals}
          activeTerminalId="term-no-double-write"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    await waitFor(() => {
      expect(screenWrites(instance)).toEqual([screen])
    })

    // Bump an unrelated field — screen reference is unchanged.
    setTerminals(0, 'title', 'Updated')

    // Flush any pending reactive re-runs (microtask + animation frame).
    await Promise.resolve()
    await new Promise(r => requestAnimationFrame(() => r(undefined)))
    expect(screenWrites(instance)).toEqual([screen])
  })
})

/**
 * Scrollback is rescued at the teardown chokepoint, not at the workspace
 * switch. A switch is only one of the ways a terminal's view goes away — a
 * cross-workspace move of the tab, or closing a floating window that holds it,
 * unmounts and disposes with no switch involved. Every one of those paths runs
 * through `disposeTerminalInstance`, and nothing re-fetches the bytes
 * afterwards (`hydrated` is already true), so a miss here is permanent.
 */
/**
 * Reset every module mock and pool this file's suites share, so the reset
 * list stays in sync when a new mock or pool joins the file.
 */
function resetTerminalViewMocks(): void {
  mockCreateTerminalInstance.mockReset()
  mockBufferHasVisibleContent.mockReset().mockReturnValue(undefined)
  mockSerializeXtermBuffer.mockReset().mockReturnValue(undefined)
  webglPool.disposeAll()
  // Re-install the full stub in case an earlier suite left a partial one
  // behind; beforeAll has already run, so it does not re-arm on its own.
  stubMatchMedia()
}

describe('disposeTerminalInstance scrollback capture', () => {
  beforeEach(resetTerminalViewMocks)

  afterEach(() => {
    setTerminalScreenSink(null)
  })

  /** Mount one TerminalView so its instance lands in the module registry. */
  async function mount(id: string) {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id,
              type: TabType.TERMINAL,
              workspaceId: 'ws-1',
              screen: new Uint8Array(),
            } as TerminalTab,
          ]}
          activeTerminalId={id}
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getTerminalInstance(id)).toBe(instance))
    return instance
  }

  it('hands the live buffer and its parsed offset to the sink before tearing the instance down', async () => {
    const instance = await mount('term-dispose')
    instance.lastParsedOffset = 4321
    mockBufferHasVisibleContent.mockReturnValue(true)
    mockSerializeXtermBuffer.mockReturnValue(new TextEncoder().encode('scrollback-worth-keeping'))

    const captured: Array<{ id: string, text: string, parsedOffset?: number }> = []
    setTerminalScreenSink((id, screen, parsedOffset) => {
      captured.push({
        id,
        text: new TextDecoder().decode(screen),
        ...(parsedOffset !== undefined
          ? { parsedOffset }
          : {}),
      })
    })

    disposeTerminalInstance('term-dispose')

    expect(captured).toHaveLength(1)
    expect(captured[0]?.id).toBe('term-dispose')
    expect(captured[0]?.text).toBe('scrollback-worth-keeping')
    // The offset the serialized screen actually covers rides along, so the
    // store can rewind lastOffset onto it.
    expect(captured[0]?.parsedOffset).toBe(4321)
    // And the instance really is gone — capturing must not keep it alive.
    expect(getTerminalInstance('term-dispose')).toBeUndefined()
  })

  it('skips the capture while a write is still unparsed', async () => {
    // A dispose mid-parse serializes fewer bytes than the live cursor
    // claims. Storing that screen next to the inflated cursor would make the
    // remount trim the never-painted span of the next catch-up delta as
    // "already rendered" — so the capture waits for a parsed write instead
    // and the previous stored screen stays.
    const instance = await mount('term-midparse')
    // `delete`, not `= undefined`: an absent optional is the spelling for
    // "no write has parsed yet".
    delete instance.lastParsedOffset
    mockBufferHasVisibleContent.mockReturnValue(true)
    mockSerializeXtermBuffer.mockReturnValue(new TextEncoder().encode('half-parsed'))

    const captured: string[] = []
    setTerminalScreenSink(id => captured.push(id))

    disposeTerminalInstance('term-midparse')

    expect(captured).toEqual([])
    expect(getTerminalInstance('term-midparse')).toBeUndefined()
  })

  it('writes nothing for a buffer that has not painted yet', async () => {
    // A freshly-mounted xterm still parsing its initial snapshot serializes
    // blank; writing that back would erase what ListTerminals returned.
    await mount('term-blank')
    mockBufferHasVisibleContent.mockReturnValue(false)

    const captured: string[] = []
    setTerminalScreenSink(id => captured.push(id))

    disposeTerminalInstance('term-blank')

    expect(captured).toEqual([])
    expect(getTerminalInstance('term-blank')).toBeUndefined()
  })

  it('still tears down when the sink throws', async () => {
    const instance = await mount('term-throws')
    instance.lastParsedOffset = 10
    mockBufferHasVisibleContent.mockReturnValue(true)
    mockSerializeXtermBuffer.mockReturnValue(new Uint8Array([1]))

    setTerminalScreenSink(() => {
      throw new Error('quota exceeded')
    })

    expect(() => disposeTerminalInstance('term-throws')).not.toThrow()
    expect(getTerminalInstance('term-throws'), 'the instance must not leak').toBeUndefined()
    expect(instance.dispose).toHaveBeenCalledTimes(1)
  })
})

/** Emit `data` as xterm does: an automatic reply, or input of the user. */
function emitFromXterm(instance: TerminalInstance, data: string, origin: 'reply' | 'user') {
  const listeners = (event: unknown) => (event as ReturnType<typeof vi.fn>).mock.calls.map(call => call[0] as (data?: string) => void)
  if (origin === 'user')
    listeners(instance.terminal.onUserInput).forEach(listener => listener())
  listeners(instance.terminal.onData).forEach(listener => listener(data))
}

async function mountSingleTerminal(
  id: string,
  opts: {
    onInput?: ReturnType<typeof vi.fn<(id: string, data: Uint8Array) => void>>
    instance?: TerminalInstance
    tileFocused?: boolean
    disposeOnFinish?: boolean
  } = {},
) {
  const onInput = opts.onInput ?? vi.fn<(id: string, data: Uint8Array) => void>()
  const instance = opts.instance ?? makeMockTerminalInstance()
  mockCreateTerminalInstance.mockReturnValue(instance)
  const rendered = render(() => (
    <PreferencesProvider>
      <TerminalView
        isWorkerStreamOnline={() => true}
        terminals={[
          {
            id,
            type: TabType.TERMINAL,
            workspaceId: 'ws-1',
            screen: new Uint8Array(),
          } as TerminalTab,
        ]}
        activeTerminalId={id}
        visible
        tileFocused={opts.tileFocused ?? false}
        onInput={onInput}
        onResize={vi.fn()}
        onContentReady={vi.fn()}
      />
    </PreferencesProvider>
  ))
  await waitFor(() => expect(getTerminalInstance(id)).toBe(instance))
  if (opts.disposeOnFinish) {
    onTestFinished(() => {
      terminalKeyBarStore.clear()
      disposeTerminalInstance(id)
    })
  }
  return { instance, onInput, ...rendered }
}

describe('TerminalView IME wiring', () => {
  beforeEach(resetTerminalViewMocks)

  const mount = (
    id: string,
    onInput = vi.fn<(id: string, data: Uint8Array) => void>(),
    instance = makeMockTerminalInstance(),
  ) => mountSingleTerminal(id, { onInput, instance, tileFocused: false })

  /** The handler TerminalView passed to xterm's attachCustomKeyEventHandler. */
  function keyHandler(instance: TerminalInstance): (e: KeyboardEvent) => boolean {
    const attach = instance.terminal.attachCustomKeyEventHandler as unknown as ReturnType<typeof vi.fn>
    expect(attach).toHaveBeenCalledTimes(1)
    const handler = attach.mock.calls[0]?.[0]
    if (handler === undefined)
      throw new Error('no custom key handler was attached')
    return handler
  }

  it('installs the cell background rule once, after it opens the terminal', async () => {
    mockMatchDomCellBackground.mockClear()
    const instance = makeMockTerminalInstance()
    let openedBefore = false
    mockMatchDomCellBackground.mockImplementation(() => {
      openedBefore = instance.terminal.element !== undefined
    })
    await mount('term-cell-background', vi.fn(), instance)
    expect(mockMatchDomCellBackground.mock.calls).toEqual([
      [instance.terminal],
    ])
    // xterm builds the renderer that takes the rule inside `open()`.
    expect(openedBefore).toBe(true)

    disposeTerminalInstance('term-cell-background')
  })

  it('attaches the key handler and the IME layer on every platform', async () => {
    // jsdom is not macOS. Before the IME work this handler was attached only on
    // macOS, so CJK input had no interception path at all on Linux or Windows.
    const { instance } = await mount('term-ime-attach')
    expect(instance.terminal.attachCustomKeyEventHandler).toHaveBeenCalledTimes(1)
    expect(instance.ime).toBeDefined()

    disposeTerminalInstance('term-ime-attach')
  })

  it('logs the input that the view sent, and only that', async () => {
    // The e2e IME specs assert against this log; it must record every path
    // that sends (keystrokes, IME commits, programmatic writes) and no reply
    // that the view dropped, or the doubling/loss assertions would measure
    // the wrong thing.
    const onInput = vi.fn()
    const { instance } = await mount('term-ime-log', onInput)

    const commit = (text: string) => instance.terminal.textarea!.dispatchEvent(
      new CompositionEvent('compositionend', { data: text, bubbles: true, composed: true }),
    )

    commit('\uC548')
    instance.sendInput!(new TextEncoder().encode('!!'))
    expect((window as any).__getActiveTerminalInputLog()).toBe('\uC548!!')

    // A dropped reply must stay out of the log — the log is the send-side
    // truth, not the attempt-side.
    instance.replaying = true
    emitFromXterm(instance, '\x1B[1;1R', 'reply')
    commit('\uB155')
    expect((window as any).__getActiveTerminalInputLog()).toBe('\uC548!!\uB155')

    disposeTerminalInstance('term-ime-log')
  })

  it('releases the IME layer before the terminal on dispose', async () => {
    const { instance } = await mount('term-ime-order')
    const order: string[] = []
    const imeDispose = instance.ime!.dispose.bind(instance.ime)
    instance.ime!.dispose = () => {
      order.push('ime')
      imeDispose()
    }
    const instanceDispose = instance.dispose.bind(instance)
    instance.dispose = () => {
      order.push('terminal')
      instanceDispose()
    }

    disposeTerminalInstance('term-ime-order')

    // The layer's listeners and its preview node hang off terminal.element,
    // which xterm removes as it tears down, so the layer must go first.
    expect(order).toEqual(['ime', 'terminal'])
    expect(instance.ime).toBeUndefined()
  })

  it('keeps the shell alive when the IME layer cannot attach', async () => {
    // An xterm upgrade that changes the helper DOM shape makes
    // attachTerminalIme throw by design. The throw must cost the composition
    // path only — escaping onMount would reach the route-level boundary and
    // blank every tile.
    const broken = makeMockTerminalInstance()
    broken.terminal.textarea!.remove()
    const { instance } = await mount('term-ime-broken', vi.fn(), broken)

    expect(instance.ime).toBeUndefined()
    // The plain key path is still wired.
    expect(instance.terminal.attachCustomKeyEventHandler).toHaveBeenCalledTimes(1)

    disposeTerminalInstance('term-ime-broken')
  })

  it('takes composed keystrokes away from xterm', async () => {
    const { instance } = await mount('term-ime-keys')
    const handle = keyHandler(instance)

    // false means "xterm must not process this".
    expect(handle(new KeyboardEvent('keydown', { key: 'Process', keyCode: 229 } as KeyboardEventInit))).toBe(false)
    expect(handle(new KeyboardEvent('keydown', { key: 'd', isComposing: true } as KeyboardEventInit))).toBe(false)
    expect(handle(new KeyboardEvent('keydown', { key: 'd', keyCode: 68 }))).toBe(true)

    disposeTerminalInstance('term-ime-keys')
  })

  it('leaves the arrow keys to xterm off macOS', async () => {
    // The CMD/ALT+Arrow rule stays macOS-only even though the handler is now
    // attached everywhere; the shortcut system only sends those sequences there.
    mockIsMac = false
    const { instance } = await mount('term-ime-arrows')
    const handle = keyHandler(instance)

    expect(handle(new KeyboardEvent('keydown', { key: 'ArrowLeft', metaKey: true }))).toBe(true)
    expect(handle(new KeyboardEvent('keydown', { key: 'ArrowRight', altKey: true }))).toBe(true)

    disposeTerminalInstance('term-ime-arrows')
  })

  it('passes macOS Cmd shortcuts and bare Meta through so Kitty mode cannot swallow copy/paste', async () => {
    mockIsMac = true
    onTestFinished(() => {
      mockIsMac = false
    })
    const { instance } = await mount('term-mac-cmd')
    const handle = keyHandler(instance)

    expect(handle(new KeyboardEvent('keydown', { key: 'c', metaKey: true }))).toBe(false)
    expect(handle(new KeyboardEvent('keydown', { key: 'v', metaKey: true }))).toBe(false)
    expect(handle(new KeyboardEvent('keydown', { key: 'x', metaKey: true }))).toBe(false)
    expect(handle(new KeyboardEvent('keydown', { key: 'l', metaKey: true }))).toBe(false)
    expect(handle(new KeyboardEvent('keyup', { key: 'Meta' }))).toBe(false)
    expect(handle(new KeyboardEvent('keydown', { key: 'ArrowLeft', altKey: true }))).toBe(false)

    // Plain Cmd+A selects the terminal buffer and prevents full-page DOM selection.
    const cmdA = new KeyboardEvent('keydown', { key: 'a', metaKey: true, cancelable: true })
    expect(handle(cmdA)).toBe(false)
    expect(instance.terminal.selectAll).toHaveBeenCalledTimes(1)
    expect(cmdA.defaultPrevented).toBe(true)

    // Cmd+Shift+A does not trigger selectAll, still bypasses xterm.
    const cmdShiftA = new KeyboardEvent('keydown', {
      key: 'A',
      metaKey: true,
      shiftKey: true,
      cancelable: true,
    })
    expect(handle(cmdShiftA)).toBe(false)
    expect(instance.terminal.selectAll).toHaveBeenCalledTimes(1)

    // Non-Cmd Ctrl+C still goes to xterm so SIGINT reaches the PTY.
    expect(handle(new KeyboardEvent('keydown', { key: 'c', ctrlKey: true }))).toBe(true)

    disposeTerminalInstance('term-mac-cmd')
  })

  it('keeps Linux and Windows clipboard shortcuts working under Kitty mode', async () => {
    mockIsMac = false
    mockCopyTextToClipboard.mockClear()
    const { instance } = await mount('term-nonmac-clip')
    const handle = keyHandler(instance)

    expect(handle(new KeyboardEvent('keydown', { key: 'V', ctrlKey: true, shiftKey: true }))).toBe(false)
    expect(handle(new KeyboardEvent('keydown', { key: 'Insert', shiftKey: true }))).toBe(false)
    expect(handle(new KeyboardEvent('keydown', { key: 'Insert', ctrlKey: true }))).toBe(false)
    expect(handle(new KeyboardEvent('keydown', { key: 'Insert', ctrlKey: true, shiftKey: true }))).toBe(true)
    expect(handle(new KeyboardEvent('keydown', { key: 'Insert' }))).toBe(true)

    // Without a selection, Ctrl+Shift+C still reaches xterm.
    expect(handle(new KeyboardEvent('keydown', { key: 'C', ctrlKey: true, shiftKey: true }))).toBe(true)
    expect(mockCopyTextToClipboard).not.toHaveBeenCalled()

    // With a selection, Ctrl+Shift+C copies on keydown and suppresses keyup without double-copying.
    ;(instance.terminal.hasSelection as unknown as ReturnType<typeof vi.fn>).mockReturnValue(true)
    ;(instance.terminal.getSelection as unknown as ReturnType<typeof vi.fn>).mockReturnValue('copied text')
    const ctrlShiftC = new KeyboardEvent('keydown', {
      key: 'C',
      ctrlKey: true,
      shiftKey: true,
      cancelable: true,
    })
    expect(handle(ctrlShiftC)).toBe(false)
    expect(ctrlShiftC.defaultPrevented).toBe(true)
    expect(mockCopyTextToClipboard).toHaveBeenCalledTimes(1)
    expect(mockCopyTextToClipboard).toHaveBeenCalledWith('copied text', { announceFailure: false })
    expect(handle(new KeyboardEvent('keyup', { key: 'C', ctrlKey: true, shiftKey: true }))).toBe(false)
    expect(mockCopyTextToClipboard).toHaveBeenCalledTimes(1)

    disposeTerminalInstance('term-nonmac-clip')
  })

  it('suppresses held Ctrl+D autorepeat only while the terminal is EXITED', async () => {
    mockIsMac = false
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValueOnce(instance)
    const [status, setStatus] = createSignal(TerminalStatus.READY)
    const workerOnline = createWorkerOnlineStore()
    workerOnline.setOnline('worker-1', true)

    render(() => (
      <PreferencesProvider>
        <TerminalView
          terminals={[
            {
              id: 'term-ctrld-repeat',
              type: TabType.TERMINAL,
              title: 'Terminal',
              tileId: 'tile-1',
              position: 'a0',
              workerId: 'worker-1',
              status: status(),
              contentReady: true,
            } as TerminalTab,
          ]}
          isWorkerStreamOnline={workerOnline.isOnline}
          activeTerminalId="term-ctrld-repeat"
          visible
          tileFocused
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getTerminalInstance('term-ctrld-repeat')).toBe(instance))
    const handle = keyHandler(instance)

    // While running, repeated Ctrl+D passes through (e.g. vi page-down).
    const runningRepeat = new KeyboardEvent('keydown', {
      key: 'd',
      ctrlKey: true,
      repeat: true,
      cancelable: true,
    })
    expect(handle(runningRepeat)).toBe(true)
    expect(runningRepeat.defaultPrevented).toBe(false)

    // Once EXITED, a fresh Ctrl+D passes through so the tab closes, while
    // held autorepeat is suppressed and prevented from triggering browser bookmarks.
    setStatus(TerminalStatus.EXITED)
    await waitFor(() => expect(instance.exited).toBe(true))

    const exitedFresh = new KeyboardEvent('keydown', {
      key: 'd',
      ctrlKey: true,
      repeat: false,
      cancelable: true,
    })
    expect(handle(exitedFresh)).toBe(true)

    const exitedRepeat = new KeyboardEvent('keydown', {
      key: 'd',
      ctrlKey: true,
      repeat: true,
      cancelable: true,
    })
    expect(handle(exitedRepeat)).toBe(false)
    expect(exitedRepeat.defaultPrevented).toBe(true)

    // Caps Lock uppercase 'D' repeat is also suppressed, while modified chords are unaffected.
    const exitedCapsRepeat = new KeyboardEvent('keydown', {
      key: 'D',
      ctrlKey: true,
      repeat: true,
      cancelable: true,
    })
    expect(handle(exitedCapsRepeat)).toBe(false)
    expect(exitedCapsRepeat.defaultPrevented).toBe(true)
    expect(handle(new KeyboardEvent('keydown', {
      key: 'D',
      ctrlKey: true,
      shiftKey: true,
      repeat: true,
    }))).toBe(true)

    // After restart back to READY, Ctrl+D repeat passes through again.
    setStatus(TerminalStatus.READY)
    await waitFor(() => expect(instance.exited).toBe(false))
    expect(handle(new KeyboardEvent('keydown', { key: 'd', ctrlKey: true, repeat: true }))).toBe(true)

    disposeTerminalInstance('term-ctrld-repeat')
  })

  it('sends every kind of user input during a replay, and no automatic reply', async () => {
    const onInput = vi.fn()
    const { instance } = await mount('term-replay-input', onInput)
    const sent = () => onInput.mock.calls.map(([id, data]) => {
      expect(id).toBe('term-replay-input')
      return new TextDecoder().decode(data)
    })
    const inputEverything = () => {
      emitFromXterm(instance, 'k', 'user')
      instance.terminal.textarea!.dispatchEvent(
        new CompositionEvent('compositionend', { data: '안', bubbles: true, composed: true }),
      )
      // A keyboard shortcut or the e2e hook.
      instance.sendInput!(new TextEncoder().encode('\x05'))
      emitFromXterm(instance, '\x1B[1;1R', 'reply')
    }

    inputEverything()
    expect(sent()).toEqual(['k', '안', '\x05', '\x1B[1;1R'])

    onInput.mockClear()
    instance.replaying = true
    inputEverything()
    expect(sent()).toEqual(['k', '안', '\x05'])

    disposeTerminalInstance('term-replay-input')
  })

  it('releases the IME layer when the instance is disposed', async () => {
    const { instance } = await mount('term-ime-dispose')
    const preview = () => compositionPreview(instance.terminal.element)
    expect(preview()).not.toBeNull()

    // The real dispose() tears the IME layer down; the mock instance's dispose
    // is a spy, so drive the layer directly to assert the teardown contract.
    instance.ime!.dispose()
    expect(preview()).toBeNull()

    disposeTerminalInstance('term-ime-dispose')
  })
})

// Automatic focus must stand down while a tab rename is open. The inline rename
// input commits on BLUR, so anything that takes the keyboard from it ends the
// rename -- and this effect re-runs on any change to active / visible /
// tileFocused, which a sidebar toggle or a closing tile produces at any moment.
describe('TerminalView font resize and ownership', () => {
  const tab = (id: string): TerminalTab => ({
    id,
    type: TabType.TERMINAL,
    workspaceId: 'ws-1',
    screen: new Uint8Array(),
  })

  it('refits after renderer changes without a host resize', async () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    const instance = makeMockTerminalInstance()
    onTestFinished(() => {
      detachWebgl(instance)
      vi.unstubAllGlobals()
    })
    mockCreateTerminalInstance.mockReturnValue(instance)
    vi.mocked(instance.fitAddon.proposeDimensions).mockImplementation(() => ({
      cols: instance.webglAddon ? 88 : 80,
      rows: 24,
    }))
    const report = vi.fn()
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            tab('renderer-fit'),
          ]}
          activeTerminalId="renderer-fit"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={report}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))
    frames.runFrames()
    // The pool asks for the fonts first. Let it pass over this terminal, so that only this test attaches a context.
    await instance.fontsReady
    await Promise.resolve()
    instance.webglAllowed = true
    expect(attachWebgl(instance, () => {})).toBe(true)
    frames.runFrames()

    detachWebgl(instance)
    frames.runFrames()

    // The second size waits until the shell had time to answer the first one.
    await waitFor(() => expect(report.mock.calls).toEqual([
      ['renderer-fit', 88, 24],
      ['renderer-fit', 80, 24],
    ]))
  })

  it('waits for the browser document to become visible before reporting a font resize', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    const visibility = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('visible')
    onTestFinished(() => {
      visibility.mockRestore()
      vi.unstubAllGlobals()
    })
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    vi.mocked(instance.fitAddon.proposeDimensions).mockImplementation(() => (
      instance.terminal.options.fontSize === 19.25
        ? { cols: 70, rows: 20 }
        : { cols: 80, rows: 24 }))
    const report = vi.fn()
    let changeSize: ((size: number) => void) | undefined
    function View() {
      changeSize = usePreferences().dual.terminalFontSize.setBrowser
      return (
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            tab('document-visibility'),
          ]}
          activeTerminalId="document-visibility"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={report}
          onContentReady={vi.fn()}
        />
      )
    }
    render(() => <PreferencesProvider><View /></PreferencesProvider>)
    frames.runFrames()
    visibility.mockReturnValue('hidden')
    document.dispatchEvent(new Event('visibilitychange'))
    if (!changeSize)
      throw new Error('The terminal preference setter is not mounted.')
    changeSize(19.25)
    frames.runFrames()
    expect(instance.terminal.options.fontSize).toBe(19.25)
    expect(report).not.toHaveBeenCalled()

    visibility.mockReturnValue('visible')
    document.dispatchEvent(new Event('visibilitychange'))
    frames.runFrames()

    expect(report).toHaveBeenCalledExactlyOnceWith('document-visibility', 70, 20)
  })

  it('holds the next size until the shell answered the previous one, and skips the sizes in between', async () => {
    vi.useFakeTimers()
    onTestFinished(() => {
      vi.useRealTimers()
    })
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    let containerCols = 80
    vi.mocked(instance.fitAddon.proposeDimensions).mockImplementation(() => ({ cols: containerCols, rows: 24 }))
    const confirms: Array<() => void> = []
    const report = vi.fn((_id: string, _cols: number, _rows: number) => new Promise<void>(resolve => confirms.push(resolve)))
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            tab('paced'),
          ]}
          activeTerminalId="paced"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={report}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))
    const resizeContainer = (cols: number) => {
      containerCols = cols
      document.dispatchEvent(new Event('visibilitychange'))
    }
    for (const cols of [60, 50, 40])
      resizeContainer(cols)
    // The shell knows only 80 columns, so xterm keeps them until the shell answers.
    expect(instance.terminal.cols).toBe(80)
    expect(report.mock.calls).toEqual([
      ['paced', 60, 24],
    ])

    confirms.shift()!()
    await vi.advanceTimersByTimeAsync(100)
    expect(instance.terminal.cols).toBe(60)
    expect(report.mock.calls).toEqual([
      ['paced', 60, 24],
      ['paced', 40, 24],
    ])

    confirms.shift()!()
    await vi.advanceTimersByTimeAsync(100)
    expect(instance.terminal.cols).toBe(40)
    expect(report).toHaveBeenCalledTimes(2)
  })

  it('drops a waiting size when the terminal leaves the screen, and fits it again when it returns', async () => {
    vi.useFakeTimers()
    onTestFinished(() => {
      vi.useRealTimers()
    })
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    let containerCols = 80
    vi.mocked(instance.fitAddon.proposeDimensions).mockImplementation(() => ({ cols: containerCols, rows: 24 }))
    const report = vi.fn((_id: string, _cols: number, _rows: number) => Promise.resolve())
    const [visible, setVisible] = createSignal(true)
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            tab('leaves'),
          ]}
          activeTerminalId="leaves"
          visible={visible()}
          tileFocused={false}
          onInput={vi.fn()}
          onResize={report}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))
    await vi.advanceTimersByTimeAsync(100)
    report.mockClear()
    for (const cols of [60, 50]) {
      containerCols = cols
      document.dispatchEvent(new Event('visibilitychange'))
    }
    setVisible(false)
    await vi.advanceTimersByTimeAsync(1000)
    // A hidden container can have any size, so the terminal keeps the last one.
    expect(report.mock.calls).toEqual([
      ['leaves', 60, 24],
    ])

    setVisible(true)
    await vi.advanceTimersByTimeAsync(1000)
    expect(report.mock.calls).toEqual([
      ['leaves', 60, 24],
      ['leaves', 50, 24],
    ])
  })

  it('releases a detached terminal while another tab keeps the view mounted', async () => {
    const removed = makeMockTerminalInstance()
    const survivor = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValueOnce(removed).mockReturnValueOnce(survivor)
    const [tabs, setTabs] = createSignal([
      tab('peer-closed'),
      tab('survivor'),
    ])
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={tabs()}
          activeTerminalId="survivor"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))
    expect(getTerminalInstance('peer-closed')).toBe(removed)
    setTabs(current => [current[1]!])

    await waitFor(() => expect(getTerminalInstance('peer-closed')).toBeUndefined())
    expect(removed.dispose).toHaveBeenCalledOnce()
    expect(getTerminalInstance('survivor')).toBe(survivor)
  })
})

describe('TerminalView focus while a tab is being renamed', () => {
  function renderWith(tabEditing: () => boolean, tileFocused = () => true) {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    const baseTab = {
      type: TabType.TERMINAL as const,
      workspaceId: 'ws-1',
      screen: new Uint8Array(),
    }
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            { id: 'focus-guard', ...baseTab },
          ]}
          activeTerminalId="focus-guard"
          visible
          tileFocused={tileFocused()}
          tabEditing={tabEditing}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))
    return instance
  }

  it('takes the keyboard when no rename is open', async () => {
    const instance = renderWith(() => false)
    await waitFor(() => expect(instance.terminal.focus).toHaveBeenCalled())
  })

  // The choice of a workspace in the notice about unreviewed lines gives the focus to the list of files.
  it('leaves the keyboard to a place elsewhere until the user selects a tab', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    onTestFinished(() => {
      endFocusRequest()
      vi.unstubAllGlobals()
    })
    const [tileFocused, setTileFocused] = createSignal(true)
    keepFocusElsewhere('focus-guard')
    const instance = untrack(() => renderWith(() => false, tileFocused))
    frames.runFrames()
    expect(instance.terminal.focus).not.toHaveBeenCalled()
    endFocusRequest()
    setTileFocused(false)
    setTileFocused(true)
    frames.runFrames()
    expect(instance.terminal.focus).toHaveBeenCalled()
  })

  it('leaves the keyboard alone while a rename is open', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    onTestFinished(() => {
      vi.unstubAllGlobals()
    })
    const [editing, setEditing] = createSignal(false)
    const instance = untrack(() => renderWith(editing))
    const fitsBeforeFrame = vi.mocked(instance.fitAddon.proposeDimensions).mock.calls.length

    setEditing(true)
    frames.runFrames()

    expect(instance.fitAddon.proposeDimensions).toHaveBeenCalledTimes(fitsBeforeFrame + 1)
    expect(instance.terminal.focus).not.toHaveBeenCalled()
  })

  it('skips redundant proposeDimensions on reveal when container geometry, font, and presence are unchanged, and retries when undefined', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    onTestFinished(() => {
      vi.unstubAllGlobals()
    })
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    let dims: { cols: number, rows: number } | undefined = undefined
    vi.mocked(instance.fitAddon.proposeDimensions).mockImplementation(() => dims)
    const [activeId, setActiveId] = createSignal<string | null>('fit-cache-1')
    const [presenceActive, setPresenceActive] = createSignal(false)
    const onResize = vi.fn(async () => {})
    const { container } = render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id: 'fit-cache-1',
              type: TabType.TERMINAL,
              workspaceId: 'ws-1',
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId={activeId()}
          visible
          tileFocused
          presenceActive={presenceActive()}
          presenceEpoch={0}
          onInput={vi.fn()}
          onResize={onResize}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))
    const hostEl = container.querySelector('[data-terminal-id="fit-cache-1"] > div') as HTMLElement
    vi.spyOn(hostEl, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 800, 400))
    vi.mocked(instance.fitAddon.proposeDimensions).mockClear()

    // Initial reveal returns undefined -> must NOT stamp the fit cache.
    frames.runFrames()
    expect(instance.fitAddon.proposeDimensions).toHaveBeenCalledTimes(1)

    // Next reveal returns valid dimensions -> stamps cache.
    dims = { cols: 90, rows: 30 }
    setActiveId(null)
    setActiveId('fit-cache-1')
    frames.runFrames()
    expect(instance.fitAddon.proposeDimensions).toHaveBeenCalledTimes(2)

    // Hide and reveal at unchanged geometry/font/presence -> skips proposeDimensions.
    setActiveId(null)
    setActiveId('fit-cache-1')
    frames.runFrames()
    expect(instance.fitAddon.proposeDimensions).toHaveBeenCalledTimes(2)

    // Regaining presenceActive at unchanged geometry reuses cached dimensions
    // (no extra proposeDimensions layout measurement) and still calls onResize.
    setPresenceActive(true)
    setActiveId(null)
    setActiveId('fit-cache-1')
    frames.runFrames()
    expect(instance.fitAddon.proposeDimensions).toHaveBeenCalledTimes(2)
    expect(onResize).toHaveBeenCalledWith('fit-cache-1', 90, 30)
  })

  it('does not take focus after the tile loses focus before the frame', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    onTestFinished(() => {
      vi.unstubAllGlobals()
    })
    const [focused, setFocused] = createSignal(true)
    const instance = untrack(() => renderWith(() => false, focused))

    setFocused(false)
    frames.runFrames()

    expect(instance.terminal.focus).not.toHaveBeenCalled()
  })

  it('takes the keyboard when the prop is absent, for a caller with no tab bar', async () => {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    const baseTab = {
      type: TabType.TERMINAL as const,
      workspaceId: 'ws-1',
      screen: new Uint8Array(),
    }
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            { id: 'no-tabbar', ...baseTab },
          ]}
          activeTerminalId="no-tabbar"
          visible
          tileFocused
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(instance.terminal.focus).toHaveBeenCalled())
  })
})

/**
 * The by-id entry points the shell needs for a terminal that has NO TAB: the
 * quake panel's shell.
 *
 * Every tab-shaped lookup answers "which tab holds focus", and from inside an
 * open panel that is the AGENT tab. These two answer from the DOM and from the
 * instance registry instead, which is what lets the macOS motion bindings reach
 * a quake terminal's PTY.
 */
describe('the focused terminal, by id', () => {
  beforeEach(resetTerminalViewMocks)

  /** Mount one TerminalView and hand back its instance and input spy. */
  async function mount(id: string) {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    const onInput = vi.fn()
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id,
              type: TabType.TERMINAL,
              workspaceId: 'ws-1',
              status: TerminalStatus.READY,
              screen: new Uint8Array(),
            } as TerminalTab,
          ]}
          activeTerminalId={id}
          visible
          tileFocused={false}
          onInput={onInput}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getTerminalInstance(id)).toBe(instance))
    return { instance, onInput }
  }

  it('answers undefined when focus is outside every terminal', async () => {
    await mount('t-1')
    expect(focusedTerminalId()).toBeUndefined()
  })

  it('gives the terminal whose wrapper contains the focused element', async () => {
    const { instance } = await mount('t-1')
    instance.terminal.textarea!.focus()

    expect(focusedTerminalId()).toBe('t-1')
  })

  // The ONE resolver a `terminalFocused` chord goes through. It replaced a
  // tile-shaped lookup that read the focused TILE's active tab, which could
  // name a different terminal from the one holding the caret -- a tile takes
  // focus on CLICK, so tabbing into another tile's xterm moved DOM focus
  // without moving the focused tile, and the chord typed into the tile the
  // user had left.
  it('writes to the terminal that holds focus, and to nothing when none does', async () => {
    const { instance, onInput } = await mount('t-1')

    writeToFocusedTerminal('\x01')
    expect(onInput).not.toHaveBeenCalled()

    instance.terminal.textarea!.focus()
    writeToFocusedTerminal('\x01')

    expect(onInput).toHaveBeenCalledWith('t-1', new TextEncoder().encode('\x01'), { fromUser: true })
  })

  // The same `sendInput` a keystroke takes, so a synthesized control sequence
  // goes through the identical gate and RPC rather than a second path.
  it('sends text to one terminal through its own input gate', async () => {
    const { onInput } = await mount('t-1')

    writeToTerminalInstance('t-1', '\x01')

    expect(onInput).toHaveBeenCalledWith('t-1', new TextEncoder().encode('\x01'), { fromUser: true })
  })

  it('drops a write for a terminal that is not mounted', () => {
    expect(() => writeToTerminalInstance('gone', '\x05')).not.toThrow()
  })
})

describe('TerminalView soft-keyboard focus handoff', () => {
  function enableCoarsePointer(): () => void {
    const previous = window.matchMedia
    window.matchMedia = ((query: string) => ({
      matches: query === '(pointer: coarse)',
      media: query,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      onchange: null,
      dispatchEvent: () => false,
    })) as typeof window.matchMedia
    return () => {
      cancelSoftKeyboardTransfer()
      window.matchMedia = previous
    }
  }

  it.each([true, false])('claims the bridge and focuses once the textarea accepts focus (ready on mount = %s)', (readyOnMount) => {
    const restorePointer = enableCoarsePointer()
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    onTestFinished(() => {
      restorePointer()
      vi.unstubAllGlobals()
    })

    primeSoftKeyboardForFocusTransfer()
    expect(hasPendingSoftKeyboardTransfer()).toBe(true)

    const instance = makeMockTerminalInstance()
    const textarea = instance.terminal.textarea!
    let ready = readyOnMount
    vi.mocked(instance.terminal.focus).mockImplementation(() => {
      if (ready)
        textarea.focus()
    })
    mockCreateTerminalInstance.mockReturnValue(instance)
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id: 'mobile-open-sync',
              type: TabType.TERMINAL as const,
              workspaceId: 'ws-1',
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId="mobile-open-sync"
          visible
          tileFocused
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    // The first focus attempt must run before the gesture ends.
    expect(instance.terminal.focus).toHaveBeenCalledOnce()
    expect(hasPendingSoftKeyboardTransfer()).toBe(false)

    expect(document.activeElement === textarea).toBe(readyOnMount)
    ready = true
    frames.runFrames()
    expect(instance.fitAddon.proposeDimensions).toHaveBeenCalled()
    expect(textarea).toHaveFocus()
    expect(instance.terminal.focus).toHaveBeenCalledTimes(readyOnMount ? 1 : 2)
  })

  it('waits until a closing modal dialog exits before claiming the soft-keyboard bridge', async () => {
    const restorePointer = enableCoarsePointer()
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    const dialog = document.createElement('dialog')
    dialog.setAttribute('open', '')
    document.body.appendChild(dialog)
    onTestFinished(() => {
      dialog.remove()
      restorePointer()
      vi.unstubAllGlobals()
    })

    primeSoftKeyboardForFocusTransfer()
    expect(hasPendingSoftKeyboardTransfer()).toBe(true)

    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id: 'mobile-open-dialog',
              type: TabType.TERMINAL as const,
              workspaceId: 'ws-1',
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId="mobile-open-dialog"
          visible
          tileFocused
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    // While the modal dialog is still open, focus cannot move outside it yet.
    expect(instance.terminal.focus).not.toHaveBeenCalled()
    expect(hasPendingSoftKeyboardTransfer()).toBe(true)

    // Dialog closes in the same batch; the microtask immediately claims focus.
    dialog.removeAttribute('open')
    await Promise.resolve()
    expect(instance.terminal.focus).toHaveBeenCalledOnce()
    expect(hasPendingSoftKeyboardTransfer()).toBe(false)
  })

  it('leaves a primed soft-keyboard bridge untouched while a tab rename is open', () => {
    const restorePointer = enableCoarsePointer()
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    onTestFinished(() => {
      restorePointer()
      vi.unstubAllGlobals()
    })

    primeSoftKeyboardForFocusTransfer()

    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id: 'mobile-open-rename',
              type: TabType.TERMINAL as const,
              workspaceId: 'ws-1',
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId="mobile-open-rename"
          visible
          tileFocused
          tabEditing={() => true}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    expect(instance.terminal.focus).not.toHaveBeenCalled()
    expect(hasPendingSoftKeyboardTransfer()).toBe(true)
  })

  it('leaves a primed soft-keyboard bridge untouched when the enclosing tile is not focused', () => {
    const restorePointer = enableCoarsePointer()
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    onTestFinished(() => {
      restorePointer()
      vi.unstubAllGlobals()
    })

    primeSoftKeyboardForFocusTransfer()

    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id: 'mobile-open-unfocused-tile',
              type: TabType.TERMINAL as const,
              workspaceId: 'ws-1',
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId="mobile-open-unfocused-tile"
          visible
          tileFocused={false}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    expect(instance.terminal.focus).not.toHaveBeenCalled()
    expect(hasPendingSoftKeyboardTransfer()).toBe(true)
  })
})

describe('TerminalView background and opacity', () => {
  beforeEach(resetTerminalViewMocks)

  it('sets --terminal-background and --terminal-opacity from preferences and reacts to updates', () => {
    const instance = makeMockTerminalInstance()
    mockCreateTerminalInstance.mockReturnValue(instance)

    let prefs!: ReturnType<typeof usePreferences>
    const Capture = () => {
      prefs = usePreferences()
      return null
    }

    const { getByTestId } = render(() => (
      <PreferencesProvider>
        <Capture />
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id: 'bg-opacity-term',
              type: TabType.TERMINAL as const,
              workspaceId: 'ws-1',
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId="bg-opacity-term"
          visible
          tileFocused
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    const view = getByTestId('terminal-view')
    expect(view.style.getPropertyValue('--terminal-opacity')).toBe('90%')
    expect(view.style.getPropertyValue('--terminal-background')).toBe(
      terminalThemeFor('default', 'dark').background,
    )

    prefs.dual.terminalBackgroundOpacity.setBrowser(0.55)
    expect(view.style.getPropertyValue('--terminal-opacity')).toBe('55%')

    prefs.dual.terminalTheme.setBrowser({ name: 'nord', mode: 'dark' })
    expect(view.style.getPropertyValue('--terminal-background')).toBe(
      terminalThemeFor('nord', 'dark').background,
    )
    expect(instance.terminal.options.theme).toBe(
      terminalThemeFor('nord', 'dark', undefined, true),
    )
  })
})

describe('TerminalView presence-based resize', () => {
  beforeEach(resetTerminalViewMocks)

  const setMockDims = (instance: TerminalInstance, cols: number, rows: number) => {
    Object.assign(instance.terminal, { cols, rows })
  }

  it('re-reports terminal dimensions when regaining presence even when local cols and rows are unchanged', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    onTestFinished(() => {
      vi.unstubAllGlobals()
    })

    const instance = makeMockTerminalInstance()
    setMockDims(instance, 120, 40)
    // The container still fits that size: the desktop window never changed while mobile viewed the tab.
    mockCreateTerminalInstance.mockReturnValue(instance)

    const [presenceActive, setPresenceActive] = createSignal(true)
    const [presenceEpoch, setPresenceEpoch] = createSignal(0)
    const onResize = vi.fn()

    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id: 'presence-term',
              type: TabType.TERMINAL as const,
              workspaceId: 'ws-1',
              cols: 120,
              rows: 40,
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId="presence-term"
          visible
          tileFocused
          presenceActive={presenceActive()}
          presenceEpoch={presenceEpoch()}
          onInput={vi.fn()}
          onResize={onResize}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    frames.runFrames()
    expect(onResize).not.toHaveBeenCalled()

    // Another client (e.g. mobile) takes presence.
    setPresenceActive(false)
    setPresenceEpoch(1)
    frames.runFrames()
    expect(onResize).not.toHaveBeenCalled()

    // Desktop regains presence without its own container changing size.
    setPresenceActive(true)
    frames.runFrames()
    expect(onResize).toHaveBeenCalledTimes(1)
    expect(onResize).toHaveBeenCalledWith('presence-term', 120, 40)
  })

  it('defers presence-based resize for a hidden terminal until it becomes active', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    onTestFinished(() => {
      vi.unstubAllGlobals()
    })

    const instance = makeMockTerminalInstance()
    setMockDims(instance, 110, 35)
    mockCreateTerminalInstance.mockReturnValue(instance)

    const [activeId, setActiveId] = createSignal<string | null>(null)
    const [presenceActive, setPresenceActive] = createSignal(true)
    const [presenceEpoch, setPresenceEpoch] = createSignal(0)
    const onResize = vi.fn()

    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id: 'hidden-presence-term',
              type: TabType.TERMINAL as const,
              workspaceId: 'ws-1',
              cols: 110,
              rows: 35,
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId={activeId()}
          visible
          tileFocused
          presenceActive={presenceActive()}
          presenceEpoch={presenceEpoch()}
          onInput={vi.fn()}
          onResize={onResize}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    // Another client takes and releases presence while this tab is hidden.
    setPresenceActive(false)
    setPresenceEpoch(1)
    setPresenceActive(true)
    frames.runFrames()
    expect(onResize).not.toHaveBeenCalled()

    // Switching back to the terminal tab syncs its size to the Worker.
    setActiveId('hidden-presence-term')
    frames.runFrames()
    expect(onResize).toHaveBeenCalledTimes(1)
    expect(onResize).toHaveBeenCalledWith('hidden-presence-term', 110, 35)
  })

  it('suppresses outgoing resize reports while another client holds presence', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    onTestFinished(() => {
      vi.unstubAllGlobals()
    })

    const instance = makeMockTerminalInstance()
    setMockDims(instance, 80, 24)
    vi.mocked(instance.fitAddon.proposeDimensions).mockReturnValue({ cols: 120, rows: 40 })
    mockCreateTerminalInstance.mockReturnValue(instance)

    const [presenceActive, setPresenceActive] = createSignal(false)
    const onResize = vi.fn()

    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            {
              id: 'background-term',
              type: TabType.TERMINAL as const,
              workspaceId: 'ws-1',
              cols: 80,
              rows: 24,
              screen: new Uint8Array(),
            },
          ]}
          activeTerminalId="background-term"
          visible
          tileFocused
          presenceActive={presenceActive()}
          presenceEpoch={1}
          onInput={vi.fn()}
          onResize={onResize}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))

    frames.runFrames()
    // Local xterm fitted to its container, but did not steal PTY size from the active client.
    expect(instance.terminal.cols).toBe(120)
    expect(instance.terminal.rows).toBe(40)
    expect(onResize).not.toHaveBeenCalled()

    // Once this client regains presence, the fitted size is reported.
    setPresenceActive(true)
    frames.runFrames()
    expect(onResize).toHaveBeenCalledTimes(1)
    expect(onResize).toHaveBeenCalledWith('background-term', 120, 40)
  })
})

describe('TerminalView mobile key bar modifiers', () => {
  beforeEach(() => {
    resetTerminalViewMocks()
    terminalKeyBarStore.clear()
  })

  const decodedInputs = (
    onInput: ReturnType<typeof vi.fn<(id: string, data: Uint8Array) => void>>,
    expectedId: string,
  ) =>
    onInput.mock.calls.map(([id, data]) => {
      expect(id).toBe(expectedId)
      return new TextDecoder().decode(data)
    })

  const mountSingle = (id: string, onInput = vi.fn<(id: string, data: Uint8Array) => void>()) =>
    mountSingleTerminal(id, { onInput, tileFocused: true, disposeOnFinish: true })

  it('transforms single ASCII user input across xterm onData, insertText, and single-char compositionend under Ctrl then clears', async () => {
    const { instance, onInput } = await mountSingle('term-keybar-ctrl')
    const textarea = instance.terminal.textarea!

    terminalKeyBarStore.toggle('term-keybar-ctrl', 'ctrl')
    emitFromXterm(instance, 'c', 'user')
    emitFromXterm(instance, 'c', 'user')

    terminalKeyBarStore.toggle('term-keybar-ctrl', 'ctrl')
    textarea.dispatchEvent(new InputEvent('input', {
      inputType: 'insertText',
      data: 'r',
      bubbles: true,
      composed: true,
    }))
    textarea.dispatchEvent(new InputEvent('input', {
      inputType: 'insertText',
      data: 'r',
      bubbles: true,
      composed: true,
    }))

    terminalKeyBarStore.toggle('term-keybar-ctrl', 'ctrl')
    textarea.dispatchEvent(new CompositionEvent('compositionend', {
      data: 'd',
      bubbles: true,
      composed: true,
    }))
    textarea.dispatchEvent(new CompositionEvent('compositionend', {
      data: 'd',
      bubbles: true,
      composed: true,
    }))

    expect(decodedInputs(onInput, 'term-keybar-ctrl')).toEqual(['\x03', 'c', '\x12', 'r', '\x04', 'd'])
    expect(terminalKeyBarStore.modifiersFor('term-keybar-ctrl')).toEqual({ ctrl: false, alt: false })
  })

  it('transforms single ASCII user input across direct and single-char IME commit under Alt then clears', async () => {
    const { instance, onInput } = await mountSingle('term-keybar-alt')
    const textarea = instance.terminal.textarea!

    terminalKeyBarStore.toggle('term-keybar-alt', 'alt')
    emitFromXterm(instance, 'b', 'user')
    emitFromXterm(instance, 'b', 'user')

    terminalKeyBarStore.toggle('term-keybar-alt', 'alt')
    textarea.dispatchEvent(new CompositionEvent('compositionend', {
      data: 'b',
      bubbles: true,
      composed: true,
    }))
    textarea.dispatchEvent(new CompositionEvent('compositionend', {
      data: 'b',
      bubbles: true,
      composed: true,
    }))

    expect(decodedInputs(onInput, 'term-keybar-alt')).toEqual(['\x1Bb', 'b', '\x1Bb', 'b'])
    expect(terminalKeyBarStore.modifiersFor('term-keybar-alt')).toEqual({ ctrl: false, alt: false })
  })

  it('passes multi-character and non-ASCII compositionend commits through unchanged and clears active modifiers', async () => {
    const { instance, onInput } = await mountSingle('term-keybar-ime-pass')
    const textarea = instance.terminal.textarea!

    for (const commit of ['hello', '안', '안녕']) {
      terminalKeyBarStore.toggle('term-keybar-ime-pass', 'ctrl')
      textarea.dispatchEvent(new CompositionEvent('compositionend', {
        data: commit,
        bubbles: true,
        composed: true,
      }))
      expect(terminalKeyBarStore.modifiersFor('term-keybar-ime-pass')).toEqual({ ctrl: false, alt: false })
    }

    expect(decodedInputs(onInput, 'term-keybar-ime-pass')).toEqual(['hello', '안', '안녕'])
  })

  it('bypasses modifiers on automatic xterm query replies, touch-scroll, and mouse-tracking reports without clearing active modifiers', async () => {
    const { instance, onInput } = await mountSingle('term-keybar-reply')

    terminalKeyBarStore.toggle('term-keybar-reply', 'ctrl')
    emitFromXterm(instance, '\x1B[1;1R', 'reply')
    expect(terminalKeyBarStore.modifiersFor('term-keybar-reply')).toEqual({ ctrl: true, alt: false })

    // Touch-scroll in alt-screen and SGR mouse reports do not consume the armed modifier.
    instance.terminal.element!.dispatchEvent(new Event('touchmove', { bubbles: true }))
    emitFromXterm(instance, '\x1B[B', 'user')
    await Promise.resolve()
    emitFromXterm(instance, '\x1B[<64;10;12M', 'user')
    expect(terminalKeyBarStore.modifiersFor('term-keybar-reply')).toEqual({ ctrl: true, alt: false })

    emitFromXterm(instance, 'c', 'user')
    expect(decodedInputs(onInput, 'term-keybar-reply')).toEqual(['\x1B[1;1R', '\x1B[B', '\x1B[<64;10;12M', '\x03'])
    expect(terminalKeyBarStore.modifiersFor('term-keybar-reply')).toEqual({ ctrl: false, alt: false })
  })

  it('routes writeToTerminalInstance through onInput and recordTerminalInput without double-applying modifiers', async () => {
    const { onInput } = await mountSingle('term-keybar-write')

    terminalKeyBarStore.toggle('term-keybar-write', 'ctrl')
    writeToTerminalInstance('term-keybar-write', 'c')

    expect(decodedInputs(onInput, 'term-keybar-write')).toEqual(['c'])
    expect((window as unknown as Record<string, (() => string) | undefined>).__getActiveTerminalInputLog?.()).toBe('c')
    expect(terminalKeyBarStore.modifiersFor('term-keybar-write')).toEqual({ ctrl: true, alt: false })
  })

  it('blurs a focused terminal, clears owned modifiers, and notifies deactivation on disposeTerminalInstance', async () => {
    const { instance } = await mountSingle('term-keybar-dispose')
    const textarea = instance.terminal.textarea!
    textarea.focus()
    expect(document.activeElement).toBe(textarea)
    expect(focusedTerminalId()).toBe('term-keybar-dispose')

    terminalKeyBarStore.toggle('term-keybar-dispose', 'ctrl')
    const deactivated: string[] = []
    const stop = addTerminalDeactivatedListener(id => deactivated.push(id))
    onTestFinished(stop)

    disposeTerminalInstance('term-keybar-dispose')

    expect(document.activeElement).not.toBe(textarea)
    expect(terminalKeyBarStore.modifiersFor('term-keybar-dispose')).toEqual({ ctrl: false, alt: false })
    expect(deactivated).toEqual(['term-keybar-dispose'])
  })

  it('blurs and notifies deactivation when hiding or switching terminals, and excludes inactive or inert terminals from focusedTerminalId', async () => {
    const instanceA = makeMockTerminalInstance()
    const instanceB = makeMockTerminalInstance()
    mockCreateTerminalInstance
      .mockReturnValueOnce(instanceA)
      .mockReturnValueOnce(instanceB)

    const [visible, setVisible] = createSignal(true)
    const [activeId, setActiveId] = createSignal<string | null>('term-keybar-A')
    const baseTab = {
      type: TabType.TERMINAL as const,
      workspaceId: 'ws-1',
      screen: new Uint8Array(),
    }

    const deactivated: string[] = []
    const stop = addTerminalDeactivatedListener(id => deactivated.push(id))
    onTestFinished(stop)

    const { container } = render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            { id: 'term-keybar-A', ...baseTab },
            { id: 'term-keybar-B', ...baseTab },
          ]}
          activeTerminalId={activeId()}
          visible={visible()}
          tileFocused
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))
    onTestFinished(() => {
      terminalKeyBarStore.clear()
      disposeTerminalInstance('term-keybar-A')
      disposeTerminalInstance('term-keybar-B')
    })

    await waitFor(() => {
      expect(getTerminalInstance('term-keybar-A')).toBe(instanceA)
      expect(getTerminalInstance('term-keybar-B')).toBe(instanceB)
    })

    // Initial mount of inactive term-keybar-B must not fire a spurious deactivation.
    expect(deactivated).toEqual([])

    // Focus terminal A, then hide TerminalView via visible={false}.
    instanceA.terminal.textarea!.focus()
    expect(focusedTerminalId()).toBe('term-keybar-A')
    setVisible(false)
    expect(document.activeElement).not.toBe(instanceA.terminal.textarea)
    expect(focusedTerminalId()).toBeUndefined()
    expect(deactivated).toEqual(['term-keybar-A'])

    // Re-show, focus A, then switch activeTerminalId to B.
    setVisible(true)
    instanceA.terminal.textarea!.focus()
    expect(focusedTerminalId()).toBe('term-keybar-A')
    setActiveId('term-keybar-B')
    expect(document.activeElement).not.toBe(instanceA.terminal.textarea)
    expect(focusedTerminalId()).toBeUndefined()
    expect(deactivated).toEqual(['term-keybar-A', 'term-keybar-A'])

    // Even if an inactive wrapper's textarea is focused manually, focusedTerminalId ignores data-active="false".
    instanceA.terminal.textarea!.focus()
    expect(focusedTerminalId()).toBeUndefined()

    // Marking an ancestor inert excludes an active terminal from focusedTerminalId.
    instanceB.terminal.textarea!.focus()
    expect(focusedTerminalId()).toBe('term-keybar-B')
    container.setAttribute('inert', '')
    expect(focusedTerminalId()).toBeUndefined()
    container.removeAttribute('inert')
    expect(focusedTerminalId()).toBe('term-keybar-B')

    // Hiding TerminalView via visible={false} sets data-active="false" so manual focus is also excluded.
    setVisible(false)
    instanceB.terminal.textarea!.focus()
    expect(focusedTerminalId()).toBeUndefined()
    expect(deactivated).toEqual(['term-keybar-A', 'term-keybar-A', 'term-keybar-B'])
  })

  it('does not overwrite an active terminal deactivation when an inactive sibling updates tileFocused in the same batch', async () => {
    const instanceA = makeMockTerminalInstance()
    const instanceB = makeMockTerminalInstance()
    mockCreateTerminalInstance
      .mockReturnValueOnce(instanceA)
      .mockReturnValueOnce(instanceB)

    const [activeId, setActiveId] = createSignal<string | null>('term-batch-A')
    const [tileFocused, setTileFocused] = createSignal(true)
    const baseTab = { type: TabType.TERMINAL as const, workspaceId: 'ws-1', screen: new Uint8Array() }
    const deactivated: string[] = []
    const stop = addTerminalDeactivatedListener(id => deactivated.push(id))
    onTestFinished(stop)

    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[
            { id: 'term-batch-A', ...baseTab },
            { id: 'term-batch-B', ...baseTab },
          ]}
          activeTerminalId={activeId()}
          visible
          tileFocused={tileFocused()}
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))
    onTestFinished(() => {
      terminalKeyBarStore.clear()
      disposeTerminalInstance('term-batch-A')
      disposeTerminalInstance('term-batch-B')
    })

    await waitFor(() => {
      expect(getTerminalInstance('term-batch-A')).toBe(instanceA)
      expect(getTerminalInstance('term-batch-B')).toBe(instanceB)
    })

    // Toggling tileFocused while B is hidden must not emit a spurious deactivation for B.
    setTileFocused(false)
    expect(deactivated).toEqual([])

    // Hide A and toggle tileFocused in one batch while B stays inactive:
    // only A deactivates.
    batch(() => {
      setActiveId(null)
      setTileFocused(true)
    })
    expect(deactivated).toEqual(['term-batch-A'])
  })
})

describe('TerminalView selection toolbar', () => {
  beforeEach(resetTerminalViewMocks)

  it('hides the toolbar while Find is open, also over the match that Find selects, and while the terminal is off screen', async () => {
    // A mock would report no selection, so the terminal is real.
    const terminal = new Terminal({ cols: 40, rows: 6, allowProposedApi: true })
    mockCreateTerminalInstance.mockReturnValue({ ...makeMockTerminalInstance(), terminal, resizer: createTerminalResizer(terminal), dispose: () => terminal.dispose() })
    const [visible, setVisible] = createSignal(true)
    const id = 'term-selection-toolbar'
    render(() => (
      <PreferencesProvider>
        <TerminalView
          isWorkerStreamOnline={() => true}
          terminals={[{ id, type: TabType.TERMINAL, workspaceId: 'ws-1', workerId: 'worker', screen: new Uint8Array() }]}
          activeTerminalId={id}
          visible={visible()}
          tileFocused
          onInput={vi.fn()}
          onResize={vi.fn()}
          onContentReady={vi.fn()}
        />
      </PreferencesProvider>
    ))
    onTestFinished(() => disposeTerminalInstance(id))
    await new Promise<void>(resolve => terminal.write('FAIL TestBackoff\r\nok', resolve))
    const toolbar = () => screen.queryByTestId('quote-selection-popover')

    terminal.select(0, 0, 4)
    expect(toolbar()).toBeInTheDocument()

    expect(openTerminalFind(id, 'Backoff')).toBe(true)
    expect(toolbar()).not.toBeInTheDocument()
    await waitFor(() => expect(terminal.getSelection()).toBe('Backoff'))
    expect(toolbar()).not.toBeInTheDocument()
    fireEvent.click(screen.getByTestId('terminal-find-close'))
    expect(toolbar()).toBeInTheDocument()

    setVisible(false)
    expect(toolbar()).not.toBeInTheDocument()
    setVisible(true)
    expect(toolbar()).toBeInTheDocument()
  })
})
