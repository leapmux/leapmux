import type { TabBusyReason } from '~/components/shell/tabBusyProbe'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useTabOperations } from '~/components/shell/useTabOperations'
import { MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType, WorktreeAction, WorktreeRemovalOutcome } from '~/generated/proto/leapmux/v1/common_pb'
import { LastTabCloseTarget } from '~/generated/proto/leapmux/v1/git_pb'
import { TerminalProcessSchema } from '~/generated/proto/leapmux/v1/terminal_pb'
import { ChannelError } from '~/lib/channelError'
import { createChatStore, MAX_BACKGROUND_CHAT_MESSAGES } from '~/stores/chat.store'
import { emitAddTab, emitRemoveTab } from '~/stores/tabOps'
import { deferred, flush } from '~/test-support/async'
import { installTestBridge } from '~/test-support/crdtBridge'
import { makeMessage } from '~/test-support/messageFactory'
import { createCanonicalTabPublisher, createTestTabCreation } from '~/test-support/tabPublication'
import { createTestFloatingWindowStore, createTestTabStores } from '~/test-support/tabStores'

// Default: every FILE / AGENT / TERMINAL close path now routes through
// inspectLastTabClose, so a vi.fn() with no implementation would resolve
// to `undefined` and trip the `status.shouldPrompt` access. Default to
// the no-prompt happy path; per-test overrides use mockResolvedValueOnce.
// Each mock forwards the worker RPC's (workerId, req, ...) arguments, so
// the param list is typed as `unknown[]`; tests read them back via
// `mock.calls[0]` and narrow `req` with a per-call `as { ... }` cast.
let publisher: ReturnType<typeof createCanonicalTabPublisher>

const mockInspectLastTabClose = vi.fn((..._args: unknown[]) => Promise.resolve({ shouldPrompt: false } as unknown))
const mockPushBranch = vi.fn((..._args: unknown[]) => {})
const mockRegisterTabPayload = vi.fn((..._args: unknown[]) => Promise.resolve({}))
const mockCloseTab = vi.fn((..._args: unknown[]) => Promise.resolve({}))
const mockShowWarnToast = vi.fn()
const mockShowInfoToast = vi.fn()

vi.mock('~/api/workerRpc', () => ({
  workerGit: {
    inspectLastTabClose: (...args: unknown[]) => mockInspectLastTabClose(...args),
    pushBranch: (...args: unknown[]) => mockPushBranch(...args),
  },
  workerPrivate: {
    registerTabPayload: async (...args: unknown[]) => {
      const activePublisher = publisher
      const result = await mockRegisterTabPayload(...args)
      const [workerId, request] = args as [string, import('~/generated/proto/leapmux/v1/worker_private_pb').RegisterTabPayloadRequest]
      const kinds = { file: TabType.FILE, image: TabType.IMAGE, browser: TabType.BROWSER } as const
      const kind = request.payload?.kind.case
      const type = kind === undefined
        ? TabType.UNSPECIFIED
        : kinds[kind]
      return {
        ...result,
        publication: activePublisher.publishCreation(type, workerId, request.creation),
      }
    },
  },
  workerTab: {
    closeTab: (...args: unknown[]) => mockCloseTab(...args),
  },
}))

vi.mock('~/components/common/Toast', () => ({
  showInfoToast: (...args: unknown[]) => mockShowInfoToast(...args),
  showWarnToast: (...args: unknown[]) => mockShowWarnToast(...args),
}))

vi.mock('~/components/terminal/TerminalView', () => ({
  getTerminalInstance: vi.fn(() => undefined),
}))

function makeUserMessage(id: string, seq: bigint) {
  return makeMessage({
    id,
    seq,
    source: MessageSource.USER,
    content: new TextEncoder().encode('{"content":"test"}'),
  })
}

const DEFAULT_SCROLL_STATE: () => SavedViewportScroll | undefined = () => ({ atBottom: false, hasMoreNewer: false })

let nextPosition = 0

/** Place a FILE tab through the op path, with its path in metadata. */
function addFile(
  stores: ReturnType<typeof createTestTabStores>,
  id: string,
  tileId: string,
  filePath: string,
) {
  nextPosition += 1
  emitAddTab({
    type: TabType.FILE,
    id,
    tileId,
    position: `p${nextPosition}`,
    workerId: 'w-1',
  })
  stores.metadata.patch(id, { filePath })
}

/** Place an agent tab through the op path. */
function addAgent(
  stores: ReturnType<typeof createTestTabStores>,
  id: string,
  tileId: string,
  position?: string,
  meta: Record<string, unknown> = {},
) {
  nextPosition += 1
  emitAddTab({
    type: TabType.AGENT,
    id,
    tileId,
    position: position ?? `p${nextPosition}`,
    workerId: 'w-1',
  })
  if (Object.keys(meta).length > 0)
    stores.metadata.patch(id, meta)
}

function setup(
  getScrollState: () => SavedViewportScroll | undefined = DEFAULT_SCROLL_STATE,
  // Default ONLINE, because that is the normal state and it is the state in
  // which a transport failure must NOT be read as "the worker is gone".
  workerOnlineState: (workerId: string) => boolean | undefined = () => true,
  // `unbootstrapped` keys the stores at a workspace the bridge never
  // delivered, so placement has no projected tree to resolve to.
  // `busyReason` is what the busy probe reports for every tab; null (the
  // default) means nothing is running, which is the normal case.
  opts: {
    unbootstrapped?: boolean
    emptyWorkspace?: boolean
    busyReason?: TabBusyReason | null
    getActiveWorkspaceId?: () => string | undefined
    /** The Worker and directory of the current tab; defaults to `w-1` at `/tmp`. */
    tabContext?: { workerId: string, workingDir: string }
    /** The online Workers of the account; defaults to `w-1` alone. */
    onlineWorkerIds?: readonly string[]
    /** The browser profiles of every Worker, or a listing that fails; defaults to none. */
    browserProfiles?: readonly string[] | Error
  } = {},
) {
  // Override the global test bridge with a known tile id so the
  // projection's root leaf is the tile these tests address.
  const harness = installTestBridge({ rootTileId: 'tile-1' })
  publisher = createCanonicalTabPublisher(harness)
  const stores = createTestTabStores(opts.unbootstrapped ? 'ws-never-bootstrapped' : 'ws-test')
  const { view, metadata, selection, layoutStore } = stores
  const chatStore = createChatStore()

  const tileId = 'tile-1'
  layoutStore.setFocusedTile(tileId)

  if (!opts.emptyWorkspace) {
    addAgent(stores, 'agent-a', tileId, 'a')
    addAgent(stores, 'agent-b', tileId, 'b')
    selection.setActiveById(TabType.AGENT, 'agent-a')
  }

  // handleAgentClose / handleTerminalClose return Promise<CloseTabResponse |
  // undefined>, but these tests only assert how they're invoked (call args),
  // not the resolved outcome, so a plain vi.fn() (resolving undefined) is enough.
  const handleAgentClose = vi.fn()
  const handleTerminalClose = vi.fn()
  // The descendant path retires locally instead of firing a per-child RPC, so
  // this is the seam that records which subagents went, and in what order.
  const retireAgentTabLocally = vi.fn()

  const listBrowserProfiles = vi.fn(async (_workerId: string): Promise<readonly string[]> => {
    if (opts.browserProfiles instanceof Error)
      throw opts.browserProfiles
    return opts.browserProfiles ?? []
  })

  const ops = useTabOperations({
    view,
    metadata,
    selection,
    chatStore,
    layoutStore,
    agentOps: {
      handleAgentClose,
      retireAgentTabLocally,
    } as never,
    termOps: {
      handleTerminalClose,
    } as never,
    activeTab: () => selection.activeTabForWorkspace('ws-test'),
    getCurrentTabContext: () => ({
      workerId: opts.tabContext?.workerId ?? 'w-1',
      workingDir: opts.tabContext?.workingDir ?? '/tmp',
      homeDir: '/home/test',
      gitToplevel: '',
    }),
    focusEditor: vi.fn(),
    getScrollState,
    getActiveWorkspaceId: opts.getActiveWorkspaceId ?? (() => 'ws-test'),
    busyProbe: {
      probe: async () => opts.busyReason ?? null,
      probeMany: async () => [],
    },
    workerOnlineState,
    onlineWorkerIds: () => opts.onlineWorkerIds ?? ['w-1'],
    listBrowserProfiles,
    creation: createTestTabCreation(stores),
  })

  return {
    ...stores,
    chatStore,
    ops,
    tileId,
    listBrowserProfiles,
    handleAgentClose,
    handleTerminalClose,
    retireAgentTabLocally,
    addFile: (id: string, filePath: string, onTile = tileId) => addFile(stores, id, onTile, filePath),
    addAgent: (id: string, onTile = tileId, meta: Record<string, unknown> = {}) =>
      addAgent(stores, id, onTile, undefined, meta),
    addTerminal: (id: string, onTile = tileId) => {
      nextPosition += 1
      emitAddTab({
        type: TabType.TERMINAL,
        id,
        tileId: onTile,
        position: `p${nextPosition}`,
        workerId: 'w-1',
      })
    },
  }
}

// The worktree outcome report crosses several awaits before it toasts: the
// per-tab close guard, the Promise.all over the group, the fold, then the
// message. A fixed tick count is brittle across all of them, so yield to the
// macrotask queue once, which drains every pending microtask first.
function settle() {
  return new Promise(resolve => setTimeout(resolve, 0))
}

