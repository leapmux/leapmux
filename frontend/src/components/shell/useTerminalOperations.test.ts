import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { TerminalTab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerFile, workerTab, workerTerminal } from '~/api/workerRpc'
import { showWarnToast } from '~/components/common/Toast'
import { useTerminalOperations } from '~/components/shell/useTerminalOperations'
import { disposeTerminalInstance } from '~/components/terminal/TerminalView'
import { TabType, WorktreeAction } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { TabAttentionKind, TabAttentionStateSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { handleTerminalBell } from '~/hooks/terminalEvents'
import { ChannelError } from '~/lib/channelError'
import { createWorkerOnlineStore } from '~/stores/workerOnline.store'
import { deferred, flush, settle } from '~/test-support/async'
import { addTestTab, installTestLayoutBridge } from '~/test-support/layoutBridge'
import { answerCloseTab } from '~/test-support/tabCloseOutcomes'
import { createCanonicalTabPublisher, createTestTabCreation } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { REMOVE_REVIEWED, REVIEWED_HEAD } from '~/test-support/worktreeCloseChoices'

let publisher: ReturnType<typeof createCanonicalTabPublisher>

vi.mock('~/components/common/Toast', () => ({
  showWarnToast: vi.fn(),
}))

vi.mock('~/components/terminal/TerminalView', () => ({
  disposeTerminalInstance: vi.fn(),
}))

vi.mock('~/api/clients', () => ({
  workspaceClient: {
    addTab: vi.fn().mockResolvedValue({}),
    removeTab: vi.fn().mockResolvedValue({}),
  },
}))

// `closeResultToast` is intentionally unmocked so the close tests
// exercise its real implementation, which formats the worktree-failure
// message and forwards to the mocked showWarnToast.
vi.mock('~/api/workerRpc', () => ({
  workerTerminal: {
    sendInput: vi.fn(async () => ({})),
    restartTerminal: vi.fn(async () => ({})),
    listAvailableShells: vi.fn(async () => ({ shells: [], defaultShell: '' })),
    openTerminal: vi.fn(async (workerId: string, request: import('~/generated/proto/leapmux/v1/terminal_pb').OpenTerminalRequest) => {
      if (request.target.case !== 'creation')
        throw new Error('Expected ordinary terminal creation.')
      return {
        terminalId: request.target.value.tabId,
        title: '',
        publication: publisher.publishCreation(TabType.TERMINAL, workerId, request.target.value),
      }
    }),
    resizeTerminal: vi.fn(async () => ({})),
  },
  workerTab: {
    closeTab: vi.fn(),
  },
  workerFile: {
    statFile: vi.fn(async () => ({
      info: { isDir: true },
    })),
  },
  // awaitTabCloseOutcome reads the identity signal of the open scope.
  channelManager: {
    captureOpenScope: () => ({
      identity: { signal: new AbortController().signal },
    }),
  },
}))

const sendInputMock = workerTerminal.sendInput as unknown as ReturnType<typeof vi.fn>
const restartTerminalMock = workerTerminal.restartTerminal as unknown as ReturnType<typeof vi.fn>
const openTerminalMock = workerTerminal.openTerminal as unknown as ReturnType<typeof vi.fn>
const closeTabMock = workerTab.closeTab as unknown as ReturnType<typeof vi.fn>
const listAvailableShellsMock = workerTerminal.listAvailableShells as unknown as ReturnType<typeof vi.fn>
const resizeTerminalMock = workerTerminal.resizeTerminal as unknown as ReturnType<typeof vi.fn>
const statFileMock = workerFile.statFile as unknown as ReturnType<typeof vi.fn>
const showWarnToastMock = showWarnToast as unknown as ReturnType<typeof vi.fn>

/**
 * Park the next SendInput until `release` fires, so a test can type into the
 * queue while the RPC is still in flight.
 */
function parkSendInputOnce(opts: { failAfterRelease?: boolean } = {}): { release: () => void } {
  const gate = deferred<void>()
  sendInputMock.mockImplementationOnce(() => gate.promise.then(() => {
    if (opts.failAfterRelease)
      throw new Error('worker offline')
    return {}
  }))
  return { release: gate.resolve }
}

interface TabOverrides {
  id?: string
  // Explicit undefined overwrites the seeded 100x30 in the fixture spread,
  // which is how a test asks for a tab with no dims at all.
  cols?: number | undefined
  rows?: number | undefined
}

const disposers: Array<() => void> = []

beforeEach(() => {
  sendInputMock.mockClear()
  restartTerminalMock.mockClear()
  openTerminalMock.mockClear()
  statFileMock.mockClear()
  closeTabMock.mockClear()
  listAvailableShellsMock.mockClear()
  showWarnToastMock.mockClear()
  // Reset to default success — individual tests override per scenario.
  restartTerminalMock.mockImplementation(async () => ({}))
  sendInputMock.mockImplementation(async () => ({}))
  openTerminalMock.mockImplementation(async (workerId: string, request: import('~/generated/proto/leapmux/v1/terminal_pb').OpenTerminalRequest) => {
    if (request.target.case !== 'creation')
      throw new Error('Expected ordinary terminal creation.')
    return {
      terminalId: request.target.value.tabId,
      title: '',
      publication: publisher.publishCreation(TabType.TERMINAL, workerId, request.target.value),
    }
  })
  closeTabMock.mockImplementation(answerCloseTab())
  listAvailableShellsMock.mockImplementation(async () => ({ shells: [], defaultShell: '' }))
})

afterEach(() => {
  while (disposers.length > 0) {
    disposers.pop()?.()
  }
})

/**
 * Build a useTerminalOperations instance. When `status` is provided a
 * single terminal tab is registered with the requested status so the
 * input/restart tests can call handlers directly; pass `undefined` for
 * tests that prefer to register tabs themselves (bell / close tests).
 *
 * `tabOverrides` keys override the default tab fields; pass `cols:
 * undefined` (or `rows: undefined`) to exercise the "tab is missing
 * dims" path.
 */
let nextPosition = 0

/**
 * Place a terminal tab: its placement through the op path, everything else
 * into metadata. The split is the point — the hook reads a joined `Tab` and
 * writes worker-sourced fields back to `tabMetadata`, never to the projection.
 */
function addTerminal(
  stores: ReturnType<typeof createTestTabStores>,
  tileId: string,
  fields: { id: string } & TabOverrides & Record<string, unknown>,
) {
  const { id, ...meta } = fields
  nextPosition += 1
  addTestTab({
    type: TabType.TERMINAL,
    id,
    tileId,
    position: `p${nextPosition}`,
    workerId: (meta.workerId as string | undefined) ?? '',
  })
  stores.metadata.patch(id, meta)
}

function setup(
  status?: TerminalStatus,
  tabOverrides: TabOverrides = {},
  isMutatable = true,
  isQuakeTerminal: (id: string) => boolean = () => false,
  onDirectInput?: (tab: TerminalTab) => void,
) {
  const harness = installTestLayoutBridge({ workspaceId: 'ws-1' })
  publisher = createCanonicalTabPublisher(harness)
  let stores!: ReturnType<typeof createTestTabStores>
  const [activeWorkspace] = createSignal<Workspace | null>({ id: 'ws-1' } as Workspace)

  const workerOnline = createWorkerOnlineStore()
  const onCloseExitedTab = vi.fn<(_tab: unknown) => Promise<boolean> | void>()
  let ops!: ReturnType<typeof useTerminalOperations>
  const dispose = createRoot((d) => {
    stores = createTestTabStores('ws-1')
    if (status !== undefined) {
      addTerminal(stores, harness.rootTileId, {
        id: 'tid-1',
        title: 'Terminal',
        workerId: 'worker-1',
        workingDir: '/tmp',
        cols: 100,
        rows: 30,
        terminalStatus: status,
        ...tabOverrides,
      })
    }
    ops = useTerminalOperations({
      view: stores.view,
      metadata: stores.metadata,
      creation: createTestTabCreation(stores),
      activeWorkspace,
      isActiveWorkspaceMutatable: () => isMutatable,
      getCurrentTabContext: () => ({ workerId: 'worker-1', workingDir: '/tmp' }),
      openTerminalDraft: () => {},
      setNewTerminalLoading: () => {},
      setNewShellLoading: () => {},
      isQuakeTerminal,
      isWorkerStreamOnline: workerOnline.isOnline,
      isWorkerAvailableForLaunch: workerOnline.isOnline,
      onCloseExitedTab,
      onDirectInput,
    })
    return d
  })
  disposers.push(dispose)
  return {
    ops,
    ...stores,
    workerOnline,
    onCloseExitedTab,
    /** Place a terminal on the seeded root tile — the only tile that exists. */
    add: (id: string, fields: TabOverrides & Record<string, unknown> = {}) =>
      addTerminal(stores, harness.rootTileId, { id, ...fields }),
  }
}

interface OpenSetupOpts {
  ctx?: { workerId: string, workingDir: string }
  isMutatable?: boolean
  workspace?: Workspace | null
  setNewTerminalLoading?: (v: boolean) => void
  setNewShellLoading?: (v: boolean) => void
  dialogOpen?: () => void
  online?: boolean
  /**
   * Key the stores at a workspace the bridge never delivered, so
   * `focusedTileId` is the locally-minted placeholder leaf — the state a
   * wedged CRDT bootstrap leaves the shell in.
   */
  unbootstrapped?: boolean
}

// Open-terminal-specific setup: lets each test inject a ctx (to
// exercise the "no worker / no workingDir" guard), a dialog open spy,
// and loading-flag spies. Returns `ops` + the store bundle so assertions
// can verify the tab seed.
function setupForOpen(opts: OpenSetupOpts = {}) {
  const harness = installTestLayoutBridge({ workspaceId: 'ws-1' })
  publisher = createCanonicalTabPublisher(harness)
  let stores!: ReturnType<typeof createTestTabStores>
  const [activeWorkspace] = createSignal<Workspace | null>(
    opts.workspace === undefined
      ? ({ id: 'ws-1' } as Workspace)
      : opts.workspace,
  )
  let ops!: ReturnType<typeof useTerminalOperations>
  const dispose = createRoot((d) => {
    stores = createTestTabStores(opts.unbootstrapped ? 'ws-never-bootstrapped' : 'ws-1')
    ops = useTerminalOperations({
      view: stores.view,
      metadata: stores.metadata,
      creation: createTestTabCreation(stores),
      activeWorkspace,
      isActiveWorkspaceMutatable: () => opts.isMutatable ?? true,
      getCurrentTabContext: () => opts.ctx ?? { workerId: 'worker-1', workingDir: '/tmp' },
      openTerminalDraft: opts.dialogOpen ?? (() => {}),
      setNewTerminalLoading: opts.setNewTerminalLoading ?? (() => {}),
      setNewShellLoading: opts.setNewShellLoading ?? (() => {}),
      isQuakeTerminal: () => false,
      isWorkerStreamOnline: () => true,
      isWorkerAvailableForLaunch: () => opts.online ?? true,
      onCloseExitedTab: () => {},
    })
    return d
  })
  disposers.push(dispose)
  return { ops, harness, ...stores }
}

/**
 * An active terminal tab that has already resolved its git identity, sitting in
 * the same directory `getCurrentTabContext` reports (`/tmp`). The optimistic
 * seed reads BOTH the active tab's git fields and its effective git dir, so a
 * test without a real active tab would exercise nothing: `resolveOptimisticGitInfo`
 * returns `{}` for a null tab regardless of the guard.
 */
function seedActiveRepoTab(s: ReturnType<typeof setupForOpen>) {
  addTerminal(s, s.harness.rootTileId, {
    id: 'active-tab',
    workerId: 'worker-1',
    workingDir: '/tmp',
    gitToplevel: '/repo',
  })
  s.selection.setActiveById(TabType.TERMINAL, 'active-tab')
}

describe('useTerminalOperations.handleopenterminal', () => {
  it('happy path: opens a terminal, adds the tab, and flips loading false in the finally', async () => {
    const loadingFlips: boolean[] = []
    const { ops, view } = setupForOpen({
      setNewTerminalLoading: v => loadingFlips.push(v),
    })

    await ops.handleOpenTerminal()

    expect(openTerminalMock).toHaveBeenCalledTimes(1)
    // Shell is empty (default-shell quick action). shellStartDir is
    // forwarded as empty string when the caller didn't pass one.
    expect(openTerminalMock.mock.calls[0]?.[0]).toBe('worker-1')
    expect(openTerminalMock.mock.calls[0]?.[1]).toMatchObject({
      workingDir: '/tmp',
      shell: '',
      shellStartDir: '',
    })
    // Tab was added with the response's terminalId and seeded
    // shellStartDir falling back to workingDir.
    const newTab = view.getTerminalTab(openTerminalMock.mock.calls[0]?.[1].target.value.tabId)
    expect(newTab).toBeDefined()
    expect(newTab?.workerId).toBe('worker-1')
    expect(newTab?.workingDir).toBe('/tmp')
    expect(newTab?.shellStartDir).toBeUndefined()
    // Loading toggled true then false (finally).
    expect(loadingFlips).toEqual([true, false])
  })

  it('forwards an explicit shellStartDir to both the RPC and the tab seed', async () => {
    const { ops, view } = setupForOpen()
    await ops.handleOpenTerminal('/work/dir')
    expect(openTerminalMock.mock.calls[0]?.[1].shellStartDir).toBe('/work/dir')
    const newTab = view.getTerminalTab(openTerminalMock.mock.calls[0]?.[1].target.value.tabId)
    expect(newTab?.shellStartDir).toBe('/work/dir')
  })

  /**
   * The optimistic git seed exists so a new terminal renders under the right
   * branch before the worker's phase-1 broadcast lands. It is only correct when
   * the new tab's working tree is the SAME one as the active tab's — and
   * `effectiveGitDir` is `shellStartDir || workingDir`, so the guard needs
   * `shellStartDir` to reach it. Passing only `workingDir` (which comes from
   * the active tab) made both sides resolve to the same value, so the guard
   * could never reject and "open a terminal here" on a sibling worktree
   * inherited the wrong repo's branch, origin and diff badges.
   */
  it('does NOT seed git info when the new terminal is in a different directory', async () => {
    const s = setupForOpen()
    seedActiveRepoTab(s)

    // `handleOpenTerminal(dir)` passes `dir` as shellStartDir, which is what
    // `effectiveGitDir` prefers -- so this new tab's tree is /repo-worktree
    // while the active tab's is /tmp.
    await s.ops.handleOpenTerminal('/repo-worktree')

    const newTab = s.view.getTerminalTab(openTerminalMock.mock.calls[0]?.[1].target.value.tabId)
    expect(newTab?.gitToplevel).toBeUndefined()
  })

  // The other half of the same guard: when the directories DO match, seeding is
  // the whole point -- without it the tab renders ungrouped until the worker's
  // phase-1 broadcast lands. A test for the rejection alone would still pass if
  // the seed were removed entirely.
  it('does seed git info when the new terminal shares the active tab directory', async () => {
    const s = setupForOpen()
    seedActiveRepoTab(s)

    await s.ops.handleOpenTerminal()

    const newTab = s.view.getTerminalTab(openTerminalMock.mock.calls[0]?.[1].target.value.tabId)
    expect(newTab?.gitToplevel).toBe('/repo')
  })

  it('opens the new-terminal dialog when ctx is missing (no workerId)', async () => {
    const dialogOpen = vi.fn()
    const { ops, view } = setupForOpen({
      ctx: { workerId: '', workingDir: '/tmp' },
      dialogOpen,
    })
    await ops.handleOpenTerminal()
    expect(dialogOpen).toHaveBeenCalledTimes(1)
    expect(openTerminalMock).not.toHaveBeenCalled()
    expect(view.all()).toHaveLength(0)
  })

  it('leaves the location of an offline active tab to the launcher and keeps the shell', async () => {
    const dialogOpen = vi.fn()
    const { ops } = setupForOpen({
      ctx: { workerId: 'offline', workingDir: '/saved/checkout' },
      dialogOpen,
      online: false,
    })

    await ops.handleOpenTerminalWithShell('fish')

    expect(dialogOpen).toHaveBeenCalledExactlyOnceWith({ shell: 'fish' })
    expect(openTerminalMock).not.toHaveBeenCalled()
  })

  it('opens configuration with the exact offline checkout that a menu gave, and the shell', async () => {
    const dialogOpen = vi.fn()
    const { ops } = setupForOpen({ dialogOpen, online: false })
    const checkout = { workerId: 'offline', workingDir: '/saved/checkout' }

    await ops.handleOpenTerminalWithShell('fish', checkout)

    expect(dialogOpen).toHaveBeenCalledExactlyOnceWith({ ...checkout, shell: 'fish' })
    expect(openTerminalMock).not.toHaveBeenCalled()
  })

  it('opens the launcher without an error and without a tab when the folder of the active tab is gone', async () => {
    statFileMock.mockRejectedValueOnce(new ChannelError('rpc', 'file not found', { code: Code.NotFound }))
    const dialogOpen = vi.fn()
    const loadingFlips: boolean[] = []
    const { ops, view } = setupForOpen({
      ctx: { workerId: 'worker-1', workingDir: '/repo-worktrees/deleted' },
      dialogOpen,
      setNewShellLoading: v => loadingFlips.push(v),
    })

    await ops.handleOpenTerminalWithShell('fish')

    expect(statFileMock).toHaveBeenCalledExactlyOnceWith('worker-1', { path: '/repo-worktrees/deleted' }, undefined)
    expect(dialogOpen).toHaveBeenCalledExactlyOnceWith({ shell: 'fish' })
    expect(openTerminalMock).not.toHaveBeenCalled()
    expect(showWarnToastMock).not.toHaveBeenCalled()
    expect(view.all()).toHaveLength(0)
    expect(loadingFlips).toEqual([true, false])
  })

  it('does not check the folder that a menu gave', async () => {
    const { ops } = setupForOpen()
    await ops.handleOpenTerminalWithShell('fish', { workerId: 'worker-1', workingDir: '/repo' })
    expect(statFileMock).not.toHaveBeenCalled()
    expect(openTerminalMock).toHaveBeenCalledOnce()
  })

  it.each(['/saved/checkout', ''])('keeps the offline Worker, checkout "%s" and separate shell start directory', async (workingDir) => {
    const dialogOpen = vi.fn()
    const { ops } = setupForOpen({
      ctx: { workerId: 'offline', workingDir },
      dialogOpen,
      online: false,
    })

    await ops.handleOpenTerminal('/saved/checkout/nested')

    expect(dialogOpen).toHaveBeenCalledExactlyOnceWith({
      workerId: 'offline',
      workingDir,
      shellStartDir: '/saved/checkout/nested',
    })
    expect(openTerminalMock).not.toHaveBeenCalled()
  })

  it('never sends the current directory to an explicit different Worker', async () => {
    const dialogOpen = vi.fn()
    const { ops } = setupForOpen({
      ctx: { workerId: 'original', workingDir: '/private/current' },
      dialogOpen,
    })
    await ops.handleOpenTerminalWithShell('bash', { workerId: 'second' })
    expect(openTerminalMock).not.toHaveBeenCalled()
    expect(dialogOpen).toHaveBeenCalledExactlyOnceWith({ workerId: 'second', shell: 'bash' })
  })

  it('opens an inspected checkout on its Worker while the shortcut still opens on the active Worker', async () => {
    const { ops } = setupForOpen({
      ctx: { workerId: 'active-worker', workingDir: '/shared/checkout' },
    })

    await ops.handleOpenTerminal('/shared/checkout/nested', {
      workerId: 'inspected-worker',
      workingDir: '/shared/checkout',
      checkoutPinId: 'inspection-pin',
    })
    await ops.handleOpenTerminal()

    expect(openTerminalMock).toHaveBeenCalledTimes(2)
    expect(openTerminalMock.mock.calls[0]).toEqual([
      'inspected-worker',
      expect.objectContaining({
        workingDir: '/shared/checkout',
        shellStartDir: '/shared/checkout/nested',
        checkoutPinId: 'inspection-pin',
      }),
      expect.anything(),
    ])
    expect(openTerminalMock.mock.calls[1]).toEqual([
      'active-worker',
      expect.objectContaining({
        workingDir: '/shared/checkout',
        shellStartDir: '',
        checkoutPinId: '',
      }),
      expect.anything(),
    ])
  })

  it('short-circuits silently when the workspace is not mutatable', async () => {
    const dialogOpen = vi.fn()
    const setLoading = vi.fn()
    const { ops, view } = setupForOpen({
      isMutatable: false,
      dialogOpen,
      setNewTerminalLoading: setLoading,
    })
    await ops.handleOpenTerminal()
    expect(openTerminalMock).not.toHaveBeenCalled()
    expect(dialogOpen).not.toHaveBeenCalled()
    expect(setLoading).not.toHaveBeenCalled()
    expect(view.all()).toHaveLength(0)
  })

  // An absent workspace tree must produce a visible placement reason before
  // dispatching a Worker creation request.
  it('refuses before the worker RPC when the workspace has no projected tree', async () => {
    const { ops, view } = setupForOpen({ unbootstrapped: true })

    await ops.handleOpenTerminal()

    expect(openTerminalMock).not.toHaveBeenCalled()
    expect(showWarnToastMock).toHaveBeenCalledTimes(1)
    expect(view.all()).toHaveLength(0)
  })

  it('toasts on RPC failure and still clears the loading flag', async () => {
    openTerminalMock.mockRejectedValueOnce(new Error('boom'))
    const loadingFlips: boolean[] = []
    const { ops } = setupForOpen({
      setNewTerminalLoading: v => loadingFlips.push(v),
    })
    await ops.handleOpenTerminal()
    expect(showWarnToastMock).toHaveBeenCalledTimes(1)
    expect(showWarnToastMock.mock.calls[0]?.[0]).toMatch(/open terminal/i)
    // Finally must run so the spinner doesn't get stuck.
    expect(loadingFlips).toEqual([true, false])
  })
})

describe('useTerminalOperations.handleopenterminalwithshell', () => {
  it('forwards the picked shell to the RPC and uses the shell-loading setter', async () => {
    const shellLoadingFlips: boolean[] = []
    const terminalLoadingFlips: boolean[] = []
    const { ops, view } = setupForOpen({
      setNewShellLoading: v => shellLoadingFlips.push(v),
      setNewTerminalLoading: v => terminalLoadingFlips.push(v),
    })

    await ops.handleOpenTerminalWithShell('/bin/zsh')

    expect(openTerminalMock).toHaveBeenCalledTimes(1)
    expect(openTerminalMock.mock.calls[0]?.[1].shell).toBe('/bin/zsh')
    // The shell-picker path does NOT seed shellStartDir onto the tab,
    // so a later restart re-uses the working directory the worker had
    // at launch rather than a stale per-shell override.
    const newTab = view.getTerminalTab(openTerminalMock.mock.calls[0]?.[1].target.value.tabId)
    expect(newTab?.shellStartDir).toBeUndefined()
    // Only the shell-loading setter fires for the dropdown path.
    expect(shellLoadingFlips).toEqual([true, false])
    expect(terminalLoadingFlips).toEqual([])
  })

  // The branch context menu states WHERE the terminal runs. Without the
  // override, a shell picked from a branch row on another machine would open
  // on whichever worker the focused tab happens to sit on.
  it('opens on the target\'s worker and directory when one is given', async () => {
    const { ops } = setupForOpen({})

    // The fixture's tab context is worker-1 at /tmp, so a leak from it would
    // be visible in either field.
    await ops.handleOpenTerminalWithShell('/bin/zsh', { workerId: 'worker-2', workingDir: '/other/worktree' })

    expect(openTerminalMock).toHaveBeenCalledTimes(1)
    expect(openTerminalMock.mock.calls[0]?.[0]).toBe('worker-2')
    expect(openTerminalMock.mock.calls[0]?.[1]).toMatchObject({
      workingDir: '/other/worktree',
      shell: '/bin/zsh',
    })
  })

  it('falls back to the current tab context when no target is given', async () => {
    const { ops } = setupForOpen({})

    await ops.handleOpenTerminalWithShell('/bin/zsh')

    expect(openTerminalMock.mock.calls[0]?.[0]).toBe('worker-1')
    expect(openTerminalMock.mock.calls[0]?.[1]).toMatchObject({ workingDir: '/tmp' })
  })

  // The dialog is the fallback when neither the target nor the context resolves
  // a whole (worker, directory) pair -- and it has to open ON the target. An
  // `open({})` here would drop what the caller did know and ask the user for a
  // Worker and a path the branch row already stated.
  it('opens the dialog on the target when the pair is incomplete', async () => {
    const dialogOpen = vi.fn()
    const { ops } = setupForOpen({
      ctx: { workerId: '', workingDir: '' },
      dialogOpen,
    })

    await ops.handleOpenTerminalWithShell('/bin/zsh', { workingDir: '/other/worktree' })

    expect(openTerminalMock).not.toHaveBeenCalled()
    expect(dialogOpen).toHaveBeenCalledTimes(1)
    expect(dialogOpen.mock.calls[0]?.[0]).toEqual({ workingDir: '/other/worktree', shell: '/bin/zsh' })
  })
})

describe('useTerminalOperations.handleterminalinput', () => {
  it('routes input to sendInput when status is READY', async () => {
    const { ops } = setup(TerminalStatus.READY)
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x61])) // 'a'
    expect(sendInputMock).toHaveBeenCalledTimes(1)
    expect(restartTerminalMock).not.toHaveBeenCalled()
    const arg = sendInputMock.mock.calls[0]?.[1]
    expect(arg?.terminalId).toBe('tid-1')
  })

  it('keeps one SendInput in flight per terminal so the PTY sees arrival order', async () => {
    // The worker dispatches every inner RPC on its own goroutine, so two calls
    // in flight together can reach the PTY transposed. Two syllables swapped is
    // exactly the corruption CJK typing shows.
    const { ops } = setup(TerminalStatus.READY)
    const parked = parkSendInputOnce()

    const first = ops.handleTerminalInput('tid-1', new TextEncoder().encode('\uC548'))
    await Promise.resolve()
    expect(sendInputMock).toHaveBeenCalledTimes(1)

    // Typed while the first call is still out. Neither may start a second call.
    void ops.handleTerminalInput('tid-1', new TextEncoder().encode('\uB155'))
    void ops.handleTerminalInput('tid-1', new TextEncoder().encode('!'))
    await Promise.resolve()
    expect(sendInputMock).toHaveBeenCalledTimes(1)

    parked.release()
    await first

    // The queued bytes left together, in the order they were typed.
    expect(sendInputMock).toHaveBeenCalledTimes(2)
    expect(new TextDecoder().decode(sendInputMock.mock.calls[0]?.[1].data)).toBe('\uC548')
    expect(new TextDecoder().decode(sendInputMock.mock.calls[1]?.[1].data)).toBe('\uB155!')
  })

  it('starts a fresh queue once a burst has drained', async () => {
    // The queue is dropped when it empties, so a later keystroke must not land
    // in a stale one -- nor be batched onto bytes that already went out.
    const { ops } = setup(TerminalStatus.READY)

    await ops.handleTerminalInput('tid-1', new TextEncoder().encode('a'))
    await ops.handleTerminalInput('tid-1', new TextEncoder().encode('b'))

    expect(sendInputMock).toHaveBeenCalledTimes(2)
    expect(new TextDecoder().decode(sendInputMock.mock.calls[0]?.[1].data)).toBe('a')
    expect(new TextDecoder().decode(sendInputMock.mock.calls[1]?.[1].data)).toBe('b')
  })

  it('retries a failed batch once so a transient RPC failure loses nothing', async () => {
    const { ops } = setup(TerminalStatus.READY)
    const parked = parkSendInputOnce({ failAfterRelease: true })

    const first = ops.handleTerminalInput('tid-1', new TextEncoder().encode('a'))
    await Promise.resolve()
    void ops.handleTerminalInput('tid-1', new TextEncoder().encode('b'))
    parked.release()
    // One failed write must not discard what the user typed, and must not
    // propagate: xterm's onData callback has no error sink. A clean rejection
    // never reached the PTY, so the batch rides again — merged with the bytes
    // typed while it was failing.
    await expect(first).resolves.toBeUndefined()
    expect(sendInputMock).toHaveBeenCalledTimes(2)
    expect(new TextDecoder().decode(sendInputMock.mock.calls[1]?.[1].data)).toBe('ab')
  })

  it('stops draining when the terminal exits mid-burst', async () => {
    const { ops, metadata } = setup(TerminalStatus.READY)
    const parked = parkSendInputOnce()

    const first = ops.handleTerminalInput('tid-1', new TextEncoder().encode('a'))
    await Promise.resolve()
    void ops.handleTerminalInput('tid-1', new TextEncoder().encode('b'))
    // The shell exits while the first write is still out.
    metadata.patch('tid-1', { terminalStatus: TerminalStatus.EXITED })
    parked.release()
    await first

    expect(sendInputMock).toHaveBeenCalledTimes(1)
  })

  it('keeps draining through a transient disconnect', async () => {
    const { ops, workerOnline } = setup(TerminalStatus.READY)
    const parked = parkSendInputOnce()

    const first = ops.handleTerminalInput('tid-1', new TextEncoder().encode('a'))
    await Promise.resolve()
    void ops.handleTerminalInput('tid-1', new TextEncoder().encode('b'))
    // A lost watch stream says nothing about the data path, which can still
    // deliver. The queued keystroke must not be discarded on it — the send
    // attempt itself decides.
    workerOnline.setOnline('worker-1', false)
    parked.release()
    await first

    expect(sendInputMock).toHaveBeenCalledTimes(2)
    expect(new TextDecoder().decode(sendInputMock.mock.calls[1]?.[1].data)).toBe('b')
  })

  it('sends each batch without a per-RPC timeout override', async () => {
    // The queue races the WHOLE send against apiLoadingTimeoutMs (the same
    // deadline sizing every channel RPC uses). A per-RPC timeoutMs here would
    // arm only after the channel opens, so a reconnecting worker would park
    // the queue on the channel-open chain with no deadline at all.
    const { ops } = setup(TerminalStatus.READY)
    await ops.handleTerminalInput('tid-1', new TextEncoder().encode('a'))

    expect(sendInputMock).toHaveBeenCalledTimes(1)
    expect(sendInputMock.mock.calls[0]?.[2]).toBeUndefined()
  })

  it('keeps one queue per terminal across hook instances', async () => {
    // The shell can remount (an error-boundary reset) while a drain is still
    // parked on its in-flight RPC. The queue map is module-level, so the
    // fresh hook instance joins the existing drain instead of racing a
    // second SendInput for the same terminal.
    const firstInstance = setup(TerminalStatus.READY)
    const parked = parkSendInputOnce()

    const first = firstInstance.ops.handleTerminalInput('tid-1', new TextEncoder().encode('a'))
    await Promise.resolve()

    const secondInstance = setup(TerminalStatus.READY)
    void secondInstance.ops.handleTerminalInput('tid-1', new TextEncoder().encode('b'))
    await Promise.resolve()
    // The second instance must not start a SendInput of its own.
    expect(sendInputMock).toHaveBeenCalledTimes(1)

    parked.release()
    await first
    expect(sendInputMock).toHaveBeenCalledTimes(2)
    expect(new TextDecoder().decode(sendInputMock.mock.calls[1]?.[1].data)).toBe('b')
  })

  it('calls restartTerminal when Enter (CR) is pressed on an EXITED terminal', async () => {
    const { ops } = setup(TerminalStatus.EXITED)
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]))
    expect(restartTerminalMock).toHaveBeenCalledTimes(1)
    expect(sendInputMock).not.toHaveBeenCalled()
    const arg = restartTerminalMock.mock.calls[0]?.[1]
    expect(arg).toMatchObject({
      terminalId: 'tid-1',
      cols: 100,
      rows: 30,
    })
  })

  it('keeps the completed Automation output on Enter and lets Ctrl+D close the terminal', async () => {
    const { ops, metadata, onCloseExitedTab } = setup(TerminalStatus.EXITED)
    metadata.patch('tid-1', { automationRunStartedAt: '2026-12-28T08:00:00Z' })
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]))
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x04]))
    expect(restartTerminalMock).not.toHaveBeenCalled()
    expect(onCloseExitedTab).toHaveBeenCalledOnce()
  })

  it('restarts a terminal that failed to start, with the same shell or a chosen one', async () => {
    const { ops } = setup(TerminalStatus.STARTUP_FAILED)
    await ops.restartTerminal('tid-1')
    await ops.restartTerminal('tid-1', '/bin/bash')
    expect(restartTerminalMock.mock.calls.map(([, request]) => request)).toEqual([
      { terminalId: 'tid-1', cols: 100, rows: 30 },
      { terminalId: 'tid-1', cols: 100, rows: 30, shell: '/bin/bash' },
    ])
  })

  it('restarts neither a running, an archived, a quake, nor an unknown terminal', async () => {
    await setup(TerminalStatus.READY).ops.restartTerminal('tid-1')
    await setup(TerminalStatus.STARTUP_FAILED, {}, false).ops.restartTerminal('tid-1')
    await setup(TerminalStatus.STARTUP_FAILED, {}, true, () => true).ops.restartTerminal('tid-1')
    await setup(TerminalStatus.STARTUP_FAILED).ops.restartTerminal('unknown')
    expect(restartTerminalMock).not.toHaveBeenCalled()
  })

  /**
   * A COMPANION terminal has no restart contract: its shell exiting ends it,
   * and the next open of the panel spawns a fresh one.
   *
   * The window is real. The close event lands, the panel begins its retract,
   * xterm still holds focus -- and an Enter in that moment would restart a
   * terminal the store is about to release, leaving a PTY behind that no panel
   * will ever show.
   */
  it('issues no restart for Enter on an exited quake terminal', async () => {
    const { ops } = setup(TerminalStatus.EXITED, {}, true, id => id === 'tid-1')
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]))
    expect(restartTerminalMock).not.toHaveBeenCalled()
    expect(sendInputMock).not.toHaveBeenCalled()
  })

  // And a READY companion still types: the early return is about the EXITED
  // branch below it, not about companions in general.
  it('still sends input to a live quake terminal', async () => {
    const { ops } = setup(TerminalStatus.READY, {}, true, id => id === 'tid-1')
    await ops.handleTerminalInput('tid-1', new TextEncoder().encode('x'))
    expect(sendInputMock).toHaveBeenCalledTimes(1)
  })

  it.each([TerminalStatus.READY, TerminalStatus.EXITED])('suppresses input for status %s while archived', async (status) => {
    const { ops } = setup(status, {}, false)
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]))
    expect(sendInputMock).not.toHaveBeenCalled()
    expect(restartTerminalMock).not.toHaveBeenCalled()
  })

  // Archival suppresses INPUT and nothing else. Reading a dead terminal is the
  // point of keeping the tab, and reflow is what makes a resized window show
  // the buffer correctly -- so the metadata patch that drives it must survive.
  // The guard belongs on input alone; a copy of it here would freeze the
  // archived screen at whatever width it had when the workspace was archived.
  it('still records a resize while archived, and sends no RPC to the dead PTY', async () => {
    const { ops, view } = setup(TerminalStatus.EXITED, {}, false)

    await ops.handleTerminalResize('tid-1', 120, 40)

    expect(view.getTerminalTab('tid-1')).toMatchObject({ cols: 120, rows: 40 })
    // An EXITED terminal sends no resize RPC whatever the archive state, so
    // this half is about the dead PTY, not about archival. The READY case
    // below is what pins archival's own reach.
    expect(resizeTerminalMock).not.toHaveBeenCalled()
  })

  // The assertion the EXITED fixture above CANNOT make: with a live PTY, the
  // resize RPC must still go out while archived. A copy of the input guard at
  // the top of `handleTerminalResize` fails this and passes the EXITED case,
  // which is exactly the regression the pair exists to catch.
  it('still resizes a live terminal while archived', async () => {
    const { ops, view } = setup(TerminalStatus.READY, {}, false)

    await ops.handleTerminalResize('tid-1', 120, 40)

    expect(view.getTerminalTab('tid-1')).toMatchObject({ cols: 120, rows: 40 })
    expect(resizeTerminalMock).toHaveBeenCalledTimes(1)
    expect(resizeTerminalMock.mock.calls[0]?.[1]).toMatchObject({
      terminalId: 'tid-1',
      cols: 120,
      rows: 40,
    })
  })

  // A READY terminal of an offline worker has no PTY this client can reach, and
  // a STARTUP_FAILED one never had one. Both still record the new size for the
  // reflow of the buffer, and neither sends the resize RPC.
  it('records the resize of a STARTUP_FAILED terminal and sends no RPC', async () => {
    resizeTerminalMock.mockClear()
    const { ops, view } = setup(TerminalStatus.STARTUP_FAILED)

    await ops.handleTerminalResize('tid-1', 132, 50)

    expect(view.getTerminalTab('tid-1')).toMatchObject({ cols: 132, rows: 50 })
    expect(resizeTerminalMock).not.toHaveBeenCalled()
  })

  it('records the resize of a READY terminal of an offline worker and sends no RPC', async () => {
    resizeTerminalMock.mockClear()
    const { ops, view, workerOnline } = setup(TerminalStatus.READY)
    workerOnline.setOnline('worker-1', false)

    await ops.handleTerminalResize('tid-1', 132, 50)

    expect(view.getTerminalTab('tid-1')).toMatchObject({ cols: 132, rows: 50 })
    expect(resizeTerminalMock).not.toHaveBeenCalled()
  })

  it('sends the resize as soon as the worker reconnects', async () => {
    resizeTerminalMock.mockClear()
    const { ops, workerOnline } = setup(TerminalStatus.READY)
    workerOnline.setOnline('worker-1', false)
    await ops.handleTerminalResize('tid-1', 132, 50)
    expect(resizeTerminalMock).not.toHaveBeenCalled()

    workerOnline.setOnline('worker-1', true)
    await ops.handleTerminalResize('tid-1', 140, 50)

    expect(resizeTerminalMock).toHaveBeenCalledTimes(1)
    expect(resizeTerminalMock.mock.calls[0]?.[1]).toMatchObject({ terminalId: 'tid-1', cols: 140 })
  })

  it('sends the newest resize after the in-flight size and skips superseded sizes', async () => {
    const { ops, view } = setup(TerminalStatus.READY)
    const reply = deferred<Record<string, never>>()
    resizeTerminalMock.mockImplementationOnce(() => reply.promise)

    const first = ops.handleTerminalResize('tid-1', 120, 40)
    const second = ops.handleTerminalResize('tid-1', 132, 50)
    const latest = ops.handleTerminalResize('tid-1', 140, 55)
    const callsBeforeReply = resizeTerminalMock.mock.calls.length
    reply.resolve({})
    await Promise.all([first, second, latest])

    expect(view.getTerminalTab('tid-1')).toMatchObject({ cols: 140, rows: 55 })
    expect(callsBeforeReply).toBe(1)
    expect(resizeTerminalMock.mock.calls.map(([, dimensions]) => dimensions)).toEqual([
      { terminalId: 'tid-1', cols: 120, rows: 40 },
      { terminalId: 'tid-1', cols: 140, rows: 55 },
    ])
  })

  // The ResizeObserver fires only when the size changes, so nothing else sends a
  // size that the outage held back, and the shell keeps wrapping at the old width.
  describe('resendUnsentSizes', () => {
    beforeEach(() => {
      resizeTerminalMock.mockReset()
      resizeTerminalMock.mockImplementation(async () => ({}))
    })

    it.each([false, true])('keeps the offline resize when reconnect precedes the first reply: %s', async (reconnectFirst) => {
      const { ops, view, workerOnline } = setup(TerminalStatus.READY)
      const reply = deferred<Record<string, never>>()
      resizeTerminalMock.mockImplementationOnce(() => reply.promise)
      const first = ops.handleTerminalResize('tid-1', 120, 40)
      workerOnline.setOnline('worker-1', false)
      await ops.handleTerminalResize('tid-1', 132, 50)
      const callsBeforeReconnect = resizeTerminalMock.mock.calls.length

      const reconnect = () => {
        workerOnline.setOnline('worker-1', true)
        ops.resendUnsentSizes('worker-1')
      }
      if (reconnectFirst)
        reconnect()
      reply.resolve({})
      await first
      if (!reconnectFirst)
        reconnect()
      await settle()

      expect(view.getTerminalTab('tid-1')).toMatchObject({ cols: 132, rows: 50 })
      expect(callsBeforeReconnect).toBe(1)
      expect(resizeTerminalMock.mock.calls.map(([, dimensions]) => dimensions)).toEqual([
        { terminalId: 'tid-1', cols: 120, rows: 40 },
        { terminalId: 'tid-1', cols: 132, rows: 50 },
      ])
    })

    it('sends the current size once when the worker comes back', async () => {
      const { ops, workerOnline } = setup(TerminalStatus.READY)
      workerOnline.setOnline('worker-1', false)
      await ops.handleTerminalResize('tid-1', 120, 40)
      await ops.handleTerminalResize('tid-1', 132, 50)
      expect(resizeTerminalMock).not.toHaveBeenCalled()

      workerOnline.setOnline('worker-1', true)
      ops.resendUnsentSizes('worker-1')
      await settle()

      expect(resizeTerminalMock, 'the two resizes of the outage collapse into the current size').toHaveBeenCalledOnce()
      expect(resizeTerminalMock).toHaveBeenCalledWith('worker-1', { terminalId: 'tid-1', cols: 132, rows: 50 })

      ops.resendUnsentSizes('worker-1')
      await settle()
      expect(resizeTerminalMock, 'one reconnect resends once').toHaveBeenCalledOnce()
    })

    // A resize that changes nothing still costs the shell a repaint, and it
    // would override the size of another client.
    it('sends nothing for a terminal whose size reached the PTY', async () => {
      const { ops } = setup(TerminalStatus.READY)
      await ops.handleTerminalResize('tid-1', 132, 50)
      expect(resizeTerminalMock).toHaveBeenCalledOnce()

      ops.resendUnsentSizes('worker-1')
      await settle()

      expect(resizeTerminalMock).toHaveBeenCalledOnce()
    })

    it('sends nothing for a terminal that the outage did not touch', async () => {
      const { ops, workerOnline } = setup(TerminalStatus.READY)
      workerOnline.setOnline('worker-1', false)
      workerOnline.setOnline('worker-1', true)

      ops.resendUnsentSizes('worker-1')
      await settle()

      expect(resizeTerminalMock).not.toHaveBeenCalled()
    })

    it('leaves the terminal of another worker for the return of that worker', async () => {
      const { ops, add, workerOnline } = setup(TerminalStatus.READY)
      add('tid-2', { workerId: 'worker-2', terminalStatus: TerminalStatus.READY })
      workerOnline.setOnline('worker-1', false)
      workerOnline.setOnline('worker-2', false)
      await ops.handleTerminalResize('tid-1', 120, 40)
      await ops.handleTerminalResize('tid-2', 90, 20)

      workerOnline.setOnline('worker-1', true)
      ops.resendUnsentSizes('worker-1')
      await settle()
      expect(resizeTerminalMock).toHaveBeenCalledOnce()
      expect(resizeTerminalMock).toHaveBeenCalledWith('worker-1', { terminalId: 'tid-1', cols: 120, rows: 40 })

      workerOnline.setOnline('worker-2', true)
      ops.resendUnsentSizes('worker-2')
      await settle()
      expect(resizeTerminalMock).toHaveBeenCalledTimes(2)
      expect(resizeTerminalMock).toHaveBeenLastCalledWith('worker-2', { terminalId: 'tid-2', cols: 90, rows: 20 })
    })

    it('sends nothing to a shell that exited during the outage', async () => {
      const { ops, metadata, workerOnline } = setup(TerminalStatus.READY)
      workerOnline.setOnline('worker-1', false)
      await ops.handleTerminalResize('tid-1', 132, 50)

      workerOnline.setOnline('worker-1', true)
      metadata.patch('tid-1', { terminalStatus: TerminalStatus.EXITED })
      ops.resendUnsentSizes('worker-1')
      await settle()

      expect(resizeTerminalMock).not.toHaveBeenCalled()
    })

    it('sends nothing for a terminal that closed during the outage', async () => {
      const { ops, workerOnline } = setup(TerminalStatus.READY)
      workerOnline.setOnline('worker-1', false)
      await ops.handleTerminalResize('tid-1', 132, 50)
      void ops.handleTerminalClose('tid-1')

      workerOnline.setOnline('worker-1', true)
      ops.resendUnsentSizes('worker-1')
      await settle()

      expect(resizeTerminalMock).not.toHaveBeenCalled()
    })

    // The link can drop again before the resend lands.
    it('keeps the size for the next reconnect when the resend fails', async () => {
      const { ops, workerOnline } = setup(TerminalStatus.READY)
      workerOnline.setOnline('worker-1', false)
      await ops.handleTerminalResize('tid-1', 132, 50)
      workerOnline.setOnline('worker-1', true)
      resizeTerminalMock.mockRejectedValueOnce(new Error('worker unreachable'))

      ops.resendUnsentSizes('worker-1')
      await settle()
      expect(resizeTerminalMock).toHaveBeenCalledOnce()

      ops.resendUnsentSizes('worker-1')
      await settle()
      expect(resizeTerminalMock).toHaveBeenCalledTimes(2)
    })

    // The watch stream reports an outage after the link drops, so a resize in
    // that window reaches the RPC and fails there.
    it('resends a size whose RPC failed before the outage was known', async () => {
      const { ops } = setup(TerminalStatus.READY)
      resizeTerminalMock.mockRejectedValueOnce(new Error('worker unreachable'))
      await expect(ops.handleTerminalResize('tid-1', 132, 50)).resolves.toBeUndefined()

      ops.resendUnsentSizes('worker-1')
      await settle()

      expect(resizeTerminalMock).toHaveBeenCalledTimes(2)
      expect(resizeTerminalMock).toHaveBeenLastCalledWith('worker-1', { terminalId: 'tid-1', cols: 132, rows: 50 })
    })

    it('sends nothing more once a later resize reached the PTY', async () => {
      const { ops, workerOnline } = setup(TerminalStatus.READY)
      workerOnline.setOnline('worker-1', false)
      await ops.handleTerminalResize('tid-1', 120, 40)
      workerOnline.setOnline('worker-1', true)
      await ops.handleTerminalResize('tid-1', 132, 50)
      expect(resizeTerminalMock).toHaveBeenCalledOnce()

      ops.resendUnsentSizes('worker-1')
      await settle()

      expect(resizeTerminalMock).toHaveBeenCalledOnce()
    })

    it('reads the current size at the resend', async () => {
      const { ops, metadata, workerOnline } = setup(TerminalStatus.READY)
      workerOnline.setOnline('worker-1', false)
      await ops.handleTerminalResize('tid-1', 120, 40)
      metadata.patch('tid-1', { cols: 132, rows: 50 })

      workerOnline.setOnline('worker-1', true)
      ops.resendUnsentSizes('worker-1')
      await settle()

      expect(resizeTerminalMock).toHaveBeenCalledWith('worker-1', { terminalId: 'tid-1', cols: 132, rows: 50 })
    })
  })

  // The backend stashes a resize that lands before READY, so the PTY spawns at
  // the final size. An offline worker changes nothing about a STARTING tab,
  // which keeps its status, so the attempt still goes out and can fail alone.
  it('still sends the resize of a STARTING terminal of an offline worker', async () => {
    resizeTerminalMock.mockClear()
    const { ops, workerOnline } = setup(TerminalStatus.STARTING)
    workerOnline.setOnline('worker-1', false)

    await ops.handleTerminalResize('tid-1', 132, 50)

    expect(resizeTerminalMock).toHaveBeenCalledTimes(1)
  })

  it('ignores input other than Enter and Ctrl+D on an EXITED terminal', async () => {
    const { ops, onCloseExitedTab } = setup(TerminalStatus.EXITED)
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x61])) // 'a'
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x0A])) // LF (not CR)
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x0D, 0x0A])) // multi-byte CR
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x04, 0x04])) // multi-byte EOT
    expect(restartTerminalMock).not.toHaveBeenCalled()
    expect(onCloseExitedTab).not.toHaveBeenCalled()
    expect(sendInputMock).not.toHaveBeenCalled()
  })

  it('closes an EXITED terminal tab on Ctrl+D through onCloseExitedTab', async () => {
    const { ops, onCloseExitedTab } = setup(TerminalStatus.EXITED)
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x04]))
    expect(onCloseExitedTab).toHaveBeenCalledTimes(1)
    expect(onCloseExitedTab.mock.calls[0]?.[0]).toMatchObject({ id: 'tid-1', status: TerminalStatus.EXITED })
    expect(restartTerminalMock).not.toHaveBeenCalled()
    expect(sendInputMock).not.toHaveBeenCalled()
  })

  it('still closes an EXITED terminal tab on Ctrl+D when the worker is offline', async () => {
    const { ops, workerOnline, onCloseExitedTab } = setup(TerminalStatus.EXITED)
    workerOnline.setOnline('worker-1', false)
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x04]))
    expect(onCloseExitedTab).toHaveBeenCalledTimes(1)
  })

  it('does not close an EXITED quake terminal or archived workspace tab on Ctrl+D', async () => {
    const quake = setup(TerminalStatus.EXITED, {}, true, id => id === 'tid-1')
    await quake.ops.handleTerminalInput('tid-1', new Uint8Array([0x04]))
    expect(quake.onCloseExitedTab).not.toHaveBeenCalled()

    const archived = setup(TerminalStatus.EXITED, {}, false)
    await archived.ops.handleTerminalInput('tid-1', new Uint8Array([0x04]))
    expect(archived.onCloseExitedTab).not.toHaveBeenCalled()
  })

  it('drops Ctrl+D while a restart is already in flight', async () => {
    const gate = deferred<Record<string, never>>()
    restartTerminalMock.mockImplementationOnce(() => gate.promise)
    const { ops, onCloseExitedTab } = setup(TerminalStatus.EXITED)
    const restart = ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]))
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x04]))
    expect(onCloseExitedTab).not.toHaveBeenCalled()
    gate.resolve({})
    await restart
  })

  it('shows a toast and does not throw when onCloseExitedTab rejects', async () => {
    const { ops, onCloseExitedTab } = setup(TerminalStatus.EXITED)
    onCloseExitedTab.mockRejectedValueOnce(new Error('close failed'))
    await expect(ops.handleTerminalInput('tid-1', new Uint8Array([0x04]))).resolves.toBeUndefined()
    expect(showWarnToastMock).toHaveBeenCalledTimes(1)
    expect(showWarnToastMock.mock.calls[0]?.[0]).toMatch(/close/i)
  })

  it('invokes onDirectInput only on accepted user READY PTY input and successful EXITED Enter restart', async () => {
    const onDirectInput = vi.fn()
    const ready = setup(TerminalStatus.READY, {}, true, () => false, onDirectInput)
    await ready.ops.handleTerminalInput('tid-1', new Uint8Array([0x61]))
    expect(onDirectInput).toHaveBeenCalledTimes(1)

    // Non-user xterm query/focus/mouse replies do not trigger onDirectInput.
    onDirectInput.mockClear()
    await ready.ops.handleTerminalInput('tid-1', new Uint8Array([0x1B, 0x5B, 0x49]), { fromUser: false })
    expect(onDirectInput).not.toHaveBeenCalled()

    // Offline READY terminal does not fire onDirectInput.
    onDirectInput.mockClear()
    ready.workerOnline.setOnline('worker-1', false)
    await ready.ops.handleTerminalInput('tid-1', new Uint8Array([0x61]))
    expect(onDirectInput).not.toHaveBeenCalled()

    // Quake terminal input does not fire onDirectInput.
    const quake = setup(TerminalStatus.READY, {}, true, id => id === 'tid-1', onDirectInput)
    await quake.ops.handleTerminalInput('tid-1', new Uint8Array([0x61]))
    expect(onDirectInput).not.toHaveBeenCalled()

    // EXITED: swallowed keys, non-user CR, Ctrl+D, and failed restart do not fire onDirectInput; successful CR restart does.
    const exited = setup(TerminalStatus.EXITED, {}, true, () => false, onDirectInput)
    await exited.ops.handleTerminalInput('tid-1', new Uint8Array([0x61]))
    await exited.ops.handleTerminalInput('tid-1', new Uint8Array([0x04]))
    await exited.ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]), { fromUser: false })
    expect(onDirectInput).not.toHaveBeenCalled()
    restartTerminalMock.mockRejectedValueOnce(new Error('worker offline'))
    await exited.ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]))
    expect(onDirectInput).not.toHaveBeenCalled()
    await exited.ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]))
    expect(onDirectInput).toHaveBeenCalledTimes(1)
  })

  it('drops input while the worker is offline, and accepts it as soon as the worker reconnects', async () => {
    sendInputMock.mockClear()
    restartTerminalMock.mockClear()
    const { ops, workerOnline, metadata } = setup(TerminalStatus.READY)
    workerOnline.setOnline('worker-1', false)
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x61]))
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]))
    expect(sendInputMock).not.toHaveBeenCalled()
    expect(restartTerminalMock, 'a READY terminal offers no restart').not.toHaveBeenCalled()
    expect(metadata.get('tid-1')?.terminalStatus, 'the outage rewrites no status').toBe(TerminalStatus.READY)

    workerOnline.setOnline('worker-1', true)
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x62]))

    expect(sendInputMock).toHaveBeenCalledTimes(1)
    expect(new TextDecoder().decode(sendInputMock.mock.calls[0]?.[1].data)).toBe('b')
  })

  it('keeps accepting input while only another worker is offline', async () => {
    sendInputMock.mockClear()
    const { ops, workerOnline } = setup(TerminalStatus.READY)
    workerOnline.setOnline('worker-2', false)

    await ops.handleTerminalInput('tid-1', new Uint8Array([0x61]))

    expect(sendInputMock).toHaveBeenCalledTimes(1)
  })

  it('still restarts an EXITED terminal of an offline worker on Enter', async () => {
    restartTerminalMock.mockClear()
    const { ops, workerOnline } = setup(TerminalStatus.EXITED)
    workerOnline.setOnline('worker-1', false)

    await ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]))

    expect(restartTerminalMock, 'the attempt decides, and a failure shows a toast').toHaveBeenCalledTimes(1)
  })

  it('drops input on STARTING/STARTUP_FAILED', async () => {
    for (const status of [TerminalStatus.STARTING, TerminalStatus.STARTUP_FAILED]) {
      sendInputMock.mockClear()
      restartTerminalMock.mockClear()
      const { ops } = setup(status)
      await ops.handleTerminalInput('tid-1', new Uint8Array([0x61]))
      await ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]))
      expect(sendInputMock, `status=${status}`).not.toHaveBeenCalled()
      expect(restartTerminalMock, `status=${status}`).not.toHaveBeenCalled()
    }
  })

  it('shows a toast and does not throw when restartTerminal fails', async () => {
    restartTerminalMock.mockImplementation(async () => {
      throw new Error('worker offline')
    })
    const { ops } = setup(TerminalStatus.EXITED)
    // Must not propagate — the keystroke handler is called from xterm's
    // onData callback, which has no error sink.
    await expect(ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]))).resolves.toBeUndefined()
    expect(restartTerminalMock).toHaveBeenCalledTimes(1)
    expect(showWarnToastMock).toHaveBeenCalledTimes(1)
    expect(showWarnToastMock.mock.calls[0]?.[0]).toMatch(/restart/i)
  })

  it('does not call any RPC when the tab is missing', async () => {
    // Setup with a status — the tab is registered. Then call with an
    // unknown id so getTerminalTab returns undefined.
    const { ops } = setup(TerminalStatus.EXITED)
    await ops.handleTerminalInput('unknown-tid', new Uint8Array([0x0D]))
    expect(sendInputMock).not.toHaveBeenCalled()
    expect(restartTerminalMock).not.toHaveBeenCalled()
  })

  it('drops overlapping Enter presses while a restart is in flight', async () => {
    // Keep the first restart unresolved so the in-flight guard stays
    // armed. A held Enter (autorepeat) would otherwise fire one RPC
    // per keystroke and toast-spam the user with FailedPrecondition
    // rejects from the backend.
    const gate = deferred<Record<string, never>>()
    restartTerminalMock.mockImplementationOnce(() => gate.promise)
    const { ops } = setup(TerminalStatus.EXITED)
    const firstPress = ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]))
    // Second/third presses must be no-ops while the first call is pending.
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]))
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]))
    expect(restartTerminalMock).toHaveBeenCalledTimes(1)
    expect(showWarnToastMock).not.toHaveBeenCalled()
    gate.resolve({})
    await firstPress
  })

  it('falls back to default cols/rows when the tab is missing dims', async () => {
    // Build a tab without explicit cols/rows; handler should fall back
    // to the documented 80x25 default rather than sending undefined.
    const { ops } = setup(TerminalStatus.EXITED, { cols: undefined, rows: undefined })
    await ops.handleTerminalInput('tid-1', new Uint8Array([0x0D]))
    expect(restartTerminalMock).toHaveBeenCalledTimes(1)
    const arg = restartTerminalMock.mock.calls[0]?.[1]
    expect(arg?.cols).toBe(80)
    expect(arg?.rows).toBe(25)
  })
})

