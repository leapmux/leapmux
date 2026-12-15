import type { RenameTabDeps } from './renameTab'
import type { AgentTab, Tab, TerminalTab } from '~/stores/tab.types'
import { Code } from '@connectrpc/connect'
import { createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { resetStorageAccountForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { laneClientId, resetTabInstanceIdForTest } from '~/lib/sync/clientId'
import { workerMetaSync } from '~/lib/workerMetaSync'
import { deferred, settle } from '~/test-support/async'
import { addTestTab, installTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestTabStores } from '~/test-support/tabStores'
import { renameTab } from './renameTab'

const mockRenameAgent = vi.fn().mockResolvedValue({})
const mockRenameTerminal = vi.fn().mockResolvedValue({})
const mockShowWarnToast = vi.fn()

vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    renameAgent: (...args: unknown[]) => mockRenameAgent(...args),
  },
  workerTerminal: {
    renameTerminal: (...args: unknown[]) => mockRenameTerminal(...args),
  },
  workerSystem: {
    renameWorker: vi.fn(),
  },
}))

vi.mock('~/components/common/Toast', () => ({
  showWarnToast: (...args: unknown[]) => mockShowWarnToast(...args),
}))

function agentTab(fields: Partial<AgentTab> = {}): Tab {
  return {
    type: TabType.AGENT,
    id: 'a1',
    workspaceId: 'ws-1',
    position: 'a',
    workerId: 'worker-1',
    ...fields,
  } as Tab
}

function terminalTab(fields: Partial<TerminalTab> = {}): Tab {
  return {
    type: TabType.TERMINAL,
    id: 't1',
    workspaceId: 'ws-1',
    position: 'b',
    workerId: 'worker-1',
    ...fields,
  } as Tab
}

/**
 * The two stores the rename reads, as spies. `RenameTabDeps` is narrowed to the
 * three methods the module calls, so these need no cast and a method the module
 * starts calling breaks the build here rather than silently going unasserted.
 */
function deps(tab?: Tab): RenameTabDeps & { patch: ReturnType<typeof vi.fn> } {
  const patch = vi.fn()
  return {
    patch,
    view: {
      getAgentTab: () => (tab?.type === TabType.AGENT
        ? tab as AgentTab
        : undefined),
      getTerminalTab: () => (tab?.type === TabType.TERMINAL
        ? tab as TerminalTab
        : undefined),
    },
    metadata: { patch },
  }
}