describe('useTabOperations', () => {
  afterEach(() => {
    mockInspectLastTabClose.mockReset()
    mockInspectLastTabClose.mockImplementation(() => Promise.resolve({ shouldPrompt: false } as unknown))
    mockPushBranch.mockReset()
    mockRegisterTabPayload.mockReset()
    mockCloseTab.mockReset()
    mockRegisterTabPayload.mockImplementation(() => Promise.resolve({}))
    mockCloseTab.mockImplementation(() => Promise.resolve({}))
    mockShowWarnToast.mockReset()
    mockShowInfoToast.mockReset()
  })

  describe('file-tab E2EE worker round-trip', () => {
    it.each(['file', 'image'] as const)('waits for %s persistence and suppresses duplicate pending opens', async (kind) => {
      await createRoot(async (dispose) => {
        const persisted = deferred<object>()
        try {
          const { ops, view } = setup()
          mockRegisterTabPayload.mockReturnValueOnce(persisted.promise)
          const open = () => kind === 'file'
            ? ops.handleFileOpen('/tmp/pending.go')
            : ops.handleChatImageOpen({
                agentId: 'agent-a',
                seq: 42n,
                index: 0,
                title: 'Read',
                workerId: 'w-1',
                workingDir: '/tmp',
              })
          open()
          open()
          await flush()
          const type = kind === 'file'
            ? TabType.FILE
            : TabType.IMAGE
          expect(view.forWorkspace('ws-test').filter(t => t.type === type)).toHaveLength(0)
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)
          persisted.resolve({})
          await flush()
          expect(view.forWorkspace('ws-test').filter(t => t.type === type)).toHaveLength(1)
        }
        finally {
          persisted.resolve({})
          await flush()
          dispose()
        }
      })
    })

    it.each(['file', 'image'] as const)('retains a published %s when local placement changes', async (kind) => {
      await createRoot(async (dispose) => {
        const persisted = deferred<object>()
        try {
          const { ops, view, layoutStore } = setup()
          mockRegisterTabPayload.mockReturnValueOnce(persisted.promise)
          if (kind === 'file') {
            ops.handleFileOpen('/tmp/unplaced.go')
          }
          else {
            ops.handleChatImageOpen({
              agentId: 'agent-a',
              seq: 42n,
              index: 0,
              title: 'Read',
              workerId: 'w-1',
              workingDir: '/tmp',
            })
          }
          const refused = vi.spyOn(layoutStore, 'placementTileId').mockReturnValue('')
          try {
            persisted.resolve({})
            await settle()
            expect(view.all().filter(t => t.type === (kind === 'file'
              ? TabType.FILE
              : TabType.IMAGE))).toHaveLength(1)
            expect(mockCloseTab).not.toHaveBeenCalled()
            expect(mockShowWarnToast).not.toHaveBeenCalled()
          }
          finally {
            refused.mockRestore()
          }
        }
        finally {
          persisted.resolve({})
          await settle()
          dispose()
        }
      })
    })

    it('retains a published payload after the active workspace changes', async () => {
      await createRoot(async (dispose) => {
        const persisted = deferred<object>()
        try {
          let activeWorkspace = 'ws-test'
          const { ops, view } = setup(DEFAULT_SCROLL_STATE, () => true, {
            getActiveWorkspaceId: () => activeWorkspace,
          })
          mockRegisterTabPayload.mockReturnValueOnce(persisted.promise)
          ops.handleFileOpen('/tmp/workspace-changed.go')
          activeWorkspace = 'ws-other'
          persisted.resolve({})
          await settle()
          expect(view.all().some(t => t.type === TabType.FILE)).toBe(true)
          expect(mockCloseTab).not.toHaveBeenCalled()
        }
        finally {
          persisted.resolve({})
          await settle()
          dispose()
        }
      })
    })

    it('allows retry after payload registration fails', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          mockRegisterTabPayload.mockRejectedValueOnce(new Error('registration failed'))
          ops.handleFileOpen('/tmp/retry.go')
          await settle()
          expect(view.all().some(t => t.type === TabType.FILE)).toBe(false)
          expect(mockShowWarnToast).toHaveBeenCalled()
          ops.handleFileOpen('/tmp/retry.go')
          await settle()
          expect(view.all().filter(t => t.type === TabType.FILE)).toHaveLength(1)
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(2)
        }
        finally {
          dispose()
        }
      })
    })

    describe('requestBrowserOpen', () => {
      it('registers a browser payload with no owner at the current tab\'s Worker and directory', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops, view } = setup()
            ops.requestBrowserOpen()
            await settle()
            expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)
            const [workerId, req] = mockRegisterTabPayload.mock.calls[0] ?? []
            expect(workerId).toBe('w-1')
            expect(req).toMatchObject({
              payload: {
                workingDir: '/tmp',
                kind: {
                  case: 'browser',
                  value: {
                    url: 'about:blank',
                    ownerTabId: '',
                    boundAgentId: '',
                    networkWorkerId: '',
                  },
                },
              },
              // After the tile's selected tab, as every other new tab lands.
              creation: {
                placement: { relativeTabId: 'agent-a' },
              },
            })
            expect(view.all().filter(t => t.type === TabType.BROWSER)).toHaveLength(1)
            expect(ops.newBrowserTabDialog.value()).toBeNull()
          }
          finally {
            dispose()
          }
        })
      })

      it.each(['resolves', 'rejects'])('keeps the original placement when the profile lookup %s after selection changes', async (result) => {
        await createRoot(async (dispose) => {
          try {
            const { ops, view, layoutStore, tileId, addAgent, listBrowserProfiles } = setup()
            const otherTile = layoutStore.splitTile(tileId, 'horizontal')!
            addAgent('agent-c', otherTile)
            const sourceTile = view.getById(TabType.AGENT, 'agent-a')!.tileId!
            expect(sourceTile).not.toBe(otherTile)
            layoutStore.setFocusedTile(sourceTile)

            const listing = deferred<readonly string[]>()
            listBrowserProfiles.mockReturnValueOnce(listing.promise)
            ops.requestBrowserOpen({ workerId: 'w-1', workingDir: '/repo' })
            ops.handleTabSelect(view.getById(TabType.AGENT, 'agent-c')!)
            expect(layoutStore.focusedTileIdFor('ws-test')).toBe(otherTile)
            if (result === 'resolves')
              listing.resolve([])
            else
              listing.reject(new Error('listing failed'))
            await settle()
            expect(mockRegisterTabPayload).toHaveBeenCalledOnce()
            const [, request] = mockRegisterTabPayload.mock.calls[0] ?? []
            expect(request).toMatchObject({
              payload: { workingDir: '/repo' },
              creation: {
                placement: {
                  workspaceId: 'ws-test',
                  destination: { case: 'tileId', value: sourceTile },
                  relativeTabId: 'agent-a',
                },
              },
            })
          }
          finally {
            dispose()
          }
        })
      })

      // The branch and repository menus pass their checkout, which is often on
      // another machine than the focused tab.
      it('runs the browser where the target says, not where the current tab is', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            ops.requestBrowserOpen({ workerId: 'w-2', workingDir: '/srv/repo' })
            await settle()
            const [workerId, req] = mockRegisterTabPayload.mock.calls[0] ?? []
            expect(workerId).toBe('w-2')
            expect(req).toMatchObject({
              payload: {
                workingDir: '/srv/repo',
                kind: { case: 'browser' },
              },
            })
          }
          finally {
            dispose()
          }
        })
      })

      it('shares one attempt between clicks while the open is pending', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops, view } = setup()
            const pending = deferred<object>()
            mockRegisterTabPayload.mockImplementationOnce(() => pending.promise)
            ops.requestBrowserOpen()
            ops.requestBrowserOpen()
            await settle()
            expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)
            pending.resolve({})
            await settle()
            expect(view.all().filter(t => t.type === TabType.BROWSER)).toHaveLength(1)
          }
          finally {
            dispose()
          }
        })
      })

      // The empty tile has no tab of its own, so the workspace's other tabs
      // answer.
      it('falls back to a Worker of the workspace when the current tab context has none', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops, metadata } = setup(DEFAULT_SCROLL_STATE, () => true, {
              tabContext: { workerId: '', workingDir: '' },
            })
            // The most recently used tab with a Worker answers for both.
            metadata.patch('agent-a', { workingDir: '/srv/app' })
            ops.requestBrowserOpen()
            await settle()
            const [workerId, req] = mockRegisterTabPayload.mock.calls[0] ?? []
            expect(workerId).toBe('w-1')
            expect(req).toMatchObject({
              payload: {
                workingDir: '/srv/app',
                kind: { case: 'browser' },
              },
            })
          }
          finally {
            dispose()
          }
        })
      })

      it.each([
        {
          onlineWorkerIds: ['w-1'],
          choice: 'one Worker',
        },
        {
          onlineWorkerIds: ['w-1', 'w-2'],
          choice: 'two Workers',
        },
      ])('opens the first browser with $choice online', async ({ onlineWorkerIds }) => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup(DEFAULT_SCROLL_STATE, () => true, {
              tabContext: { workerId: '', workingDir: '' },
              emptyWorkspace: true,
              onlineWorkerIds,
            })
            ops.requestBrowserOpen()
            await settle()
            expect(mockShowWarnToast).not.toHaveBeenCalled()
            if (onlineWorkerIds.length === 1) {
              expect(mockRegisterTabPayload).toHaveBeenCalledOnce()
              const [workerId, request] = mockRegisterTabPayload.mock.calls[0]!
              expect(workerId).toBe('w-1')
              expect(request).toMatchObject({
                payload: {
                  workingDir: '',
                  kind: {
                    case: 'browser',
                    value: { url: 'about:blank' },
                  },
                },
              })
            }
            else {
              expect(mockRegisterTabPayload).not.toHaveBeenCalled()
              expect(ops.newBrowserTabDialog.value()).toMatchObject({ hostWorkerId: 'w-1', workingDir: '' })
            }
          }
          finally {
            dispose()
          }
        })
      })

      it('warns and registers nothing when no Worker is known at all', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup(DEFAULT_SCROLL_STATE, () => true, {
              tabContext: { workerId: '', workingDir: '' },
              emptyWorkspace: true,
              onlineWorkerIds: [],
            })
            ops.requestBrowserOpen()
            await settle()
            expect(mockRegisterTabPayload).not.toHaveBeenCalled()
            expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith(expect.stringContaining('no Worker'))
            expect(ops.newBrowserTabDialog.value()).toBeNull()
          }
          finally {
            dispose()
          }
        })
      })

      // With a choice of Workers, the dialog asks where the browser runs and
      // starts from the target.
      it('opens the New browser tab dialog when more than one Worker is online', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops, listBrowserProfiles } = setup(DEFAULT_SCROLL_STATE, () => true, {
              onlineWorkerIds: ['w-1', 'w-2'],
            })
            ops.requestBrowserOpen({ workerId: 'w-2', workingDir: '/srv/repo' })
            await settle()
            expect(mockRegisterTabPayload).not.toHaveBeenCalled()
            expect(ops.newBrowserTabDialog.value()).toMatchObject({ hostWorkerId: 'w-2', workingDir: '/srv/repo' })
            // The dialog lists the profiles of the host that the user picks.
            expect(listBrowserProfiles).not.toHaveBeenCalled()
          }
          finally {
            dispose()
          }
        })
      })

      // A profile is a choice too: the dialog asks whether the tab runs in it.
      it('opens the New browser tab dialog when the one Worker has a profile', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup(DEFAULT_SCROLL_STATE, () => true, {
              browserProfiles: ['work'],
            })
            ops.requestBrowserOpen()
            await settle()
            expect(mockRegisterTabPayload).not.toHaveBeenCalled()
            expect(ops.newBrowserTabDialog.value()).toMatchObject({ hostWorkerId: 'w-1', workingDir: '/tmp' })
          }
          finally {
            dispose()
          }
        })
      })

      // The tab then states the Worker's answer, as an open with no dialog does.
      it('opens a fresh tab when the Worker cannot list its profiles', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup(DEFAULT_SCROLL_STATE, () => true, {
              browserProfiles: new Error('browsers are disabled on this Worker'),
            })
            ops.requestBrowserOpen()
            await settle()
            expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)
            const [workerId, req] = mockRegisterTabPayload.mock.calls[0] ?? []
            expect(workerId).toBe('w-1')
            expect(req).toMatchObject({
              payload: {
                kind: {
                  case: 'browser',
                  value: { url: 'about:blank', profile: '', networkWorkerId: '' },
                },
              },
            })
            expect(ops.newBrowserTabDialog.value()).toBeNull()
            // The failure of the listing is the tab's to state, not a toast.
            expect(mockShowWarnToast).not.toHaveBeenCalled()
          }
          finally {
            dispose()
          }
        })
      })

      // The profiles that decide the dialog are the target Worker's, not the
      // current tab's.
      it('asks the target Worker for its profiles', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops, listBrowserProfiles } = setup(DEFAULT_SCROLL_STATE, () => true, {
              browserProfiles: ['work'],
            })
            ops.requestBrowserOpen({ workerId: 'w-2', workingDir: '/srv/repo' })
            await settle()
            expect(listBrowserProfiles).toHaveBeenCalledExactlyOnceWith('w-2')
            expect(ops.newBrowserTabDialog.value()).toMatchObject({ hostWorkerId: 'w-2', workingDir: '/srv/repo' })
          }
          finally {
            dispose()
          }
        })
      })

      // A target that states a Worker and no directory opens at no directory.
      // The current tab's directory is not borrowed, because it may be a path
      // on another machine.
      it('opens at no working directory when the target states a Worker alone', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            ops.requestBrowserOpen({ workerId: 'w-2' })
            await settle()
            const [workerId, req] = mockRegisterTabPayload.mock.calls[0] ?? []
            expect(workerId).toBe('w-2')
            expect(req).toMatchObject({
              payload: {
                workingDir: '',
                kind: { case: 'browser' },
              },
            })
          }
          finally {
            dispose()
          }
        })
      })

      // Before the hub reports any Worker online, there is no choice to ask
      // about: the tab opens where the context says, and states the Worker's
      // answer itself.
      it('opens a tab at once when no Worker is reported online yet', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup(DEFAULT_SCROLL_STATE, () => true, {
              onlineWorkerIds: [],
            })
            ops.requestBrowserOpen()
            await settle()
            expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)
            expect(mockRegisterTabPayload.mock.calls[0]?.[0]).toBe('w-1')
            expect(ops.newBrowserTabDialog.value()).toBeNull()
          }
          finally {
            dispose()
          }
        })
      })

      // An offline Worker is no choice: the hub reports one Worker online.
      it('opens a tab at once when one Worker is online', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup(DEFAULT_SCROLL_STATE, () => true, {
              onlineWorkerIds: ['w-1'],
            })
            ops.requestBrowserOpen()
            await settle()
            expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)
            expect(ops.newBrowserTabDialog.value()).toBeNull()
          }
          finally {
            dispose()
          }
        })
      })
    })

    describe('openBrowserFromDialog', () => {
      it('keeps the target\'s working directory on the target\'s Worker', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup(DEFAULT_SCROLL_STATE, () => true, {
              onlineWorkerIds: ['w-1', 'w-2'],
            })
            ops.requestBrowserOpen({ workerId: 'w-1', workingDir: '/srv/repo' })
            ops.openBrowserFromDialog(
              ops.newBrowserTabDialog.value()!,
              {
                hostWorkerId: 'w-1',
                networkWorkerId: 'w-2',
                url: 'http://localhost:5173',
                profile: 'work',
              },
            )
            await settle()
            const [workerId, req] = mockRegisterTabPayload.mock.calls[0] ?? []
            expect(workerId).toBe('w-1')
            expect(req).toMatchObject({
              payload: {
                workingDir: '/srv/repo',
                kind: {
                  case: 'browser',
                  value: { url: 'http://localhost:5173', networkWorkerId: 'w-2', profile: 'work' },
                },
              },
            })
          }
          finally {
            dispose()
          }
        })
      })

      // The target's directory is a path on its own machine, and means
      // nothing on another Worker.
      it('drops the target\'s working directory on another Worker', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup(DEFAULT_SCROLL_STATE, () => true, {
              onlineWorkerIds: ['w-1', 'w-2'],
            })
            ops.requestBrowserOpen({ workerId: 'w-1', workingDir: '/srv/repo' })
            ops.openBrowserFromDialog(
              ops.newBrowserTabDialog.value()!,
              {
                hostWorkerId: 'w-2',
                networkWorkerId: '',
                url: '',
                profile: '',
              },
            )
            await settle()
            const [workerId, req] = mockRegisterTabPayload.mock.calls[0] ?? []
            expect(workerId).toBe('w-2')
            expect(req).toMatchObject({
              payload: {
                workingDir: '',
                kind: {
                  case: 'browser',
                  value: { url: 'about:blank' },
                },
              },
            })
          }
          finally {
            dispose()
          }
        })
      })
    })

    describe('handleBrowserOpen', () => {
      it('opens the URL that it is given on the host Worker', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            ops.handleBrowserOpen({ hostWorkerId: 'w-2', workingDir: '', url: 'http://localhost:5173/' })
            await settle()
            const [workerId, req] = mockRegisterTabPayload.mock.calls[0] ?? []
            expect(workerId).toBe('w-2')
            expect(req).toMatchObject({
              payload: {
                workingDir: '',
                kind: {
                  case: 'browser',
                  value: { url: 'http://localhost:5173/', networkWorkerId: '' },
                },
              },
            })
          }
          finally {
            dispose()
          }
        })
      })

      it('states the network Worker of a routed tab', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            ops.handleBrowserOpen({ hostWorkerId: 'w-1', workingDir: '/tmp', networkWorkerId: 'w-2' })
            await settle()
            const [workerId, req] = mockRegisterTabPayload.mock.calls[0] ?? []
            expect(workerId).toBe('w-1')
            expect(req).toMatchObject({
              payload: {
                kind: {
                  case: 'browser',
                  value: { url: 'about:blank', networkWorkerId: 'w-2' },
                },
              },
            })
          }
          finally {
            dispose()
          }
        })
      })

      // The Worker refuses its own id as the network Worker, so the host's own
      // network states no route.
      it('states no route when the network Worker is the host', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            ops.handleBrowserOpen({ hostWorkerId: 'w-1', workingDir: '/tmp', networkWorkerId: 'w-1' })
            await settle()
            const [, req] = mockRegisterTabPayload.mock.calls[0] ?? []
            expect(req).toMatchObject({
              payload: {
                kind: {
                  case: 'browser',
                  value: { networkWorkerId: '' },
                },
              },
            })
          }
          finally {
            dispose()
          }
        })
      })

      it('states the profile that the tab runs in', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            ops.handleBrowserOpen({ hostWorkerId: 'w-1', workingDir: '/tmp', profile: 'work' })
            await settle()
            const [, req] = mockRegisterTabPayload.mock.calls[0] ?? []
            expect(req).toMatchObject({
              payload: {
                kind: {
                  case: 'browser',
                  value: { profile: 'work', networkWorkerId: '' },
                },
              },
            })
          }
          finally {
            dispose()
          }
        })
      })

      // Two opens that differ only in their network are two tabs, not one
      // pending attempt.
      it('keeps two opens apart that differ in their network Worker', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            const pending = deferred<object>()
            mockRegisterTabPayload.mockImplementationOnce(() => pending.promise)
            ops.handleBrowserOpen({ hostWorkerId: 'w-1', workingDir: '/tmp' })
            ops.handleBrowserOpen({ hostWorkerId: 'w-1', workingDir: '/tmp', networkWorkerId: 'w-2' })
            await flush()
            expect(mockRegisterTabPayload).toHaveBeenCalledTimes(2)
            pending.resolve({})
            await settle()
          }
          finally {
            dispose()
          }
        })
      })

      it('keeps two opens apart that differ in their profile', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            const pending = deferred<object>()
            mockRegisterTabPayload.mockImplementationOnce(() => pending.promise)
            ops.handleBrowserOpen({ hostWorkerId: 'w-1', workingDir: '/tmp' })
            ops.handleBrowserOpen({ hostWorkerId: 'w-1', workingDir: '/tmp', profile: 'work' })
            await flush()
            expect(mockRegisterTabPayload).toHaveBeenCalledTimes(2)
            pending.resolve({})
            await settle()
          }
          finally {
            dispose()
          }
        })
      })

      // A refused open names the kind of tab that failed, and leaves the next
      // click free to try again.
      it('warns that the browser tab did not open, and lets the next click try again', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops, view } = setup()
            const refusal = new Error('browsers are disabled on this Worker')
            mockRegisterTabPayload.mockRejectedValueOnce(refusal)
            ops.handleBrowserOpen({ hostWorkerId: 'w-1', workingDir: '/tmp' })
            await settle()
            expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot open a browser tab', expect.anything())
            expect(view.all().some(t => t.type === TabType.BROWSER)).toBe(false)

            ops.handleBrowserOpen({ hostWorkerId: 'w-1', workingDir: '/tmp' })
            await settle()
            expect(mockRegisterTabPayload).toHaveBeenCalledTimes(2)
            expect(view.all().filter(t => t.type === TabType.BROWSER)).toHaveLength(1)
          }
          finally {
            dispose()
          }
        })
      })

      it('warns and registers nothing without a host Worker', async () => {
        await createRoot(async (dispose) => {
          try {
            const { ops } = setup()
            ops.handleBrowserOpen({ hostWorkerId: '', workingDir: '' })
            await settle()
            expect(mockRegisterTabPayload).not.toHaveBeenCalled()
            expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith(expect.stringContaining('no Worker was chosen'))
          }
          finally {
            dispose()
          }
        })
      })
    })

    it('makes handleFileOpen call RegisterTabPayload with the local path and the originating tab\'s working dir', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops } = setup()
          ops.handleFileOpen('/tmp/nested/myfile.go')
          // Allow the fire-and-forget E2EE call to dispatch.
          await Promise.resolve()
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)
          const [workerId, req] = mockRegisterTabPayload.mock.calls[0] ?? []
          expect(workerId).toBe('w-1')
          // The working dir is the CONTEXT's, not the file's own directory:
          // it is what the worker answers this tab's branch-context questions
          // from (last-tab close, sibling scan, push), so it has to name the
          // repo the user is working in rather than wherever the file sits.
          expect(req).toMatchObject({
            payload: {
              workingDir: '/tmp',
              kind: {
                case: 'file',
                value: { filePath: '/tmp/nested/myfile.go' },
              },
            },
          })
        }
        finally {
          dispose()
        }
      })
    })

    it('registers a message reference, never the pixels, through handleImageOpen', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops } = setup()
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 1,
            title: 'Read',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await Promise.resolve()
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)
          const [workerId, req] = mockRegisterTabPayload.mock.calls[0] ?? []
          expect(workerId).toBe('w-1')
          expect(req).toMatchObject({
            payload: {
              workingDir: '/tmp',
              kind: {
                case: 'image',
                value: {
                  agentId: 'agent-a',
                  seq: 42n,
                  imageIndex: 1,
                  title: 'Read',
                },
              },
            },
          })
          // The whole point of the reference: a screenshot must not reach the
          // tab layer, which the hub sees the identity half of.
          expect(JSON.stringify(req, (_k, v) => typeof v === 'bigint'
            ? String(v)
            : v))
            .not
            .toContain('base64')
        }
        finally {
          dispose()
        }
      })
    })

    it('makes handleImageOpen focus the existing tab instead of opening a second one', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 1,
            title: 'Read',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await flush()
          const opened = view.forWorkspace('ws-test').filter(t => t.type === TabType.IMAGE)
          expect(opened).toHaveLength(1)

          mockRegisterTabPayload.mockClear()
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 1,
            title: 'Read',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await flush()
          expect(view.forWorkspace('ws-test').filter(t => t.type === TabType.IMAGE)).toHaveLength(1)
          expect(mockRegisterTabPayload).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    it('makes handleImageOpen open a separate tab for a different image of the same message', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 0,
            title: 'Read',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 1,
            title: 'Read',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await flush()
          expect(view.forWorkspace('ws-test').filter(t => t.type === TabType.IMAGE)).toHaveLength(2)
        }
        finally {
          dispose()
        }
      })
    })

    it('renders no image tab without canonical publication after an uncertain reply', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          mockRegisterTabPayload.mockRejectedValueOnce(new Error('channel closed'))
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 0,
            title: 'Read',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await flush()
          // Publication remains unresolved after this transport failure.
          // Canonical events determine membership in the tab view.
          expect(view.forWorkspace('ws-test').filter(t => t.type === TabType.IMAGE)).toHaveLength(0)
        }
        finally {
          dispose()
        }
      })
    })

    // The routing rule the whole click path rests on. The transcript's copy of
    // an image the agent read from disk is a downsample it sent to its model, so
    // a named path has to reach the FILE viewer instead -- same picture, full
    // resolution, straight off the Worker.
    it('makes handleChatImageOpen open the FILE itself when the provider gives a path', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 0,
            filePath: '/repo/shot.png',
            title: 'Read',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await flush()

          const tabs = view.forWorkspace('ws-test')
          expect(tabs.filter(t => t.type === TabType.IMAGE)).toHaveLength(0)
          const files = tabs.filter(t => t.type === TabType.FILE)
          expect(files).toHaveLength(1)
          expect(files[0]).toMatchObject({ filePath: '/repo/shot.png' })
          // A FILE payload, so a peer resolves it as a path and not as a
          // message reference it would have to fetch an agent message for.
          expect(mockRegisterTabPayload).toHaveBeenCalledTimes(1)
          const [, req] = mockRegisterTabPayload.mock.calls[0] as [string, Record<string, unknown>]
          expect(req).toMatchObject({
            payload: {
              kind: { case: 'file' },
            },
          })
        }
        finally {
          dispose()
        }
      })
    })

    it('makes handleChatImageOpen open an IMAGE tab when the image exists only in the transcript', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          // No filePath: an MCP screenshot, or a Bash whose stdout was a data
          // URI. Nothing on disk to open, so the reference is the only route.
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 3,
            title: 'screenshot',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await flush()

          const tabs = view.forWorkspace('ws-test')
          expect(tabs.filter(t => t.type === TabType.FILE)).toHaveLength(0)
          const images = tabs.filter(t => t.type === TabType.IMAGE)
          expect(images).toHaveLength(1)
          // `index` becomes `imageIndex`, which is what the viewer resolves by.
          expect(images[0]).toMatchObject({ imageAgentId: 'agent-a', imageSeq: 42n, imageIndex: 3 })
        }
        finally {
          dispose()
        }
      })
    })

    // `''` is "no path", not a path. An extractor that fills `filePath` from a
    // field the wire left blank produces one, and routing it to the FILE branch
    // would open a viewer on the empty path -- which the worker refuses, so the
    // user would get a broken tab instead of the picture they clicked.
    it('makes handleChatImageOpen treat an empty path as no path', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          ops.handleChatImageOpen({
            agentId: 'agent-a',
            seq: 42n,
            index: 0,
            filePath: '',
            title: 'shot',
            workerId: 'w-1',
            workingDir: '/tmp',
          })
          await flush()

          const tabs = view.forWorkspace('ws-test')
          expect(tabs.filter(t => t.type === TabType.FILE)).toHaveLength(0)
          expect(tabs.filter(t => t.type === TabType.IMAGE)).toHaveLength(1)
        }
        finally {
          dispose()
        }
      })
    })

    // The click site names the Worker, and the focused tile does not get a
    // vote. A tile is focused by a click that BUBBLES from this very button, so
    // on the first click into an unfocused split the focused tile is still the
    // other one -- and registering the payload there writes it on a Worker that
    // has no such agent, leaving a tab that can never resolve.
    it('makes handleChatImageOpen register the image on the agent\'s worker, not the focused tile\'s', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          ops.handleChatImageOpen({
            agentId: 'agent-b',
            seq: 7n,
            index: 1,
            title: 'screenshot',
            workerId: 'w-2',
            workingDir: '/other',
          })
          await flush()

          const images = view.forWorkspace('ws-test').filter(t => t.type === TabType.IMAGE)
          expect(images).toHaveLength(1)
          expect(images[0]).toMatchObject({ workerId: 'w-2', workingDir: '/other' })
          const [workerId] = mockRegisterTabPayload.mock.calls[0] as [string, Record<string, unknown>]
          expect(workerId).toBe('w-2')
        }
        finally {
          dispose()
        }
      })
    })

    // Same rule on the FILE branch: the path the agent named lives on the
    // agent's machine, so opening it against the focused tile's Worker asks the
    // wrong host for a file it does not have.
    it('makes handleChatImageOpen open a provider-given path on the agent\'s worker', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          ops.handleChatImageOpen({
            agentId: 'agent-b',
            seq: 7n,
            index: 0,
            filePath: '/other/shot.png',
            title: 'Read',
            workerId: 'w-2',
            workingDir: '/other',
          })
          await flush()

          const files = view.forWorkspace('ws-test').filter(t => t.type === TabType.FILE)
          expect(files).toHaveLength(1)
          expect(files[0]).toMatchObject({ filePath: '/other/shot.png', workerId: 'w-2' })
          const [workerId] = mockRegisterTabPayload.mock.calls[0] as [string, Record<string, unknown>]
          expect(workerId).toBe('w-2')
        }
        finally {
          dispose()
        }
      })
    })

    it('makes handleFileOpen seed the new tab with the originating tab\'s git group', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view, metadata } = setup()
          // The active agent knows its repo. Stamp the fields the sidebar
          // groups on; without the seed the file tab renders ungrouped until
          // the next git-status refresh reaches it.
          metadata.patch('agent-a', {
            workingDir: '/tmp',
            gitToplevel: '/tmp',
          })
          ops.handleFileOpen('/tmp/myfile.go')
          await flush()
          const opened = view.forWorkspace('ws-test').find(t => t.type === TabType.FILE)
          expect(opened).toMatchObject({
            gitToplevel: '/tmp',
            workingDir: '/tmp',
          })
        }
        finally {
          dispose()
        }
      })
    })

    // A refused placement added no tab, so the worker must not persist a
    // file-tab path for the id either: the row (and its broadcast to peers)
    // would name a tab no tree holds, and only the hourly reconciler sweep
    // would remove it.
    it('makes handleFileOpen register no path and warn when placement refuses', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup(DEFAULT_SCROLL_STATE, () => true, { unbootstrapped: true })

          ops.handleFileOpen('/tmp/orphan.go')
          await Promise.resolve()

          // The seeded agent tabs are outside this workspace's tree; the
          // claim is that no FILE tab joined them.
          expect(view.all().some(t => t.type === TabType.FILE), 'nothing was placed').toBe(false)
          expect(mockRegisterTabPayload, 'no phantom row for an unplaced tab id').not.toHaveBeenCalled()
          expect(mockShowWarnToast).toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    // Opening a file from a git filter tab starts it in the diff that tab shows.
    // The mode is what puts the diff-mode toolbar on screen at all, so losing it
    // silently downgrades the open to a plain read of the working copy.
    it('opens a file from a git filter tab in the diff view that tab names', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, view } = setup()
          ops.handleFileOpen('/tmp/staged.go', 'staged')
          await flush()
          const opened = view.forWorkspace('ws-test').find(t => t.type === TabType.FILE)
          expect(opened).toMatchObject({
            fileViewMode: 'unified-diff',
            fileDiffBase: 'head-vs-staged',
            fileOpenSource: 'staged',
          })
        }
        finally {
          dispose()
        }
      })
    })

    it('inspects then calls CloseTab with KEEP when handleTabClose runs on a FILE tab', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addFile } = setup()
          addFile('file-1', '/tmp/myfile.go')
          const tab = view.getById(TabType.FILE, 'file-1')!
          // Worker reports the FILE close has siblings (or is not in a
          // worktree), so shouldPrompt=false and we commit straight to
          // KEEP — same shape as the AGENT / TERMINAL no-prompt path.
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

          const ok = await ops.handleTabClose(tab)
          expect(ok).toBe(true)
          await Promise.resolve()
          expect(mockInspectLastTabClose).toHaveBeenCalledTimes(1)
          expect(mockCloseTab).toHaveBeenCalledTimes(1)
          const [workerId, req] = mockCloseTab.mock.calls[0] ?? []
          expect(workerId).toBe('w-1')
          expect((req as { tab: { tabType: TabType, tabId: string } }).tab).toEqual({ tabType: TabType.FILE, tabId: 'file-1' })
          expect((req as { worktreeAction: WorktreeAction }).worktreeAction).toBe(WorktreeAction.KEEP)
        }
        finally {
          dispose()
        }
      })
    })

    const RUNNING_PROCESS: TabBusyReason = {
      kind: 'terminal-processes',
      // Through the generated schema: a conditional type over this union does
      // not distribute, so the cast it replaces resolved to `never` and checked
      // the fixture against nothing.
      processes: [
        create(TerminalProcessSchema, { pid: 51234, name: 'node' }),
      ],
      totalCount: 1,
    }

    it('asks before closing a tab that is running work, and cancel leaves it open', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addTerminal, handleTerminalClose } = setup(undefined, undefined, { busyReason: RUNNING_PROCESS })
          addTerminal('term-busy')
          const tab = view.getById(TabType.TERMINAL, 'term-busy')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

          const closePromise = ops.handleTabClose(tab)
          await flush()
          const dlg = ops.busyTabConfirmDialog.value()
          expect(dlg).not.toBeNull()
          expect(dlg!.reason).toEqual(RUNNING_PROCESS)
          dlg!.resolve(false)

          expect(await closePromise).toBe(false)
          await flush()
          expect(view.all().some(t => t.id === 'term-busy')).toBe(true)
          expect(handleTerminalClose).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    it('closes the tab when the user confirms', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addTerminal, handleTerminalClose } = setup(undefined, undefined, { busyReason: RUNNING_PROCESS })
          addTerminal('term-confirm')
          const tab = view.getById(TabType.TERMINAL, 'term-confirm')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

          const closePromise = ops.handleTabClose(tab)
          await flush()
          ops.busyTabConfirmDialog.value()!.resolve(true)

          expect(await closePromise).toBe(true)
          // The commit phase is deferred to a microtask, so the teardown lands
          // after handleTabClose resolves.
          await flush()
          expect(handleTerminalClose).toHaveBeenCalledWith('term-confirm', WorktreeAction.KEEP)
        }
        finally {
          dispose()
        }
      })
    })

    it('closes an idle tab with no prompt at all', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addTerminal } = setup()
          addTerminal('term-idle')
          const tab = view.getById(TabType.TERMINAL, 'term-idle')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

          expect(await ops.handleTabClose(tab)).toBe(true)
          expect(ops.busyTabConfirmDialog.value()).toBeNull()
        }
        finally {
          dispose()
        }
      })
    })

    it('raises only the worktree prompt when the busy tab is also the last one', async () => {
      await createRoot(async (dispose) => {
        try {
          const { ops, addTerminal, view } = setup(undefined, undefined, { busyReason: RUNNING_PROCESS })
          addTerminal('term-last-busy')
          const tab = view.getById(TabType.TERMINAL, 'term-last-busy')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true })

          const closePromise = ops.handleTabClose(tab)
          await flush()
          // The two prompts are mutually exclusive and the worktree one wins,
          // because one click must not answer two dialogs.
          expect(ops.busyTabConfirmDialog.value()).toBeNull()
          expect(ops.lastTabConfirmDialog.value()).not.toBeNull()
          // It wins by ABSORBING the busy fact, not by dropping it. That dialog
          // offers "Delete worktree", and the user picking it is the one who
          // most needs to hear that a process is still writing into that
          // directory -- BranchStatusInfo only counts the tab.
          expect(ops.lastTabConfirmDialog.value()!.busyReason).toEqual(RUNNING_PROCESS)
          ops.lastTabConfirmDialog.value()!.resolve('cancel')
          expect(await closePromise).toBe(false)
        }
        finally {
          dispose()
        }
      })
    })

    it('skips the busy prompt when the caller already asked', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addTerminal } = setup(undefined, undefined, { busyReason: RUNNING_PROCESS })
          addTerminal('term-bulk')
          const tab = view.getById(TabType.TERMINAL, 'term-bulk')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

          // The bulk close listed every busy tab up front and the user answered
          // for all of them; asking again per tab would ask the same question
          // twice.
          expect(await ops.handleTabClose(tab, { skipBusyConfirm: true })).toBe(true)
          expect(ops.busyTabConfirmDialog.value()).toBeNull()
        }
        finally {
          dispose()
        }
      })
    })

    it('opens the last-tab dialog when handleTabClose runs on a FILE tab and shouldPrompt=true', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addFile } = setup()
          addFile('file-last', '/tmp/myfile.go')
          const tab = view.getById(TabType.FILE, 'file-last')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true })

          // Cancel the dialog. The FILE tab must remain and no worker
          // revoke must fire — regression guard for the original bug
          // where FILE closes skipped the inspect+confirm entirely and
          // there was nothing to cancel.
          const closePromise = ops.handleTabClose(tab)
          await flush()
          const dlg = ops.lastTabConfirmDialog.value()
          expect(dlg).not.toBeNull()
          dlg!.resolve('cancel')
          const ok = await closePromise
          expect(ok).toBe(false)
          expect(view.all().some(t => t.id === 'file-last')).toBe(true)
          expect(mockCloseTab).not.toHaveBeenCalled()
        }
        finally {
          dispose()
        }
      })
    })

    it('forwards WorktreeAction.KEEP to CloseTab when handleTabClose gets close-anyway for a FILE tab', async () => {
      // Counterpart to the schedule-delete test below: the user chose
      // to close the last FILE tab but keep the worktree on disk.
      // CloseTab must still fire (the row + worktree link
      // need to come down) with KEEP so the worker side leaves the
      // worktree alone — same shape as the AGENT/TERMINAL close-anyway
      // path.
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addFile } = setup()
          addFile('file-keep', '/tmp/myfile.go')
          const tab = view.getById(TabType.FILE, 'file-keep')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true })

          const closePromise = ops.handleTabClose(tab)
          await flush()
          ops.lastTabConfirmDialog.value()!.resolve('close-anyway')
          const ok = await closePromise
          expect(ok).toBe(true)
          await Promise.resolve()
          expect(mockCloseTab).toHaveBeenCalledTimes(1)
          const [, req] = mockCloseTab.mock.calls[0] ?? []
          expect((req as { worktreeAction: WorktreeAction }).worktreeAction).toBe(WorktreeAction.KEEP)
          expect(mockShowInfoToast).not.toHaveBeenCalledWith('Worktree will be removed')
        }
        finally {
          dispose()
        }
      })
    })

    it('forwards WorktreeAction.REMOVE to CloseTab when handleTabClose gets schedule-delete for a FILE tab', async () => {
      await createRoot(async (dispose) => {
        try {
          const { view, ops, addFile } = setup()
          addFile('file-delete', '/tmp/myfile.go')
          const tab = view.getById(TabType.FILE, 'file-delete')!
          mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true })
          mockCloseTab.mockResolvedValueOnce({ worktreeRemoval: WorktreeRemovalOutcome.REMOVED })

          const closePromise = ops.handleTabClose(tab)
          await flush()
          ops.lastTabConfirmDialog.value()!.resolve('schedule-delete')
          const ok = await closePromise
          expect(ok).toBe(true)
          await Promise.resolve()
          expect(mockCloseTab).toHaveBeenCalledTimes(1)
          const [, req] = mockCloseTab.mock.calls[0] ?? []
          expect((req as { worktreeAction: WorktreeAction }).worktreeAction).toBe(WorktreeAction.REMOVE)
          // The report is the worker's verdict, not an optimistic promise at
          // click time: the toast follows the REMOVED outcome the close
          // response carries.
          await settle()
          expect(mockShowInfoToast).toHaveBeenCalledWith('Worktree removed')
          expect(mockShowInfoToast).not.toHaveBeenCalledWith('Worktree will be removed')
        }
        finally {
          dispose()
        }
      })
    })

    it('renders no file tab without canonical publication after a registration transport failure', async () => {
      await createRoot(async (dispose) => {
        try {
          mockRegisterTabPayload.mockImplementationOnce(() => Promise.reject(new Error('e2ee failure')))
          const { view, ops } = setup()
          ops.handleFileOpen('/tmp/myfile.go')
          expect(view.all().some(t => t.type === TabType.FILE)).toBe(false)
          await settle()
          expect(view.all().some(t => t.type === TabType.FILE)).toBe(false)
        }
        finally {
          dispose()
        }
      })
    })
  })

  it('marks a tab as closing during decide phase, then clears once inspect resolves', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup()
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        const key = `${TabType.AGENT}:agent-a`

        let resolveInspect!: (value: { shouldPrompt: boolean }) => void
        mockInspectLastTabClose.mockImplementationOnce(() => new Promise((resolve) => {
          resolveInspect = resolve as typeof resolveInspect
        }))

        const closePromise = ops.handleTabClose(tab)
        expect(ops.closingTabKeys().has(key)).toBe(true)
        expect(handleAgentClose).not.toHaveBeenCalled()

        resolveInspect({ shouldPrompt: false })
        await closePromise

        // Decide phase done: spinner cleared, commit phase already ran.
        expect(ops.closingTabKeys().has(key)).toBe(false)
        expect(handleAgentClose).toHaveBeenCalledTimes(1)
      }
      finally {
        dispose()
      }
    })
  })

  it('closes a nested tab with keep when Git confirmation is absent', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup()
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false, target: LastTabCloseTarget.NONE })

        await ops.handleTabClose(tab)

        expect(ops.lastTabConfirmDialog.value()).toBeNull()
        expect(handleAgentClose).toHaveBeenCalledWith('agent-a', WorktreeAction.KEEP)
      }
      finally {
        dispose()
      }
    })
  })

  it('dialog cancel path: tab stays, handler not invoked, spinner cleared', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose, handleTerminalClose } = setup()
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        const key = `${TabType.AGENT}:agent-a`
        mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true })

        // Simulate the dialog resolving cancel as soon as it's opened.
        const closePromise = ops.handleTabClose(tab)
        // Wait for the handler to open the dialog; the dialog handle's
        // value() holds the resolve fn.
        await flush()
        const dlg = ops.lastTabConfirmDialog.value()
        expect(dlg).not.toBeNull()
        dlg!.resolve('cancel')
        await closePromise

        expect(view.all().some(t => t.id === 'agent-a')).toBe(true)
        expect(handleAgentClose).not.toHaveBeenCalled()
        expect(handleTerminalClose).not.toHaveBeenCalled()
        expect(ops.closingTabKeys().has(key)).toBe(false)
      }
      finally {
        dispose()
      }
    })
  })

  it('dialog close-anyway path: commit runs with KEEP', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup()
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true })

        const closePromise = ops.handleTabClose(tab)
        await flush()
        ops.lastTabConfirmDialog.value()!.resolve('close-anyway')
        await closePromise

        expect(handleAgentClose).toHaveBeenCalledWith('agent-a', WorktreeAction.KEEP)
      }
      finally {
        dispose()
      }
    })
  })

  it('dialog schedule-delete path: commit runs with REMOVE', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup()
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true, target: LastTabCloseTarget.WORKTREE, worktreeId: 'wt-1' })
        handleAgentClose.mockResolvedValue({ worktreeRemoval: WorktreeRemovalOutcome.REMOVED })

        const closePromise = ops.handleTabClose(tab)
        await flush()
        expect(handleAgentClose).not.toHaveBeenCalled()
        ops.lastTabConfirmDialog.value()!.resolve('schedule-delete')
        await closePromise

        expect(handleAgentClose).toHaveBeenCalledWith('agent-a', WorktreeAction.REMOVE)
        // The single-tab close reports the worker's REAL outcome when it lands,
        // through the same mapper the Delete branch dialog uses. It no longer
        // promises a removal at click time -- which left STILL_REFERENCED and a
        // degrade-to-KEEP silently contradicting what the user was told.
        await settle()
        expect(mockShowInfoToast).toHaveBeenCalledWith('Worktree removed')
        expect(mockShowInfoToast).not.toHaveBeenCalledWith('Worktree will be removed')
      }
      finally {
        dispose()
      }
    })
  })

  it('inspect error: toast shown, handler not invoked, spinner cleared', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup()
        const agentTab = view.getById(TabType.AGENT, 'agent-a')!
        const err = new Error('boom')
        mockInspectLastTabClose.mockRejectedValueOnce(err)

        await ops.handleTabClose(agentTab)

        expect(ops.closingTabKeys().has(`${TabType.AGENT}:agent-a`)).toBe(false)
        expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to prepare tab close', err)
        expect(handleAgentClose).not.toHaveBeenCalled()
      }
      finally {
        dispose()
      }
    })
  })

  /**
   * The offline close. A registered-but-OFFLINE worker never reaches a connect
   * code here: the hub tears down the channels its stream was carrying, so the
   * inspect rejects with a transport `ChannelError`. Before `isWorkerUnreachable`
   * matched that shape the close was refused with "Failed to prepare tab close",
   * and a user whose laptop was asleep could not retire the tab at all.
   *
   * The transport shape alone is NOT enough -- see the two tests below. It
   * takes a positive offline reading from the worker list, which is what
   * `workerOnlineState` supplies here.
   */
  it('offline worker: tombstones the tab with KEEP instead of refusing the close', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup(DEFAULT_SCROLL_STATE, () => false)
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        mockInspectLastTabClose.mockRejectedValueOnce(
          new ChannelError('transport', 'channel closed by server'),
        )

        expect(await ops.handleTabClose(tab)).toBe(true)

        expect(mockShowWarnToast).not.toHaveBeenCalledWith('Failed to prepare tab close', expect.anything())
        expect(mockShowInfoToast).toHaveBeenCalledWith('Worker is unreachable; removing the tab without closing it.')
        // KEEP, not the dialog's choice: there is no worker to run
        // `git worktree remove`, so the removal cannot be honoured.
        // (`handleAgentClose` is the seam that emits the CRDT tombstone; it is
        // stubbed here, so the assertion is that the commit phase RAN at all.)
        expect(handleAgentClose).toHaveBeenCalledWith('agent-a', WorktreeAction.KEEP)
      }
      finally {
        dispose()
      }
    })
  })

  /**
   * The bug this pair guards. `source: 'transport'` covers far more than "the
   * worker is offline": our own hub WebSocket dropping, a WS-open timeout, an
   * E2EE rekey timeout, the session key passing its hard ceiling, and any
   * non-ChannelError thrown on the send path. The CRDT branch rides a different
   * transport, so it stays healthy and the tombstone would commit -- silently
   * retiring a tab whose worktree may hold uncommitted work, against a machine
   * that is up and answering. Refusing the close (the user can retry) is the
   * only safe answer when the worker is not positively known to be offline.
   */
  it('online worker: a transport failure refuses the close instead of retiring the tab', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup(DEFAULT_SCROLL_STATE, () => true)
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        mockInspectLastTabClose.mockRejectedValueOnce(
          new ChannelError('transport', 'session key past hard ceiling'),
        )

        expect(await ops.handleTabClose(tab)).toBe(false)

        expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to prepare tab close', expect.anything())
        expect(mockShowInfoToast).not.toHaveBeenCalledWith('Worker is unreachable; removing the tab without closing it.')
        expect(handleAgentClose).not.toHaveBeenCalled()
      }
      finally {
        dispose()
      }
    })
  })

  it('unknown liveness: a transport failure refuses the close (fails closed)', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup(DEFAULT_SCROLL_STATE, () => undefined)
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        mockInspectLastTabClose.mockRejectedValueOnce(
          new ChannelError('transport', 'channel closed by server'),
        )

        expect(await ops.handleTabClose(tab)).toBe(false)
        expect(handleAgentClose).not.toHaveBeenCalled()
      }
      finally {
        dispose()
      }
    })
  })

  it('degraded close: error_hint surfaces a warn toast but the close still proceeds', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup()
        const tab = view.getById(TabType.AGENT, 'agent-a')!
        // Worker let the close proceed without a prompt only because git
        // was unavailable — shouldPrompt is false but error_hint is set.
        // The close must still win (KEEP), and the user must be warned.
        mockInspectLastTabClose.mockResolvedValueOnce({
          shouldPrompt: false,
          errorHint: 'git state unavailable; closed without checking for uncommitted or unpushed changes',
        })

        await ops.handleTabClose(tab)

        expect(mockShowWarnToast).toHaveBeenCalledWith('git state unavailable; closed without checking for uncommitted or unpushed changes')
        expect(handleAgentClose).toHaveBeenCalledWith('agent-a', WorktreeAction.KEEP)
      }
      finally {
        dispose()
      }
    })
  })

  it('rapid double-close dedupes during decide phase', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, handleAgentClose } = setup()
        const tab = view.getById(TabType.AGENT, 'agent-a')!

        let resolveInspect!: (value: { shouldPrompt: boolean }) => void
        mockInspectLastTabClose.mockImplementationOnce(() => new Promise((resolve) => {
          resolveInspect = resolve as typeof resolveInspect
        }))

        const p1 = ops.handleTabClose(tab)
        const p2 = ops.handleTabClose(tab)

        // Only one inspect should have been dispatched.
        expect(mockInspectLastTabClose).toHaveBeenCalledTimes(1)

        resolveInspect({ shouldPrompt: false })
        await Promise.all([p1, p2])

        expect(handleAgentClose).toHaveBeenCalledTimes(1)
      }
      finally {
        dispose()
      }
    })
  })

  it('trims the previous agent when switching to another tab in the same tile', () => {
    createRoot((dispose) => {
      const { view, chatStore, ops, selection } = setup()
      const initial = Array.from({ length: MAX_BACKGROUND_CHAT_MESSAGES + 10 }, (_, i) =>
        makeUserMessage(`m${i + 1}`, BigInt(i + 1)))
      chatStore.setMessages('agent-a', initial)

      const nextTab = view.getById(TabType.AGENT, 'agent-b')!
      ops.handleTabSelect(nextTab)
      selection.setActiveById(nextTab.type, nextTab.id)

      const trimmed = chatStore.getMessages('agent-a')
      expect(trimmed).toHaveLength(MAX_BACKGROUND_CHAT_MESSAGES)
      expect(trimmed[0]?.seq).toBe(11n)
      expect(trimmed.at(-1)?.seq).toBe(60n)
      expect(chatStore.hasOlderMessages('agent-a')).toBe(true)
      dispose()
    })
  })

  it('clears a stale saved viewport when the outgoing tab has no restorable position', () => {
    createRoot((dispose) => {
      // The outgoing view is empty / all-hidden and scrolled away from the
      // bottom, so getScrollState() returns undefined.
      const { view, chatStore, ops, selection } = setup(() => undefined)
      // A prior visit left a saved anchor for agent-a.
      chatStore.viewportScroll.set('agent-a', {
        anchor: { id: 'old', offsetWithinRow: 40 },
        atBottom: false,
        hasMoreNewer: false,
      })
      expect(chatStore.viewportScroll.get('agent-a')).toBeDefined()

      const nextTab = view.getById(TabType.AGENT, 'agent-b')!
      ops.handleTabSelect(nextTab)
      selection.setActiveById(nextTab.type, nextTab.id)

      // The stale save is cleared rather than left to restore a wrong position.
      expect(chatStore.viewportScroll.get('agent-a')).toBeUndefined()
      dispose()
    })
  })

  it('saves the viewport when the outgoing tab has a restorable position', () => {
    createRoot((dispose) => {
      const saved = {
        anchor: { id: 'm5', offsetWithinRow: 12 },
        atBottom: false,
        hasMoreNewer: false,
      }
      const { view, chatStore, ops, selection } = setup(() => saved)

      const nextTab = view.getById(TabType.AGENT, 'agent-b')!
      ops.handleTabSelect(nextTab)
      selection.setActiveById(nextTab.type, nextTab.id)

      expect(chatStore.viewportScroll.get('agent-a')).toEqual(saved)
      dispose()
    })
  })

  it('does not trim when switching focus to a tab in a different tile', () => {
    createRoot((dispose) => {
      const { view, chatStore, ops, selection, layoutStore, tileId, addAgent } = setup()
      const initial = Array.from({ length: MAX_BACKGROUND_CHAT_MESSAGES + 10 }, (_, i) =>
        makeUserMessage(`m${i + 1}`, BigInt(i + 1)))
      chatStore.setMessages('agent-a', initial)

      // A real second leaf: a tab parked on a tile id that isn't in the
      // projected tree would never resolve into the view at all.
      const otherTile = layoutStore.splitTile(tileId, 'horizontal')!
      addAgent('agent-c', otherTile)
      const nextTab = view.getById(TabType.AGENT, 'agent-c')!
      ops.handleTabSelect(nextTab)
      selection.setActiveById(nextTab.type, nextTab.id)

      const messages = chatStore.getMessages('agent-a')
      expect(messages).toHaveLength(MAX_BACKGROUND_CHAT_MESSAGES + 10)
      expect(messages[0]?.seq).toBe(1n)
      expect(messages.at(-1)?.seq).toBe(60n)
      dispose()
    })
  })
})