describe('useTerminalOperations.availableshells', () => {
  it('loads shells from listAvailableShells on mount when a worker is present', async () => {
    listAvailableShellsMock.mockResolvedValueOnce({
      shells: ['/bin/zsh', '/bin/bash'],
      defaultShell: '/bin/zsh',
    })
    const { ops } = setup()
    await flush()
    await flush()
    expect(listAvailableShellsMock).toHaveBeenCalledTimes(1)
    expect(listAvailableShellsMock).toHaveBeenCalledWith('worker-1')
    expect(ops.availableShells()).toEqual(['/bin/zsh', '/bin/bash'])
    expect(ops.defaultShell()).toBe('/bin/zsh')
  })

  it('clears shells on RPC failure', async () => {
    listAvailableShellsMock.mockRejectedValueOnce(new Error('worker offline'))
    const { ops } = setup()
    await flush()
    await flush()
    expect(ops.availableShells()).toEqual([])
    expect(ops.defaultShell()).toBe('')
  })
})

describe('terminal bell via watch events', () => {
  it('leaves local notification unset on handleTerminalBell because Worker tab_attention owns terminal badges', () => {
    const { view, selection, metadata, add } = setup()
    add('term-1')
    add('term-2')
    selection.setActiveById(TabType.TERMINAL, 'term-2')
    handleTerminalBell('term-1', {
      visibleKeyForTile: tileId => selection.activeKeyForTile(tileId),
      metadata,
      selection,
      getActiveWorkspaceId: () => 'ws-1',
    })
    expect(view.getTerminalTab('term-1')?.hasNotification).not.toBe(true)
    expect(view.getTerminalTab('term-2')?.hasNotification).not.toBe(true)
  })

  it('derives terminal notification dot from synced Worker TabAttentionState and clears on ack', () => {
    const { view, metadata, add } = setup()
    add('term-1', { workerId: 'w-1' })
    add('term-2', { workerId: 'w-1' })

    metadata.applyTabAttentionState('w-1', create(TabAttentionStateSchema, {
      tab: { tabType: TabType.TERMINAL, tabId: 'term-1' },
      attentionSeq: 1n,
      ackSeq: 0n,
      kind: TabAttentionKind.ACTIVITY,
      occurredAtMs: 1000n,
    }))
    expect(view.getTerminalTab('term-1')?.hasNotification).toBe(true)
    expect(view.getTerminalTab('term-2')?.hasNotification).not.toBe(true)

    metadata.applyTabAttentionState('w-1', create(TabAttentionStateSchema, {
      tab: { tabType: TabType.TERMINAL, tabId: 'term-1' },
      attentionSeq: 1n,
      ackSeq: 1n,
      kind: TabAttentionKind.ACTIVITY,
      occurredAtMs: 1000n,
    }))
    expect(view.getTerminalTab('term-1')?.hasNotification).toBe(false)
  })
})