describe('renameTab', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    resetTabInstanceIdForTest()
    workerMetaSync.resetAll()
    resetStorageAccountForTests()
  })

  afterEach(() => {
    workerMetaSync.resetAll()
    resetStorageAccountForTests()
  })

  it('overlays an agent title at 0 ms via workerMetaSync, sends worker-meta clientId/clientSeq, and patches metadata on commit', async () => {
    const rpc = deferred<{ title: string }>()
    mockRenameAgent.mockReturnValueOnce(rpc.promise)
    const tab = agentTab()
    const d = deps(tab)

    renameTab(d, tab, '  Refactor   the\tparser  ')

    expect(workerMetaSync.pendingAgentTitle('worker-1', 'a1')).toBe('Refactor the parser')
    expect(workerMetaSync.speculativeAgentTitle('worker-1', 'a1')).toBe('Refactor the parser')
    expect(d.patch).not.toHaveBeenCalled()
    await settle()
    expect(mockRenameAgent).toHaveBeenCalledWith('worker-1', {
      agentId: 'a1',
      title: 'Refactor the parser',
      clientId: laneClientId('worker-meta'),
      clientSeq: 1n,
    })

    rpc.resolve({ title: 'Refactor the parser' })
    await settle()
    expect(d.patch).toHaveBeenCalledExactlyOnceWith('a1', { title: 'Refactor the parser' })
  })

  // The characters the rule used to strip. A tab title is a label that no sink
  // reads as syntax, so the user gets back what the user typed.
  it('keeps a quote, a backslash, a dollar and a percent', async () => {
    const tab = agentTab()
    const d = deps(tab)

    renameTab(d, tab, 'Ship $100 "raises" 50% c:\\tmp')

    const want = 'Ship $100 "raises" 50% c:\\tmp'
    expect(workerMetaSync.pendingAgentTitle('worker-1', 'a1')).toBe(want)
    await settle()
    expect(d.patch).toHaveBeenCalledWith('a1', { title: want })
    expect(mockRenameAgent).toHaveBeenCalledWith('worker-1', {
      agentId: 'a1',
      title: want,
      clientId: laneClientId('worker-meta'),
      clientSeq: 1n,
    })
  })

  // 50 CJK characters is 50 characters and 150 BYTES. The worker cuts it to the
  // 42 characters that fit in 128 bytes, so the optimistic overlay has to hold
  // the same 42 -- otherwise the tab strip shows a title the worker never
  // stored, with no error anywhere.
  it('cuts an over-long CJK title to the byte limit before sending it', async () => {
    const tab = agentTab()
    const d = deps(tab)

    renameTab(d, tab, '一'.repeat(50))

    const want = '一'.repeat(42)
    expect(workerMetaSync.pendingAgentTitle('worker-1', 'a1')).toBe(want)
    await settle()
    expect(d.patch).toHaveBeenCalledWith('a1', { title: want })
    expect(mockRenameAgent).toHaveBeenCalledWith('worker-1', {
      agentId: 'a1',
      title: want,
      clientId: laneClientId('worker-meta'),
      clientSeq: 1n,
    })
  })

  it('strips a control character', async () => {
    const tab = agentTab()
    const d = deps(tab)

    renameTab(d, tab, 'Hello\u0000World')

    await settle()
    expect(mockRenameAgent).toHaveBeenCalledWith('worker-1', {
      agentId: 'a1',
      title: 'HelloWorld',
      clientId: laneClientId('worker-meta'),
      clientSeq: 1n,
    })
  })

  // A pasted two-line title FOLDS to one line rather than running its two
  // lines together, and the tab strip is one line either way.
  it('folds a pasted newline to one space', async () => {
    const tab = agentTab()
    const d = deps(tab)

    renameTab(d, tab, 'Fix parser\nAdd tests')

    await settle()
    expect(mockRenameAgent).toHaveBeenCalledWith('worker-1', {
      agentId: 'a1',
      title: 'Fix parser Add tests',
      clientId: laneClientId('worker-meta'),
      clientSeq: 1n,
    })
  })

  // The sidebar tree used to patch the metadata and stop there, so a terminal
  // renamed from the sidebar lost its name on the next reload and reached no
  // other client.
  it('persists a terminal rename through RenameTerminal with worker-meta clientId/clientSeq', async () => {
    const tab = terminalTab({ ptyTitle: 'zsh' })
    const d = deps(tab)

    renameTab(d, tab, 'Build watcher')

    expect(workerMetaSync.speculativeTerminalTitle('worker-1', 't1')).toBe('Build watcher')
    await settle()
    expect(mockRenameTerminal).toHaveBeenCalledWith('worker-1', {
      terminalId: 't1',
      title: 'Build watcher',
      clientId: laneClientId('worker-meta'),
      clientSeq: 1n,
    })
  })

  it('clears ptyTitle for a terminal on commit so the manual rename sticks', async () => {
    const tab = terminalTab({ ptyTitle: 'zsh' })
    const d = deps(tab)

    renameTab(d, tab, 'Build watcher')
    await settle()

    expect(d.patch).toHaveBeenCalledWith('t1', { title: 'Build watcher', ptyTitle: '' })
  })

  it('does nothing when cleaning empties the title', async () => {
    const tab = agentTab({ title: 'Agent Olivia' })
    const d = deps(tab)

    renameTab(d, tab, '  \u0000\u200B\uFEFF  ')
    await settle()

    expect(d.patch).not.toHaveBeenCalled()
    expect(mockRenameAgent).not.toHaveBeenCalled()
  })

  it('does nothing when the cleaned title equals the label the tab shows', async () => {
    // The user opened the editor, typed a character the rule strips, and
    // committed. The cleaned title matches the current one, so the rename is a
    // no-op -- no RPC and no redundant broadcast to the owner's other clients.
    const tab = agentTab({ title: 'Agent Olivia' })
    const d = deps(tab)

    renameTab(d, tab, 'Agent Olivia\u200B')
    await settle()

    expect(d.patch).not.toHaveBeenCalled()
    expect(mockRenameAgent).not.toHaveBeenCalled()
  })

  it('renames a terminal that shows its PTY title, because the label is not the stored title', async () => {
    const tab = terminalTab({ ptyTitle: 'zsh' })
    const d = deps(tab)

    renameTab(d, tab, 'zsh II')
    await settle()

    expect(mockRenameTerminal).toHaveBeenCalledWith('worker-1', {
      terminalId: 't1',
      title: 'zsh II',
      clientId: laneClientId('worker-meta'),
      clientSeq: 1n,
    })
  })

  it('leaves a FILE tab alone, because its title is its path', async () => {
    const tab = {
      type: TabType.FILE,
      id: 'f1',
      workspaceId: 'ws-1',
      position: 'c',
      filePath: '/tmp/x.ts',
    } as Tab
    const d = deps()

    renameTab(d, tab, 'Something else')
    await settle()

    expect(d.patch).not.toHaveBeenCalled()
    expect(mockRenameAgent).not.toHaveBeenCalled()
    expect(mockRenameTerminal).not.toHaveBeenCalled()
  })

  it('skips patching, RPC, and engine creation when the tab lookup misses', async () => {
    const tab = agentTab()
    const d = deps() // no tab in the view

    renameTab(d, tab, 'Renamed')
    await settle()

    expect(d.patch).not.toHaveBeenCalled()
    expect(mockRenameAgent).not.toHaveBeenCalled()
    expect(workerMetaSync.getEngine('')).toBeUndefined()
  })

  it('drops the optimistic overlay without patching metadata and warns when the agent rename is rejected', async () => {
    workerMetaSync.applyAuthoritative('worker-1', {
      agentTitle: { agentId: 'a1', title: 'Original Agent' },
    }, 0n)
    const err = new ChannelError('rpc', 'permission denied', { code: Code.PermissionDenied })
    mockRenameAgent.mockRejectedValueOnce(err)
    const tab = agentTab({ title: 'Original Agent' })
    const d = deps(tab)

    renameTab(d, tab, 'Renamed')
    expect(workerMetaSync.pendingAgentTitle('worker-1', 'a1')).toBe('Renamed')
    expect(d.patch).not.toHaveBeenCalled()
    await settle()

    expect(d.patch).not.toHaveBeenCalled()
    expect(workerMetaSync.pendingAgentTitle('worker-1', 'a1')).toBeUndefined()
    expect(workerMetaSync.speculativeAgentTitle('worker-1', 'a1')).toBe('Original Agent')
    expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to rename agent', err)
  })

  it('automatically restores terminal title and ptyTitle in tabView when the terminal rename fails', async () => {
    setStorageAccountForTests('user-1')
    await createRoot(async (dispose) => {
      try {
        const harness = installTestLayoutBridge({ workspaceId: 'ws-1' })
        addTestTab({
          type: TabType.TERMINAL,
          id: 't1',
          tileId: harness.rootTileId,
          workerId: 'worker-1',
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'a2',
          tileId: harness.rootTileId,
          workerId: 'worker-1',
        })
        const stores = createTestTabStores('ws-1')
        stores.metadata.patch('t1', { ptyTitle: 'zsh' })
        stores.metadata.patch('a2', { title: 'Sibling' })
        const siblingBefore = stores.view.getAgentTab('a2')

        const rpc = deferred<{ title: string }>()
        mockRenameTerminal.mockReturnValueOnce(rpc.promise)

        renameTab({ view: stores.view, metadata: stores.metadata }, stores.view.getTerminalTab('t1')!, 'Renamed')
        // 0 ms speculative overlay updates title and masks ptyTitle without touching metadata or sibling tab identity.
        expect(stores.view.getTerminalTab('t1')?.title).toBe('Renamed')
        expect(stores.view.getTerminalTab('t1')?.ptyTitle).toBe('')
        expect(stores.metadata.get('t1')?.title).toBeUndefined()
        expect(stores.metadata.get('t1')?.ptyTitle).toBe('zsh')
        expect(stores.view.getAgentTab('a2')).toBe(siblingBefore)

        const err = new Error('offline')
        rpc.reject(err)
        await settle()

        // Rejection clears the overlay automatically: tabView falls back to metadata with ptyTitle intact.
        expect(stores.view.getTerminalTab('t1')?.title).toBeUndefined()
        expect(stores.view.getTerminalTab('t1')?.ptyTitle).toBe('zsh')
        expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to rename terminal', err)
      }
      finally {
        dispose()
      }
    })
  })

  it('preserves a newer queued rename when an earlier agent rename is rejected', async () => {
    workerMetaSync.applyAuthoritative('worker-1', {
      agentTitle: { agentId: 'a1', title: 'Initial' },
    }, 0n)
    const firstRpc = deferred<{ title: string }>()
    const secondRpc = deferred<{ title: string }>()
    mockRenameAgent
      .mockReturnValueOnce(firstRpc.promise)
      .mockReturnValueOnce(secondRpc.promise)

    const tab = agentTab({ title: 'Initial' })
    const d = deps(tab)

    renameTab(d, tab, 'First')
    renameTab(d, { ...tab, title: 'First' }, 'Second')
    await settle()

    firstRpc.reject(new ChannelError('rpc', 'invalid', { code: Code.InvalidArgument }))
    await settle()

    expect(workerMetaSync.pendingAgentTitle('worker-1', 'a1')).toBe('Second')
    expect(workerMetaSync.speculativeAgentTitle('worker-1', 'a1')).toBe('Second')
    expect(d.patch).not.toHaveBeenCalled()

    secondRpc.resolve({ title: 'Second' })
    await settle()
    expect(d.patch).toHaveBeenCalledExactlyOnceWith('a1', { title: 'Second' })
    expect(mockRenameAgent).toHaveBeenNthCalledWith(2, 'worker-1', {
      agentId: 'a1',
      title: 'Second',
      clientId: laneClientId('worker-meta'),
      clientSeq: 2n,
    })
  })

  it('suppresses stale Option 1b echoes until ackedClientSeq catches up (zero echo flicker)', async () => {
    workerMetaSync.applyAuthoritative('worker-1', {
      agentTitle: { agentId: 'a1', title: 'Old Title' },
    }, 0n)
    const rpc = deferred<{ title: string }>()
    mockRenameAgent.mockReturnValueOnce(rpc.promise)

    const tab = agentTab({ title: 'Old Title' })
    const d = deps(tab)
    renameTab(d, tab, 'New Title')

    // Stale push arrives before ackedClientSeq catches up: speculative stays 'New Title'.
    const whileInFlight = workerMetaSync.applyAuthoritative('worker-1', {
      agentTitle: { agentId: 'a1', title: 'Old Title' },
    }, 0n)
    expect(whileInFlight.agentTitles.a1).toBe('New Title')

    // RPC resolves, still awaiting stream ack: stale echo with ackedClientSeq=0 still suppressed.
    rpc.resolve({ title: 'New Title' })
    await settle()
    const whileAwaitingAck = workerMetaSync.applyAuthoritative('worker-1', {
      agentTitle: { agentId: 'a1', title: 'Old Title' },
    }, 0n)
    expect(whileAwaitingAck.agentTitles.a1).toBe('New Title')

    // Stream delivers authoritative update with ackedClientSeq=1: pending entry clears cleanly.
    const afterAck = workerMetaSync.applyAuthoritative('worker-1', {
      agentTitle: { agentId: 'a1', title: 'New Title' },
    }, 1n)
    expect(afterAck.agentTitles.a1).toBe('New Title')
    expect(workerMetaSync.engineFor('worker-1').pendingCount()).toBe(0)
  })

  it('does not patch metadata or warn when the active storage account changes before settlement', async () => {
    setStorageAccountForTests('acct-1')
    const rpc = deferred<{ title: string }>()
    mockRenameAgent.mockReturnValueOnce(rpc.promise)
    const tab = agentTab({ title: 'Old' })
    const d = deps(tab)

    renameTab(d, tab, 'New')
    expect(workerMetaSync.pendingAgentTitle('worker-1', 'a1')).toBe('New')
    expect(d.patch).not.toHaveBeenCalled()

    setStorageAccountForTests('acct-2')
    expect(workerMetaSync.pendingAgentTitle('worker-1', 'a1')).toBeUndefined()
    rpc.reject(new Error('offline'))
    await settle()

    expect(d.patch).not.toHaveBeenCalled()
    expect(mockShowWarnToast).not.toHaveBeenCalled()
  })

  it('does not leak an empty-key SyncEngine or send RPC when workerId is missing', async () => {
    const tab = agentTab({ workerId: '' })
    const d = deps(tab)

    renameTab(d, tab, 'Orphan Name')
    await settle()

    expect(d.patch).not.toHaveBeenCalled()
    expect(mockRenameAgent).not.toHaveBeenCalled()
    expect(workerMetaSync.getEngine('')).toBeUndefined()
  })
})