/**
 * Closing an agent tab closes the subagent tabs under it.
 *
 * A child agent tab is a transcript its parent's provider feeds; it owns no
 * process of its own. With the parent gone nothing can add to it, and the
 * sidebar promotes it to a top-level row claiming a lineage the user can no
 * longer see -- so the subtree goes with the tab the user closed.
 */
describe('useTabOperations.handleTabClose subagent sweep', () => {
  afterEach(() => {
    mockInspectLastTabClose.mockReset()
    mockInspectLastTabClose.mockImplementation(() => Promise.resolve({ shouldPrompt: false } as unknown))
  })

  /** Ids handleAgentClose was called with, in call order. */
  const closedIds = (fn: ReturnType<typeof vi.fn>) => fn.mock.calls.map(c => c[0] as string)

  it('closes every descendant, deepest first, when a root agent closes', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, addAgent, handleAgentClose, retireAgentTabLocally } = setup()
        addAgent('child-1', 'tile-1', { parentAgentId: 'agent-a' })
        addAgent('child-2', 'tile-1', { parentAgentId: 'agent-a' })
        addAgent('grandchild', 'tile-1', { parentAgentId: 'child-1' })

        const ok = await ops.handleTabClose(view.getById(TabType.AGENT, 'agent-a')!)
        expect(ok).toBe(true)

        // The descendants leave the view here and now: their tombstones are
        // this function's own, not the mocked RPC's. `agent-a` is not checked
        // because `handleAgentClose` is the seam that emits its tombstone, and
        // it is a mock in these tests.
        for (const id of ['grandchild', 'child-1', 'child-2'])
          expect(view.getById(TabType.AGENT, id), `${id} is gone`).toBeUndefined()

        const ids = closedIds(retireAgentTabLocally)
        expect(new Set(ids)).toEqual(new Set(['grandchild', 'child-1', 'child-2']))
        // A tab goes before the one that placed it: each close prunes an
        // emptied floating window, and the parent going first would prune the
        // window its own children still sit in.
        expect(ids.indexOf('grandchild')).toBeLessThan(ids.indexOf('child-1'))
        // ...and the tab the user clicked is the LAST to go, so it is the one
        // that finds the tile empty.
        expect(closedIds(handleAgentClose)).toEqual(['agent-a'])
      }
      finally {
        dispose()
      }
    })
  })

  /**
   * A child close is UI-only on the worker, and the ONE RPC the clicked tab
   * fires already stamps `closed_at` over the whole subtree -- so a call per
   * child would spend a round trip each to do nothing, and each response would
   * re-report a subtree the parent's answer already covered.
   */
  it('retires each subagent locally, with no RPC and no inspection of its own', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, addAgent, handleAgentClose, retireAgentTabLocally } = setup()
        addAgent('child-1', 'tile-1', { parentAgentId: 'agent-a' })

        await ops.handleTabClose(view.getById(TabType.AGENT, 'agent-a')!)

        expect(mockInspectLastTabClose).toHaveBeenCalledTimes(1)
        expect(retireAgentTabLocally).toHaveBeenCalledWith('child-1')
        expect(
          handleAgentClose.mock.calls.map(c => c[0]),
          'only the clicked tab reaches the worker',
        ).toEqual(['agent-a'])
      }
      finally {
        dispose()
      }
    })
  })

  // The sweep runs in the COMMIT phase. A cancelled prompt leaves the whole
  // subtree open -- closing the children of a tab that survives would be the
  // worst possible outcome of saying "cancel".
  it('leaves the subtree open when the user cancels the close', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, addAgent, handleAgentClose } = setup()
        addAgent('child-1', 'tile-1', { parentAgentId: 'agent-a' })
        mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: true })

        const closePromise = ops.handleTabClose(view.getById(TabType.AGENT, 'agent-a')!)
        await flush()
        ops.lastTabConfirmDialog.value()!.resolve('cancel')

        expect(await closePromise).toBe(false)
        expect(handleAgentClose).not.toHaveBeenCalled()
        expect(view.getById(TabType.AGENT, 'child-1')).toBeDefined()
      }
      finally {
        dispose()
      }
    })
  })

  it('closes a subagent tab\'s own subagents when the subagent tab closes', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, addAgent, handleAgentClose, retireAgentTabLocally } = setup()
        addAgent('child-1', 'tile-1', { parentAgentId: 'agent-a' })
        addAgent('grandchild', 'tile-1', { parentAgentId: 'child-1' })

        const ok = await ops.handleTabClose(view.getById(TabType.AGENT, 'child-1')!)
        expect(ok).toBe(true)

        // A child close is UI-only, so it skips the inspection entirely.
        expect(mockInspectLastTabClose).not.toHaveBeenCalled()
        expect(closedIds(retireAgentTabLocally)).toEqual(['grandchild'])
        expect(closedIds(handleAgentClose)).toEqual(['child-1'])
        expect(view.getById(TabType.AGENT, 'grandchild')).toBeUndefined()
        // ...and the SIBLING branch is untouched: only what is below this tab goes.
        expect(view.getById(TabType.AGENT, 'agent-b')).toBeDefined()
      }
      finally {
        dispose()
      }
    })
  })

  it('leaves an unrelated agent tab alone', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, addAgent, handleAgentClose } = setup()
        addAgent('child-of-b', 'tile-1', { parentAgentId: 'agent-b' })

        await ops.handleTabClose(view.getById(TabType.AGENT, 'agent-a')!)

        expect(closedIds(handleAgentClose)).toEqual(['agent-a'])
      }
      finally {
        dispose()
      }
    })
  })

  // A terminal and an agent tab can share an id, and only an AGENT is ever a
  // parent -- so the sweep must not reach a same-named tab of another kind.
  it('never closes a terminal tab that shares an id with a subagent', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, ops, addAgent, addTerminal, handleAgentClose, handleTerminalClose, retireAgentTabLocally } = setup()
        addAgent('child-1', 'tile-1', { parentAgentId: 'agent-a' })
        addTerminal('child-1')

        await ops.handleTabClose(view.getById(TabType.AGENT, 'agent-a')!)

        expect(closedIds(retireAgentTabLocally)).toEqual(['child-1'])
        expect(closedIds(handleAgentClose)).toEqual(['agent-a'])
        expect(handleTerminalClose).not.toHaveBeenCalled()
      }
      finally {
        dispose()
      }
    })
  })
})