describe('useTerminalOperations.handleterminalclose', () => {
  it('removes the terminal tab synchronously and fires closeTab without an answer by default', () => {
    const { ops, view, add } = setup()
    add('term-close', { workerId: 'w-1' })

    // Never resolves so the test stays in the synchronous-effects window.
    closeTabMock.mockReturnValueOnce(new Promise(() => {}))

    void ops.handleTerminalClose('term-close')

    expect(view.getTerminalTab('term-close')).toBeUndefined()
    expect(closeTabMock).toHaveBeenCalledWith('w-1', expect.objectContaining({
      tab: { tabType: TabType.TERMINAL, tabId: 'term-close' },
      worktreeAction: WorktreeAction.UNSPECIFIED,
    }))
  })

  /**
   * Disposal must run BEFORE the tombstone, and must not capture the buffer.
   *
   * `emitRemoveTab` applies to `speculativeState` synchronously and bumps
   * `pendingVersion`, so Solid flushes the metadata retention sweep before the
   * next statement. Disposing afterwards fired the screen sink for a tab the
   * sweep had just reclaimed, re-creating its metadata row — carrying a full
   * serialized scrollback — with nothing left to evict it until some other tab
   * happened to be created or closed. Capturing at all is pointless here: the
   * tab is being destroyed, so the bytes have no future reader.
   */
  it('disposes the xterm before tombstoning the tab, without capturing the buffer', () => {
    const { ops, add } = setup()
    add('term-order', { workerId: 'w-1' })
    vi.mocked(disposeTerminalInstance).mockClear()
    closeTabMock.mockReturnValueOnce(new Promise(() => {}))

    void ops.handleTerminalClose('term-order')

    expect(disposeTerminalInstance).toHaveBeenCalledWith('term-order', { captureScreen: false })
  })

  it('passes through the worktreeAction argument', async () => {
    const { ops, add } = setup()
    add('term-remove', { workerId: 'w-1' })

    closeTabMock.mockImplementationOnce(answerCloseTab())

    void ops.handleTerminalClose('term-remove', REMOVE_REVIEWED)
    await flush()

    expect(closeTabMock).toHaveBeenCalledWith('w-1', expect.objectContaining({
      tab: { tabType: TabType.TERMINAL, tabId: 'term-remove' },
      worktreeAction: WorktreeAction.REMOVE,
      expectedHeadCommit: REVIEWED_HEAD,
    }))
  })

  it('toasts a failure_message on partial failure', async () => {
    const { ops, add } = setup()
    add('term-fail', { workerId: 'w-1' })

    closeTabMock.mockImplementationOnce(answerCloseTab({
      worktreeId: 'wt-1',
      worktreePath: '/some/wt',
      failureMessage: 'Failed to remove worktree',
      failureDetail: 'git worktree remove exit 128',
    }))

    void ops.handleTerminalClose('term-fail', REMOVE_REVIEWED)
    await flush()

    expect(showWarnToastMock).toHaveBeenCalledWith('Failed to remove worktree: git worktree remove exit 128')
  })

  it('toasts a generic failure on RPC reject', async () => {
    const { ops, add } = setup()
    add('term-reject', { workerId: 'w-1' })

    const err = new Error('offline')
    closeTabMock.mockRejectedValueOnce(err)

    void ops.handleTerminalClose('term-reject')
    await flush()

    expect(showWarnToastMock).toHaveBeenCalledWith('Failed to close terminal', err)
  })
})