/**
 * Closing a tab that belongs to a workspace other than the one on screen.
 *
 * This used to be a genuine special case with a silent-failure bug: the tab
 * existed ONLY in `workspaceStoreRegistry`'s frozen snapshot for workspace B,
 * so `tabStore.removeTab` (which filtered the ACTIVE store by id) found
 * nothing and merely emitted the tombstone, while `handleAgentClose` resolved
 * the worker id from the active store and skipped the close RPC entirely. The
 * agent kept running and the sidebar kept rendering the stale snapshot row.
 *
 * Now every workspace is in the one projection, so the tab is fully visible and
 * the tombstone removes it everywhere. What survives is narrower: the
 * agent/terminal helpers drive the ACTIVE workspace's worker context, so a tab
 * from elsewhere still needs its close RPC addressed to its own worker.
 */
describe('useTabOperations.handleTabClose cross-workspace', () => {
  afterEach(() => {
    mockInspectLastTabClose.mockReset()
    mockInspectLastTabClose.mockImplementation(() => Promise.resolve({ shouldPrompt: false } as unknown))
    mockCloseTab.mockReset()
    mockCloseTab.mockImplementation(() => Promise.resolve({}))
  })

  /**
   * Wire ops for a client viewing `ws-active`, with one tab seeded into a
   * DIFFERENT workspace's tile. Both workspaces live in the same projection —
   * which is the point — so the seeded tab is readable through `view`.
   */
  function setupCrossWorkspace(type: TabType, id: string, meta: Record<string, unknown> = {}) {
    const harness = installTestBridge({ workspaceId: 'ws-other', rootTileId: 'tile-cross' })
    const stores = createTestTabStores('ws-other')
    const chatStore = createChatStore()
    const handleAgentClose = vi.fn()
    const handleTerminalClose = vi.fn()

    emitAddTab({
      type,
      id,
      tileId: harness.rootTileId,
      position: 'a',
      workerId: 'w-other',
    })
    if (Object.keys(meta).length > 0)
      stores.metadata.patch(id, meta)

    const ops = useTabOperations({
      view: stores.view,
      metadata: stores.metadata,
      selection: stores.selection,
      chatStore,
      layoutStore: stores.layoutStore,
      agentOps: { handleAgentClose } as never,
      termOps: { handleTerminalClose } as never,
      activeTab: () => stores.selection.activeTabForWorkspace('ws-active'),
      getCurrentTabContext: () => ({
        workerId: 'w-1',
        workingDir: '/tmp',
        homeDir: '/home/test',
        gitToplevel: '',
      }),
      focusEditor: vi.fn(),
      getScrollState: () => ({ atBottom: false, hasMoreNewer: false }),
      // The client is on ws-active; the seeded tab is on ws-other.
      getActiveWorkspaceId: () => 'ws-active',
      busyProbe: {
        probe: async () => null,
        probeMany: async () => [],
      },
      workerOnlineState: () => true,
      onlineWorkerIds: () => ['w-1'],
      listBrowserProfiles: async () => [],
      creation: createTestTabCreation(stores),
    })

    const tab = stores.view.getById(type, id)!
    expect(tab, 'the other workspace\'s tab is visible in the shared projection').toBeTruthy()
    expect(tab.workspaceId).toBe('ws-other')
    return {
      ...stores,
      ops,
      tab,
      handleAgentClose,
      handleTerminalClose,
    }
  }

  /**
   * A tab in an inactive workspace closes through the SHARED handler, not a
   * bespoke RPC call. That is the fix, and the assertion: the bespoke branch
   * skipped `clearAgent` / `clearAttachments` / `chatStore.forgetAgent`, so
   * closing an agent tab in an inactive workspace stranded its loaded window,
   * live tail, command streams and span index. Routing through the handler is
   * what makes those steps unskippable.
   */
  it('closes an agent in another workspace through the shared handler', async () => {
    await createRoot(async (dispose) => {
      const { ops, tab, handleAgentClose } = setupCrossWorkspace(TabType.AGENT, 'agent-cross')
      mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

      expect(await ops.handleTabClose(tab)).toBe(true)

      expect(handleAgentClose).toHaveBeenCalledWith('agent-cross', WorktreeAction.KEEP)
      // And NOT by hand: a direct RPC here is exactly the duplicate that drifted.
      expect(mockCloseTab).not.toHaveBeenCalled()
      // No tombstone assertion: emitting it is the shared handler's job, and the
      // handler is stubbed here. Asserting it would only check that the stub was
      // told to do something. Routing IS the property under test -- the old
      // branch emitted the tombstone itself, which is precisely why it could skip
      // the handler's other cleanup steps unnoticed.
      dispose()
    })
  })

  // Terminal half of the same contract. The bespoke branch skipped
  // `disposeTerminalInstance`, which after a cross-workspace move is the last
  // chance to reclaim the terminal's pooled WebGL slot.
  it('closes a terminal in another workspace through the shared handler', async () => {
    await createRoot(async (dispose) => {
      const { ops, tab, handleTerminalClose } = setupCrossWorkspace(TabType.TERMINAL, 'term-cross')
      mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

      expect(await ops.handleTabClose(tab)).toBe(true)

      expect(handleTerminalClose).toHaveBeenCalledWith('term-cross', WorktreeAction.KEEP)
      expect(mockCloseTab).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('closes a FILE tab in another workspace via closeTab', async () => {
    await createRoot(async (dispose) => {
      const { ops, tab, view, handleAgentClose, handleTerminalClose }
        = setupCrossWorkspace(TabType.FILE, 'file-cross', { filePath: '/repo/x.md' })
      mockInspectLastTabClose.mockResolvedValueOnce({ shouldPrompt: false })

      expect(await ops.handleTabClose(tab)).toBe(true)

      // FILE follows the same contract as AGENT / TERMINAL: bypass the
      // active-workspace handlers, fire the worker RPC with the tab's own
      // workerId.
      expect(handleAgentClose).not.toHaveBeenCalled()
      expect(handleTerminalClose).not.toHaveBeenCalled()
      expect(mockCloseTab).toHaveBeenCalledTimes(1)
      expect(mockCloseTab.mock.calls[0]?.[0]).toBe('w-other')
      expect(mockCloseTab.mock.calls[0]?.[1]).toMatchObject({
        tab: { tabType: TabType.FILE, tabId: 'file-cross' },
        worktreeAction: WorktreeAction.KEEP,
      })
      expect(view.getById(TabType.FILE, 'file-cross')).toBeUndefined()
      dispose()
    })
  })
})

// Regression: closing the last tab on the focused tile used to
// leave focus on the now-empty tile, so the user saw the empty-tile
// placeholder while the surviving work lived on another tile.
// `migrateFocusAfterTabClose` follows the MRU-promoted active tab.
describe('useTabOperations.handleTabClose focus migration', () => {
  afterEach(() => {
    mockInspectLastTabClose.mockReset()
    mockInspectLastTabClose.mockImplementation(() => Promise.resolve({ shouldPrompt: false } as unknown))
    mockCloseTab.mockReset()
    mockCloseTab.mockImplementation(() => Promise.resolve({}))
  })

  it('moves focusedTileId to the surviving active tab\'s tile when the focused tile empties', async () => {
    await createRoot(async (dispose) => {
      installTestBridge({ rootTileId: 'root-leaf' })
      const stores = createTestTabStores('ws-test')
      const { view, metadata, selection, layoutStore } = stores
      const chatStore = createChatStore()

      // Real split so both tile ids exist in the projected tree.
      // `containsTileId` matches LEAF nodes only, and `useFocusInvariant`
      // (a layer above the layout store, which deliberately does not enforce
      // this itself) resets focus to firstLeaf when the focused tile id isn't
      // a live leaf. Use the actual leaf ids produced by `splitTile`, not the
      // pre-split root id.
      const otherTileId = layoutStore.splitTile('root-leaf', 'horizontal')!
      const [tileA, tileB] = layoutStore.getAllTileIds()
      // The split produced exactly two leaves; the throw is the type-level guard alone.
      if (tileA === undefined || tileB === undefined)
        throw new Error('expected two tiles after split')
      // The split keeps both children as leaves; we just need to know
      // which one is the new childB so we can target the other.
      const focusTile = tileB === otherTileId
        ? tileA
        : tileB
      const otherLeafTile = otherTileId

      addFile(stores, 'file-a', focusTile, '/a')
      addFile(stores, 'file-b', otherLeafTile, '/b')
      layoutStore.setFocusedTile(focusTile)

      const ops = useTabOperations({
        view,
        metadata,
        selection,
        chatStore,
        layoutStore,
        agentOps: {
          handleAgentClose: vi.fn(),
        } as never,
        termOps: {
          handleTerminalClose: vi.fn(),
        } as never,
        activeTab: () => selection.activeTabForWorkspace('ws-test'),
        getCurrentTabContext: () => ({
          workerId: 'w-1',
          workingDir: '/tmp',
          homeDir: '/home/test',
          gitToplevel: '',
        }),
        focusEditor: vi.fn(),
        getScrollState: () => ({ atBottom: false, hasMoreNewer: false }),
        getActiveWorkspaceId: () => 'ws-test',
        busyProbe: {
          probe: async () => null,
          probeMany: async () => [],
        },
        workerOnlineState: () => true,
        onlineWorkerIds: () => ['w-1'],
        listBrowserProfiles: async () => [],
        creation: createTestTabCreation(stores),
      })

      await ops.handleTabClose(view.getById(TabType.FILE, 'file-a')!)

      // Focus follows the surviving tab. Asserted against file-b's CURRENT
      // tile rather than the id captured before the close: emptying one child
      // of the split leaves it single-child, and the projection collapses it,
      // re-keying the survivor to the SPLIT's node id.
      const survivingTile = view.getById(TabType.FILE, 'file-b')?.tileId
      expect(survivingTile).toBeTruthy()
      expect(layoutStore.focusedTileId()).toBe(survivingTile)
      dispose()
    })
  })

  it('leaves focus alone when other tabs remain on the focused tile', async () => {
    await createRoot(async (dispose) => {
      installTestBridge({ rootTileId: 'root-leaf' })
      const stores = createTestTabStores('ws-test')
      const { view, metadata, selection, layoutStore } = stores
      const chatStore = createChatStore()

      const otherTileId = layoutStore.splitTile('root-leaf', 'horizontal')!
      const [tileA, tileB] = layoutStore.getAllTileIds()
      // The split produced exactly two leaves; the throw is the type-level guard alone.
      if (tileA === undefined || tileB === undefined)
        throw new Error('expected two tiles after split')
      const focusTile = tileB === otherTileId
        ? tileA
        : tileB
      const otherLeafTile = otherTileId

      addFile(stores, 'file-a', focusTile, '/a')
      addFile(stores, 'file-b', focusTile, '/b')
      addFile(stores, 'file-c', otherLeafTile, '/c')
      layoutStore.setFocusedTile(focusTile)

      const ops = useTabOperations({
        view,
        metadata,
        selection,
        chatStore,
        layoutStore,
        agentOps: {
          handleAgentClose: vi.fn(),
        } as never,
        termOps: {
          handleTerminalClose: vi.fn(),
        } as never,
        activeTab: () => selection.activeTabForWorkspace('ws-test'),
        getCurrentTabContext: () => ({
          workerId: 'w-1',
          workingDir: '/tmp',
          homeDir: '/home/test',
          gitToplevel: '',
        }),
        focusEditor: vi.fn(),
        getScrollState: () => ({ atBottom: false, hasMoreNewer: false }),
        getActiveWorkspaceId: () => 'ws-test',
        busyProbe: {
          probe: async () => null,
          probeMany: async () => [],
        },
        workerOnlineState: () => true,
        onlineWorkerIds: () => ['w-1'],
        listBrowserProfiles: async () => [],
        creation: createTestTabCreation(stores),
      })

      await ops.handleTabClose(view.getById(TabType.FILE, 'file-a')!)

      // focusTile still has file-b, focus stays.
      expect(layoutStore.focusedTileId()).toBe(focusTile)
      dispose()
    })
  })
})

// --- Floating-window auto-cleanup ---
//
// We use FILE tabs to drive these tests because handleTabClose tombstones
// FILE tabs synchronously, so the removeIfEmpty cleanup runs against real
// projected state. AGENT/TERMINAL closes go through agentOps/termOps mocks
// that emit nothing.

function setupWithFloatingWindow() {
  // The default test bridge already seeds 'main-tile' as the root.
  // We rely on that to keep `mainTileId` stable across this test.
  const stores = createTestTabStores('ws-test')
  const { view, metadata, selection, layoutStore } = stores
  const chatStore = createChatStore()
  const floatingWindowStore = createTestFloatingWindowStore()

  const mainTileId = 'main-tile'
  layoutStore.setFocusedTile(mainTileId)

  const handleAgentClose = vi.fn()
  const handleTerminalClose = vi.fn()

  const ops = useTabOperations({
    view,
    metadata,
    selection,
    chatStore,
    layoutStore,
    floatingWindowStore,
    agentOps: { handleAgentClose } as never,
    termOps: { handleTerminalClose } as never,
    activeTab: () => selection.activeTabForWorkspace('ws-test'),
    getCurrentTabContext: () => ({
      workerId: 'w-1',
      workingDir: '/tmp',
      homeDir: '/home/test',
      gitToplevel: '',
    }),
    focusEditor: vi.fn(),
    getScrollState: () => ({ atBottom: false, hasMoreNewer: false }),
    getActiveWorkspaceId: () => 'ws-test',
    busyProbe: {
      probe: async () => null,
      probeMany: async () => [],
    },
    workerOnlineState: () => true,
    onlineWorkerIds: () => ['w-1'],
    listBrowserProfiles: async () => [],
    creation: createTestTabCreation(stores),
  })

  return {
    ...stores,
    floatingWindowStore,
    ops,
    mainTileId,
    addFile: (id: string, onTile: string, filePath: string) => addFile(stores, id, onTile, filePath),
    addAgent: (id: string, onTile: string) => addAgent(stores, id, onTile),
  }
}

describe('useTabOperations.handleTabClose floating-window cleanup', () => {
  afterEach(() => {
    mockInspectLastTabClose.mockReset()
    mockInspectLastTabClose.mockImplementation(() => Promise.resolve({ shouldPrompt: false } as unknown))
    mockCloseTab.mockReset()
    mockCloseTab.mockImplementation(() => Promise.resolve({}))
  })

  it('closing the last FILE tab in a single-tile floating window auto-removes the window', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, floatingWindowStore, ops, addFile } = setupWithFloatingWindow()
        // The test bridge is installed, so addWindow() always returns a window.
        const { windowId, tileId } = floatingWindowStore.addWindow()!
        addFile('f1', tileId, '/a.txt')

        expect(floatingWindowStore.state.windows).toHaveLength(1)
        const tab = view.getById(TabType.FILE, 'f1')!

        const ok = await ops.handleTabClose(tab)
        expect(ok).toBe(true)
        // Auto-cleanup removed the now-empty floating window.
        expect(floatingWindowStore.state.windows).toHaveLength(0)
        expect(floatingWindowStore.getWindow(windowId)).toBeNull()
      }
      finally {
        dispose()
      }
    })
  })

  it('closing a FILE tab when sibling tiles in the same window still have tabs leaves the window intact', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, floatingWindowStore, ops, addFile } = setupWithFloatingWindow()
        // The test bridge is installed, so addWindow() always returns a window.
        const { windowId, tileId } = floatingWindowStore.addWindow()!
        // Splitting flips the pre-split tile's kind from LEAF to SPLIT and
        // mints two new leaves, so `tileId` is no longer somewhere a tab can
        // live -- take both leaf ids from the window after the split.
        const newTileId = floatingWindowStore.splitTile(windowId, tileId, 'horizontal')!
        const leaves = [
          ...floatingWindowStore.getWindowTileIdSet(windowId) ?? [],
        ]
        const otherLeaf = leaves.find(id => id !== newTileId)!
        addFile('f1', otherLeaf, '/a.txt')
        addFile('f2', newTileId, '/b.txt')

        const tab = view.getById(TabType.FILE, 'f1')!
        const ok = await ops.handleTabClose(tab)
        expect(ok).toBe(true)
        // Sibling tile still has a tab → window stays.
        expect(floatingWindowStore.state.windows).toHaveLength(1)
        expect(floatingWindowStore.getWindow(windowId)).toBeDefined()
      }
      finally {
        dispose()
      }
    })
  })

  it('closing a FILE tab in the main layout never touches floating-window state', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, floatingWindowStore, ops, addFile, mainTileId } = setupWithFloatingWindow()
        // Add an unrelated empty floating window — it should NOT be touched
        // by closes against the main layout.
        floatingWindowStore.addWindow()
        const startWindowCount = floatingWindowStore.state.windows.length
        addFile('main-file', mainTileId, '/a.txt')

        const tab = view.getById(TabType.FILE, 'main-file')!
        const ok = await ops.handleTabClose(tab)
        expect(ok).toBe(true)
        expect(floatingWindowStore.state.windows).toHaveLength(startWindowCount)
      }
      finally {
        dispose()
      }
    })
  })
})

// closeTabWithAction is the dialog-driven companion to handleTabClose:
// the user has already decided the worktree fate for an entire branch
// group, so per-tab last-tab inspection / confirmation prompts must NOT
// fire. The helper still runs the focus migration + empty-floating-
// window prune that an ad-hoc inline switch would skip.
describe('useTabOperations.closeTabWithAction', () => {
  afterEach(() => {
    mockInspectLastTabClose.mockReset()
    mockInspectLastTabClose.mockImplementation(() => Promise.resolve({ shouldPrompt: false } as unknown))
    mockCloseTab.mockReset()
    mockCloseTab.mockImplementation(() => Promise.resolve({}))
  })

  it('dispatches AGENT tab to agentOps.handleAgentClose with the supplied action', () => {
    createRoot((dispose) => {
      const { view, ops, handleAgentClose, handleTerminalClose } = setup()
      const agent = view.getById(TabType.AGENT, 'agent-a')!

      ops.closeTabWithAction(agent, WorktreeAction.REMOVE)

      expect(handleAgentClose).toHaveBeenCalledTimes(1)
      expect(handleAgentClose).toHaveBeenCalledWith('agent-a', WorktreeAction.REMOVE)
      expect(handleTerminalClose).not.toHaveBeenCalled()
      // Never goes through the inspect path — the dialog already chose
      // the worktree action.
      expect(mockInspectLastTabClose).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('does NOT add the closed tab to closingTabKeys (handleTabClose owns that signal)', () => {
    // closeTabWithAction is invoked from handleTabClose's commit phase
    // AFTER `finally { removeClosingTabKey(key) }` has fired. Re-adding
    // the key here would leak it for the entire close lifetime and
    // break the existing "spinner clears once inspect resolves"
    // contract. The dialog-driven flow leans on the worker's
    // idempotent close-agent / close-terminal handlers for dedup
    // instead of a client-side guard.
    createRoot((dispose) => {
      const { view, ops, handleAgentClose } = setup()
      const agent = view.getById(TabType.AGENT, 'agent-a')!

      ops.closeTabWithAction(agent, WorktreeAction.REMOVE)

      expect(handleAgentClose).toHaveBeenCalledTimes(1)
      expect(ops.closingTabKeys().has(`${TabType.AGENT}:agent-a`)).toBe(false)
      dispose()
    })
  })

  it('dispatches TERMINAL tab to termOps.handleTerminalClose with the supplied action', () => {
    createRoot((dispose) => {
      const { view, ops, handleAgentClose, handleTerminalClose, addTerminal } = setup()
      addTerminal('term-1')
      const term = view.getById(TabType.TERMINAL, 'term-1')!

      ops.closeTabWithAction(term, WorktreeAction.KEEP)

      expect(handleTerminalClose).toHaveBeenCalledTimes(1)
      expect(handleTerminalClose).toHaveBeenCalledWith('term-1', WorktreeAction.KEEP)
      expect(handleAgentClose).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('removes FILE tabs locally (worktree-delete loop hands every tab in the group here)', () => {
    // The DeleteBranchDialog worktree-variant iterates every tab in the
    // branch group and calls closeTabWithAction(REMOVE). Leaving FILE
    // tabs in place would orphan them at paths the worker is about to
    // delete — opening them again would 404. The helper now mirrors
    // handleTabClose's FILE branch: remove the tab locally and let the
    // CRDT tombstone fan out. The worktreeAction is meaningless for
    // FILE tabs since they don't pin the worktree on the worker.
    createRoot((dispose) => {
      const { view, ops, handleAgentClose, handleTerminalClose, addFile } = setup()
      addFile('f1', '/x')
      const file = view.getById(TabType.FILE, 'f1')!

      ops.closeTabWithAction(file, WorktreeAction.REMOVE)

      expect(handleAgentClose).not.toHaveBeenCalled()
      expect(handleTerminalClose).not.toHaveBeenCalled()
      expect(view.all().some(t => t.id === 'f1')).toBe(false)
      dispose()
    })
  })

  // The close sends the tab's own type. The worker reads the kind off the row
  // it deletes and uses the sent type as a fallback only, so an IMAGE tab
  // must not reach it labelled FILE.
  it('sends CloseTab with the IMAGE type for an IMAGE tab', async () => {
    await createRoot(async (dispose) => {
      const { view, ops, tileId } = setup()
      emitAddTab({
        type: TabType.IMAGE,
        id: 'img-1',
        tileId,
        position: 'p-img',
        workerId: 'w-1',
      })
      const image = view.getById(TabType.IMAGE, 'img-1')!
      mockCloseTab.mockResolvedValueOnce({ worktreeRemoval: WorktreeRemovalOutcome.REMOVED })

      const result = await ops.closeTabWithAction(image, WorktreeAction.REMOVE)

      expect(mockCloseTab).toHaveBeenCalledExactlyOnceWith('w-1', {
        tab: { tabType: TabType.IMAGE, tabId: 'img-1' },
        worktreeAction: WorktreeAction.REMOVE,
      })
      // The response itself is the close outcome the delete-branch flow folds.
      expect(result).toEqual({ worktreeRemoval: WorktreeRemovalOutcome.REMOVED })
      expect(view.getById(TabType.IMAGE, 'img-1')).toBeUndefined()
      dispose()
    })
  })

  // A payload tab with no worker has nobody to send CloseTab to. A REMOVE then
  // cannot reach the worktree, so the user hears so, and the outcome is
  // unknown rather than a clean no-op.
  it('warns and resolves no outcome for a REMOVE close of a payload tab with no worker', async () => {
    await createRoot(async (dispose) => {
      const { view, ops, tileId } = setup()
      emitAddTab({
        type: TabType.FILE,
        id: 'file-orphan',
        tileId,
        position: 'p-orphan',
        workerId: '',
      })
      const file = view.getById(TabType.FILE, 'file-orphan')!
      mockShowWarnToast.mockClear()

      const result = await ops.closeTabWithAction(file, WorktreeAction.REMOVE)

      expect(result).toBeUndefined()
      expect(mockCloseTab).not.toHaveBeenCalled()
      expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Closed the tab, but could not remove its worktree (no worker connection).')
      expect(view.getById(TabType.FILE, 'file-orphan')).toBeUndefined()
      dispose()
    })
  })

  it('removes the parent floating window when closing its last tab', async () => {
    await createRoot(async (dispose) => {
      try {
        const { view, floatingWindowStore, ops, addAgent } = setupWithFloatingWindow()
        // The test bridge is installed, so addWindow() always returns a window.
        const { windowId, tileId } = floatingWindowStore.addWindow()!
        // Add an AGENT tab to the floating tile; the floating window
        // now contains exactly one tab in one tile.
        addAgent('agent-float', tileId)

        // Simulate the worker close having already torn the tab off the
        // store (agentOps.handleAgentClose is mocked here, so we must
        // remove it ourselves to model the post-close state).
        const tab = view.getById(TabType.AGENT, 'agent-float')!
        emitRemoveTab(TabType.AGENT, 'agent-float')

        ops.closeTabWithAction(tab, WorktreeAction.REMOVE)

        expect(floatingWindowStore.state.windows).toHaveLength(0)
        expect(floatingWindowStore.getWindow(windowId)).toBeNull()
      }
      finally {
        dispose()
      }
    })
  })

  it('migrates focus to the surviving active tab\'s tile when the closed tab\'s tile is now empty', () => {
    createRoot((dispose) => {
      const { view, ops, selection, layoutStore, homeTileId, otherTileId } = setupForFocusMigration()
      // The home tile has agent-a (active); the other tile has agent-other.
      // Focus starts on the home tile; after closing agent-a (plus the
      // tombstone the worker close would have emitted) the home tile is empty
      // and focus must follow the active tab to the other one.
      const closed = view.getById(TabType.AGENT, 'agent-a')!
      selection.setActiveById(TabType.AGENT, 'agent-other')
      emitRemoveTab(TabType.AGENT, 'agent-a')
      layoutStore.setFocusedTile(homeTileId)

      ops.closeTabWithAction(closed, WorktreeAction.REMOVE)

      expect(layoutStore.focusedTileId()).toBe(otherTileId)
      dispose()
    })
  })

  it('makes closeWorktreeTabsAndReport toast the worker REMOVED outcome', async () => {
    await createRoot(async (dispose) => {
      const { view, ops, handleAgentClose } = setup()
      handleAgentClose.mockResolvedValue({ worktreeRemoval: WorktreeRemovalOutcome.REMOVED })
      const agent = view.getById(TabType.AGENT, 'agent-a')!

      ops.closeWorktreeTabsAndReport([agent], WorktreeAction.REMOVE, true)
      await settle()

      expect(handleAgentClose).toHaveBeenCalledWith('agent-a', WorktreeAction.REMOVE)
      expect(mockShowInfoToast).toHaveBeenCalledWith('Worktree removed')
      dispose()
    })
  })

  it('makes closeWorktreeTabsAndReport report a tab with no definitive result as unconfirmed', async () => {
    // awaitCloseResult resolves undefined when the close RPC rejects; the
    // fold must treat that as "outcome unknown" — NOT a clean no-op — so the
    // report says it could not confirm the removal rather than "not removed".
    await createRoot(async (dispose) => {
      const { view, ops, handleAgentClose } = setup()
      handleAgentClose.mockResolvedValue(undefined)
      const agent = view.getById(TabType.AGENT, 'agent-a')!

      ops.closeWorktreeTabsAndReport([agent], WorktreeAction.REMOVE, true)
      await settle()

      expect(mockShowInfoToast).toHaveBeenCalledWith('Could not confirm the worktree removal')
      dispose()
    })
  })

  it('makes closeWorktreeTabsAndReport let a definitive REMOVED win over a sibling with no result', async () => {
    // The fold is an OR across the whole group, not a single per-group verdict:
    // one tab's close removed the worktree while another's was indeterminate
    // (rejected RPC). Both flags are recorded, and the reporter's precedence
    // (removed wins) then decides the toast.
    await createRoot(async (dispose) => {
      const { view, ops, handleAgentClose, addAgent } = setup()
      handleAgentClose
        .mockResolvedValueOnce({ worktreeRemoval: WorktreeRemovalOutcome.REMOVED })
        .mockResolvedValueOnce(undefined)
      addAgent('agent-b')
      const a = view.getById(TabType.AGENT, 'agent-a')!
      const b = view.getById(TabType.AGENT, 'agent-b')!

      ops.closeWorktreeTabsAndReport([a, b], WorktreeAction.REMOVE, true)
      await settle()

      expect(mockShowInfoToast).toHaveBeenCalledWith('Worktree removed')
      dispose()
    })
  })

  it('closes the tabs and states the worktree stays when closeWorktreeTabsAndReport receives KEEP', async () => {
    // The Delete branch dialog's escape hatch for a refused removal. KEEP asks
    // for no removal, so there is no removal outcome to report -- saying
    // "Worktree not removed" here would read as a failure rather than the
    // choice the user made.
    await createRoot(async (dispose) => {
      const { view, ops, handleAgentClose } = setup()
      handleAgentClose.mockResolvedValue({ worktreeRemoval: WorktreeRemovalOutcome.UNSPECIFIED })
      const agent = view.getById(TabType.AGENT, 'agent-a')!

      ops.closeWorktreeTabsAndReport([agent], WorktreeAction.KEEP, false)
      await settle()

      expect(handleAgentClose).toHaveBeenCalledWith('agent-a', WorktreeAction.KEEP)
      expect(mockShowInfoToast).toHaveBeenCalledWith('Tabs closed; worktree kept on disk')
      dispose()
    })
  })

  /**
   * `closeTabWithAction` skips the inspect+confirm prompt (the delete-branch
   * flow already asked once for the whole group), but takes the same
   * cross-workspace branch as `handleTabClose`: the RPC is addressed to the
   * tab's own worker and workspace rather than the active one's.
   *
   * DeleteBranchDialog opened against another workspace's branch row is how
   * this is reached. Before the projection unified them, the tab existed only
   * in that workspace's registry snapshot, `agentOps.handleAgentClose`
   * resolved its worker from the ACTIVE store, found nothing, and the agent
   * survived the "delete branch" it was supposed to be closed by.
   */
  function setupCross(type: TabType, id: string, meta: Record<string, unknown> = {}) {
    const harness = installTestBridge({ workspaceId: 'ws-other', rootTileId: 'tile-cross' })
    const stores = createTestTabStores('ws-other')
    const chatStore = createChatStore()
    const handleAgentClose = vi.fn()
    const handleTerminalClose = vi.fn()

    emitAddTab({
      type,
      id,
      tileId: harness.rootTileId,
      position: 'a',
      workerId: 'w-cross',
    })
    if (Object.keys(meta).length > 0)
      stores.metadata.patch(id, meta)

    const ops = useTabOperations({
      view: stores.view,
      metadata: stores.metadata,
      selection: stores.selection,
      chatStore,
      layoutStore: stores.layoutStore,
      agentOps: { handleAgentClose } as never,
      termOps: { handleTerminalClose } as never,
      activeTab: () => stores.selection.activeTabForWorkspace('ws-active'),
      getCurrentTabContext: () => ({
        workerId: 'w-active',
        workingDir: '/tmp',
        homeDir: '/home/test',
        gitToplevel: '',
      }),
      focusEditor: vi.fn(),
      getScrollState: () => ({ atBottom: false, hasMoreNewer: false }),
      getActiveWorkspaceId: () => 'ws-active',
      busyProbe: {
        probe: async () => null,
        probeMany: async () => [],
      },
      workerOnlineState: () => true,
      onlineWorkerIds: () => ['w-1'],
      listBrowserProfiles: async () => [],
      creation: createTestTabCreation(stores),
    })
    return {
      ...stores,
      ops,
      tab: stores.view.getById(type, id)!,
      handleAgentClose,
      handleTerminalClose,
    }
  }

  it('cross-workspace AGENT: routes through the shared handler and tombstones the tab', async () => {
    await createRoot(async (dispose) => {
      const { ops, tab, handleAgentClose } = setupCross(TabType.AGENT, 'agent-cross')

      ops.closeTabWithAction(tab, WorktreeAction.KEEP)

      expect(handleAgentClose).toHaveBeenCalledWith('agent-cross', WorktreeAction.KEEP)
      expect(mockCloseTab).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('cross-workspace TERMINAL: routes through the shared handler', async () => {
    await createRoot(async (dispose) => {
      const { ops, tab, handleTerminalClose } = setupCross(TabType.TERMINAL, 'term-cross')

      ops.closeTabWithAction(tab, WorktreeAction.REMOVE)

      expect(handleTerminalClose).toHaveBeenCalledWith('term-cross', WorktreeAction.REMOVE)
      expect(mockCloseTab).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('cross-workspace FILE: revokes the path and skips the agent/terminal handlers', async () => {
    await createRoot(async (dispose) => {
      const { ops, tab, view, handleAgentClose, handleTerminalClose }
        = setupCross(TabType.FILE, 'file-cross', { filePath: '/repo/x.md' })

      ops.closeTabWithAction(tab, WorktreeAction.KEEP)

      expect(handleAgentClose).not.toHaveBeenCalled()
      expect(handleTerminalClose).not.toHaveBeenCalled()
      expect(mockCloseTab).toHaveBeenCalledTimes(1)
      expect(mockCloseTab.mock.calls[0]?.[0]).toBe('w-cross')
      expect(mockCloseTab.mock.calls[0]?.[1]).toMatchObject({
        tab: { tabType: TabType.FILE, tabId: 'file-cross' },
        worktreeAction: WorktreeAction.KEEP,
      })
      expect(view.getById(TabType.FILE, 'file-cross')).toBeUndefined()
      dispose()
    })
  })
})

// Variant of setup() that exposes the layoutStore so focus-migration
// behavior is directly assertable. The shared setup() seeds two AGENT
// tabs on tile-1 the same way; this variant adds a tile-other tab so
// migrateFocusAfterTabClose has somewhere to move focus to.
function setupForFocusMigration() {
  installTestBridge({ rootTileId: 'root-leaf' })
  const stores = createTestTabStores('ws-test')
  const { view, metadata, selection, layoutStore } = stores
  const chatStore = createChatStore()

  // Two real leaves. A tab parked on an id absent from the projected tree
  // never resolves into the view, so the focus target has to actually exist.
  const otherTileId = layoutStore.splitTile('root-leaf', 'horizontal')!
  const [tileA, tileB] = layoutStore.getAllTileIds()
  // The split produced exactly two leaves; the throw is the type-level guard alone.
  if (tileA === undefined || tileB === undefined)
    throw new Error('expected two tiles after split')
  const homeTileId = tileB === otherTileId
    ? tileA
    : tileB
  layoutStore.setFocusedTile(homeTileId)

  addAgent(stores, 'agent-a', homeTileId)
  addAgent(stores, 'agent-other', otherTileId)
  selection.setActiveById(TabType.AGENT, 'agent-a')

  const handleAgentClose = vi.fn()
  const handleTerminalClose = vi.fn()
  const ops = useTabOperations({
    view,
    metadata,
    selection,
    chatStore,
    layoutStore,
    agentOps: { handleAgentClose } as never,
    termOps: { handleTerminalClose } as never,
    activeTab: () => selection.activeTabForWorkspace('ws-test'),
    getCurrentTabContext: () => ({
      workerId: 'w-1',
      workingDir: '/tmp',
      homeDir: '/home/test',
      gitToplevel: '',
    }),
    focusEditor: vi.fn(),
    getScrollState: () => ({ atBottom: false, hasMoreNewer: false }),
    getActiveWorkspaceId: () => 'ws-test',
    busyProbe: {
      probe: async () => null,
      probeMany: async () => [],
    },
    workerOnlineState: () => true,
    onlineWorkerIds: () => ['w-1'],
    listBrowserProfiles: async () => [],
    creation: createTestTabCreation(stores),
  })
  return {
    ...stores,
    ops,
    homeTileId,
    otherTileId,
    handleAgentClose,
    handleTerminalClose,
  }
}

// "A tab rename is open" is what stops every automatic focus in the shell from
// blurring the inline rename input -- a blur COMMITS it, so a stolen focus ends
// the rename and the next keystrokes land somewhere else.
//
// It is registered PER TILE because every tile renders its own `TabBar`. A
// single accessor answered for whichever tile registered last, so in a split
// layout a rename in any other tile read as "not editing" and every guard
// waved it through.
describe('useTabOperations tab-rename state', () => {
  it('reports no rename when nothing is registered', () => {
    createRoot((dispose) => {
      const { ops } = setup()
      expect(ops.isTabEditing()).toBe(false)
      dispose()
    })
  })

  it('sees a rename in ANY tile, not just the one that registered last', () => {
    createRoot((dispose) => {
      const { ops } = setup()
      const [editingLeft, setEditingLeft] = createSignal(false)
      const [editingRight, setEditingRight] = createSignal(false)
      // Two tiles, registered in order. Under one shared accessor the second
      // would erase the first and this case would fail on the left tile.
      ops.setIsTabEditing('tile-left', () => editingLeft())
      ops.setIsTabEditing('tile-right', () => editingRight())

      expect(ops.isTabEditing()).toBe(false)
      setEditingLeft(true)
      expect(ops.isTabEditing(), 'a rename in the FIRST-registered tile').toBe(true)
      setEditingLeft(false)
      setEditingRight(true)
      expect(ops.isTabEditing(), 'a rename in the last-registered tile').toBe(true)
      dispose()
    })
  })

  it('forgets a tile that deregistered, so a closed tile cannot report forever', () => {
    createRoot((dispose) => {
      const { ops } = setup()
      const deregister = ops.setIsTabEditing('tile-left', () => true)
      expect(ops.isTabEditing()).toBe(true)

      // What `TabBar`'s onCleanup calls. Without it a tile closed mid-rename
      // leaves an accessor over a disposed signal that keeps answering true,
      // and every automatic focus stays suppressed for the page's life.
      deregister()
      expect(ops.isTabEditing()).toBe(false)
      dispose()
    })
  })

  // A deregister removes only the registration it belongs to. A remount
  // registers before the outgoing bar cleans up, so a delete keyed on the tile
  // alone would drop the LIVE accessor and leave every automatic focus
  // unguarded -- the exact state this map exists to detect. Today that ordering
  // cannot occur, because Solid disposes a computation before it runs the
  // replacement; the point is that the map no longer depends on it.
  it('ignores a deregister from a registration a remount already replaced', () => {
    createRoot((dispose) => {
      const { ops } = setup()
      const staleDeregister = ops.setIsTabEditing('tile-left', () => false)
      ops.setIsTabEditing('tile-left', () => true)

      staleDeregister()

      expect(ops.isTabEditing()).toBe(true)
      dispose()
    })
  })
})
