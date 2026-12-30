import type { WorkspaceCreationRequest } from './useWorkspaceCreation'
import type { CheckoutPlace } from '~/components/workspace/workspaceTabTree.model'
import type { LayoutCommand } from '~/generated/proto/leapmux/v1/layout_pb'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as toast from '~/components/common/Toast'
import { setTabSortOrder } from '~/components/workspace/workspaceListState'
import { createWorkspaceTabOrder } from '~/components/workspace/workspaceTabOrder'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { LayoutCommandCommittedSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { SectionItemSchema, SectionSchema, SectionType } from '~/generated/proto/leapmux/v1/section_pb'
import { UserSyncBootstrapSchema } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { setStorageAccountForTests, storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { setLayoutBridge } from '~/lib/layout'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { createSectionStore } from '~/stores/section.store'
import { deferred, settle } from '~/test-support/async'
import { addTestTab, installTestLayoutBridge, seedWorkspace } from '~/test-support/layoutBridge'
import { createTestTabStores } from '~/test-support/tabStores'
import { useCheckoutTabMove } from './useCheckoutTabMove'
import { useLayoutRuntime } from './useLayoutRuntime'

const { getGitInfo, listGitBranchChanges } = vi.hoisted(() => ({
  getGitInfo: vi.fn<(workerId: string, request: { path: string }) => Promise<{ repoRoot: string, attachedBranch: string }>>(),
  listGitBranchChanges: vi.fn<(workerId: string, request: { path: string, baseRef: string }) => Promise<{ baseRef: string }>>(),
}))

vi.mock('~/api/workerRpc', async importOriginal => ({
  ...await importOriginal<typeof import('~/api/workerRpc')>(),
  workerGit: { getGitInfo, listGitBranchChanges },
}))

const SOURCE = 'ws-source'
const NEW_TILE = 'tile-new'

function setup() {
  const harness = installTestLayoutBridge({ workspaceId: SOURCE, rootTileId: 'tile-source' })
  const stores = createTestTabStores(SOURCE)
  const repoGitStore = createRepoGitStore()
  for (const [toplevel, branch, isWorktree] of [['/src/leapmux', 'main', false], ['/src/leapmux-fix', 'fix-login', true]] as const)
    repoGitStore.upsert(repoKey('w1', toplevel), { workerId: 'w1', toplevel, branch, isWorktree })

  let position = 0
  const add = (id: string, gitToplevel: string, parentTabId = '') => {
    addTestTab({ type: TabType.AGENT, id, tileId: 'tile-source', position: `p${position++}`, workerId: 'w1', parentTabId })
    stores.metadata.patch(id, { gitToplevel, workingDir: gitToplevel })
  }
  add('other', '/src/leapmux')
  add('root', '/src/leapmux-fix')
  add('child', '/src/leapmux-fix', 'root')
  add('grandchild', '/src/leapmux-fix', 'child')
  add('second', '/src/leapmux-fix')

  const sectionStore = createSectionStore()
  sectionStore.setSections([create(SectionSchema, { id: 'in-progress', sectionType: SectionType.WORKSPACES_IN_PROGRESS })])
  sectionStore.setItems([create(SectionItemSchema, { workspaceId: SOURCE, sectionId: 'in-progress', position: 'n' })])

  const requests: WorkspaceCreationRequest[] = []
  const createWorkspace = vi.fn(async (request: WorkspaceCreationRequest) => {
    requests.push(request)
    seedWorkspace(harness, request.workspaceId, NEW_TILE)
    return request.workspaceId
  })
  const waitForFirstTile = vi.fn(async (): Promise<string | undefined> => NEW_TILE)
  const selectWorkspace = vi.fn()
  const { tree } = createWorkspaceTabOrder({
    workspaceId: SOURCE,
    repoGitStore,
    get tabs() { return stores.view.forWorkspace(SOURCE) },
  })
  const { moveCheckout } = useCheckoutTabMove({
    creation: { createWorkspace, waitForFirstTile },
    sectionStore,
    view: stores.view,
    selection: stores.selection,
    tree: () => tree(),
    layoutStore: stores.layoutStore,
    focusTile: vi.fn(),
    selectWorkspace,
  })
  const place = (toplevel = '/src/leapmux-fix') => tree().places.find((p): p is CheckoutPlace => p.kind === 'checkout' && p.gitToplevel === toplevel)!
  /** The tabs of a workspace, each with its parent. */
  const tabsOf = (workspaceId: string) => Object.fromEntries(stores.view.forWorkspace(workspaceId).map(tab => [tab.id, tab.parentTabId ?? '']))
  return { harness, stores, sectionStore, requests, createWorkspace, waitForFirstTile, selectWorkspace, moveCheckout, place, tabsOf, add, repoGitStore }
}

/** The tabs of the workspaces change on another device. */
function closeTabs(h: ReturnType<typeof setup>, ...ids: string[]) {
  h.harness.mutateConfirmed(state => ({
    ...state,
    tabs: Object.fromEntries(Object.entries(state.tabs)
      .filter(([id]) => !ids.includes(id))
      .map(([id, tab]) => [id, ids.includes(tab.parentTabId)
        ? { ...tab, parentTabId: '' }
        : tab])),
  }))
}

/** Refuse, or lose the answer of, the move of these tabs. */
function failMoves(h: ReturnType<typeof setup>, outcomes: Record<string, 'rejected' | 'unknown'>) {
  h.harness.onCommit = (cmd: LayoutCommand) => {
    const outcome = cmd.kind.case === 'moveTab'
      ? outcomes[cmd.kind.value.tab!.tabId]
      : undefined
    if (outcome === 'rejected')
      return { kind: 'rejected', reason: new Error('refused') }
    if (outcome === 'unknown')
      return { kind: 'unknown', idempotencyKey: 'k' }
    return { kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: h.harness.confirmedState.rev + 1n }) }
  }
}

describe('useCheckoutTabMove', () => {
  beforeEach(() => {
    getGitInfo.mockReset().mockImplementation(async (_workerId, { path }) => ({
      repoRoot: '/src/leapmux',
      attachedBranch: path === '/src/leapmux'
        ? 'main'
        : 'fix-login',
    }))
    listGitBranchChanges.mockReset().mockResolvedValue({ baseRef: 'origin/main' })
  })
  afterEach(() => {
    vi.restoreAllMocks()
    setLayoutBridge(null)
  })

  it('moves the tabs of the checkout with their children, and opens the new workspace', () => createRoot(async (dispose) => {
    const warn = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const h = setup()
    const created = await h.moveCheckout(SOURCE, h.place(), 'open')
    expect(created).toBe(h.requests[0]!.workspaceId)
    expect(h.requests).toEqual([{ workspaceId: created, title: 'fix-login', workerId: 'w1', sectionId: 'in-progress' }])
    expect(h.tabsOf(created!)).toEqual({ root: '', child: 'root', grandchild: 'child', second: '' })
    expect(h.tabsOf(SOURCE)).toEqual({ other: '' })
    expect(h.selectWorkspace).toHaveBeenCalledExactlyOnceWith(created)
    expect(warn).not.toHaveBeenCalled()
    dispose()
  }))

  it.each(['moveTab', 'setTabParent'] as const)('reports uncertainty after a committed %s loses its reply', operation => createRoot(async (dispose) => {
    const warn = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const h = setup()
    const attempted: string[] = []
    h.harness.onCommit = (cmd) => {
      const kind = cmd.kind
      if (kind.case === 'moveTab')
        attempted.push(kind.value.tab!.tabId)
      if (kind.case === operation && kind.value.tab!.tabId === (operation === 'moveTab' ? 'root' : 'child')) {
        h.harness.applyRemoteCommand(cmd)
        return { kind: 'unknown', idempotencyKey: 'lost' }
      }
      return { kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: h.harness.confirmedState.rev + 1n }) }
    }
    expect.soft(await h.moveCheckout(SOURCE, h.place(), 'leave')).toBeUndefined()
    const destination = h.requests[0]!.workspaceId
    expect(h.tabsOf(destination)).toMatchObject({ root: '', second: '' })
    if (operation === 'moveTab') {
      expect(attempted).toEqual(['root', 'second'])
    }
    else {
      expect(attempted).toEqual(['root', 'child', 'second'])
      expect(h.tabsOf(destination).child).toBe('root')
      expect(h.tabsOf(SOURCE).grandchild).toBe('')
    }
    expect.soft(h.selectWorkspace).toHaveBeenCalledExactlyOnceWith(destination)
    expect(warn).toHaveBeenCalledExactlyOnceWith('The Hub did not confirm every move or parent change. Check both workspaces.')
    dispose()
  }))

  it('keeps the detached revision captured before the child move returns', () => createRoot(async (dispose) => {
    const h = setup()
    const warn = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    h.harness.onCommit = (cmd) => {
      if (cmd.kind.case === 'moveTab' && cmd.kind.value.tab?.tabId === 'child') {
        h.harness.ackPending()
        // A peer attaches the child and detaches it again before local restoration.
        h.harness.mutateConfirmed((state) => {
          const child = state.tabs.child!
          return { ...state, tabs: { ...state.tabs, child: { ...child, parentRev: child.parentRev + 2n } } }
        })
      }
      return { kind: 'committed', value: create(LayoutCommandCommittedSchema) }
    }
    expect(await h.moveCheckout(SOURCE, h.place(), 'leave')).toBeUndefined()
    expect(h.harness.submittedCommands.some(cmd => cmd.kind.case === 'setTabParent' && cmd.kind.value.tab?.tabId === 'child')).toBe(false)
    expect(h.tabsOf(h.requests[0]!.workspaceId)).toMatchObject({ child: '', second: '' })
    expect(warn).toHaveBeenCalledExactlyOnceWith('Could not restore 1 parent link.')
    dispose()
  }))

  it('follows the shared title sort and preserves native descendants', () => createRoot(async (dispose) => {
    const h = setup()
    addTestTab({ id: 'native', type: TabType.AGENT, nativeRootAgentId: 'root', tileId: h.harness.rootTileId, workerId: 'w1' })
    h.stores.metadata.patch('second', { title: 'Alpha' })
    h.stores.metadata.patch('root', { title: 'Zulu' })
    setTabSortOrder({ key: 'title', direction: 'asc' })
    const dest = await h.moveCheckout(SOURCE, h.place(), 'open')
    expect(dest).toBeDefined()
    const moves = h.harness.submittedCommands.flatMap(cmd => cmd.kind.case === 'moveTab' ? [cmd.kind.value] : [])
    expect(moves[0]?.tab?.tabId).toBe('second')
    expect(moves.filter(move => move.tab?.tabId === 'native')).toHaveLength(1)
    expect(h.harness.confirmedState.tabs.native).toMatchObject({ workspaceId: dest, parentTabId: '', nativeRootAgentId: 'root' })
    expect(h.harness.submittedCommands.some(cmd => cmd.kind.case === 'setTabParent' && cmd.kind.value.tab?.tabId === 'native')).toBe(false)
    dispose()
  }))

  it.each(['empty', 'arrival', 'draft'])('moves the last floating tab with its cleanup decision (%s)', scenario => createRoot(async (dispose) => {
    const h = setup()
    const { tileId, windowId } = h.stores.floatingWindowStore.addWindow()!
    h.harness.ackPending()
    const drafts = createDraftTabStore()
    h.stores.layoutStore.drafts = drafts
    if (scenario === 'draft') {
      const draft = drafts.openDraft({ tileId, workspaceId: SOURCE })
      drafts.edit(draft.id, { prompt: 'preserved' })
    }
    addTestTab({ id: 'floating', tileId, type: TabType.AGENT, workerId: 'w1' })
    h.stores.metadata.patch('floating', { workingDir: '/src/leapmux-fix', gitToplevel: '/src/leapmux-fix' })
    h.harness.onCommit = (cmd) => {
      if (scenario === 'arrival' && cmd.kind.case === 'moveTab' && cmd.kind.value.tab?.tabId === 'floating')
        addTestTab({ id: 'peer', tileId, type: TabType.TERMINAL, workerId: 'w1' })
      return { kind: 'committed', value: create(LayoutCommandCommittedSchema) }
    }
    const dest = await h.moveCheckout(SOURCE, h.place(), 'open')
    expect(dest).toBeDefined()
    const moves = h.harness.submittedCommands.flatMap(cmd => cmd.kind.case === 'moveTab' && cmd.kind.value.tab?.tabId === 'floating' ? [cmd.kind.value] : [])
    expect(moves).toHaveLength(1)
    expect(moves[0]!.cleanup?.source.value).toBe(scenario === 'draft' ? undefined : windowId)
    expect(h.harness.submittedCommands.some(cmd => cmd.kind.case === 'closeFloatingWindow')).toBe(false)
    const state = h.harness.confirmedState
    expect(state.tabs.floating?.workspaceId).toBe(dest)
    expect(!!state.floatingWindows[windowId]).toBe(scenario !== 'empty')
    if (scenario === 'arrival')
      expect(state.tabs.peer?.tileId).toBe(tileId)
    if (scenario === 'draft')
      expect(drafts.selected(tileId)?.forms.agent.prompt).toBe('preserved')
    dispose()
  }))

  it.each(['moveTab', 'setTabParent'] as const)('stops after the account ends during %s', operation => createRoot(async (dispose) => {
    const h = setup()
    const warn = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    h.harness.onCommit = (cmd) => {
      if (cmd.kind.case === operation)
        h.sectionStore.reset()
      return { kind: 'committed', value: create(LayoutCommandCommittedSchema) }
    }
    expect(await h.moveCheckout(SOURCE, h.place(), 'open')).toBeUndefined()
    expect(h.harness.submittedCommands.at(-1)?.kind.case).toBe(operation)
    expect(h.selectWorkspace).not.toHaveBeenCalled()
    expect(warn).not.toHaveBeenCalled()
    dispose()
  }))

  it('reports one uncertain move when the retry and the recovery read fail', () => createRoot(async (dispose) => {
    const h = setup()
    closeTabs(h, 'second')
    const warn = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const userId = h.harness.userId
    setStorageAccountForTests(userId)
    const reconnect = vi.fn().mockRejectedValue(new Error('offline'))
    const executeLayoutCommands = vi.fn().mockRejectedValue(new ConnectError('lost', Code.Unavailable))
    const runtime = useLayoutRuntime({
      storageAccount: () => storageAccountFor(TEST_HUB, userId),
      getWorkspaceId: () => SOURCE,
      onAccountEnd: () => () => {},
      client: { executeLayoutCommands } as never,
      reconnect,
    })
    h.waitForFirstTile.mockImplementation(async () => {
      runtime.applySyncBootstrap(create(UserSyncBootstrapSchema, { userId }), { id: 'B'.repeat(48), state: h.harness.confirmedState })
      return NEW_TILE
    })
    expect(await h.moveCheckout(SOURCE, h.place(), 'leave')).toBeUndefined()
    expect(executeLayoutCommands).toHaveBeenCalledTimes(2)
    expect(executeLayoutCommands.mock.calls[1]).toEqual(executeLayoutCommands.mock.calls[0])
    expect(reconnect).toHaveBeenCalledOnce()
    expect(warn).toHaveBeenCalledExactlyOnceWith('The Hub did not confirm every move or parent change. Check both workspaces.')
    expect(h.selectWorkspace).toHaveBeenCalledOnce()
    dispose()
  }))

  it('skips every root with a tried descendant after an uncertain move', () => createRoot(async (dispose) => {
    const warn = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const h = setup()
    h.add('disjoint', '/src/leapmux-fix')
    const attempted: string[] = []
    h.harness.onCommit = (cmd) => {
      if (cmd.kind.case === 'moveTab') {
        const id = cmd.kind.value.tab!.tabId
        attempted.push(id)
        if (id === 'root') {
          h.harness.mutateConfirmed(state => ({
            ...state,
            tabs: { ...state.tabs, child: { ...state.tabs.child!, parentTabId: 'second', parentRev: 1n } },
          }))
          return { kind: 'unknown', idempotencyKey: 'lost' }
        }
      }
      return { kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: 2n }) }
    }
    expect(await h.moveCheckout(SOURCE, h.place(), 'leave')).toBeUndefined()
    expect(attempted).toEqual(['root', 'disjoint'])
    expect(h.tabsOf(SOURCE)).toMatchObject({ second: '', child: 'second', grandchild: 'child' })
    expect(warn).toHaveBeenCalledOnce()
    expect(warn.mock.calls[0]![0]).toMatch(/confirm/)
    dispose()
  }))

  it.each(['before root', 'before child', 'before restoration'] as const)('preserves a concurrent parent edit %s', phase => createRoot(async (dispose) => {
    vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const h = setup()
    h.add('sibling', '/src/leapmux-fix', 'root')
    h.harness.onCommit = (cmd) => {
      const kind = cmd.kind
      if ((kind.case === 'moveTab' && ((phase === 'before root' && kind.value.tab!.tabId === 'root')
        || (phase === 'before child' && kind.value.tab!.tabId === 'child')))
      || (phase === 'before restoration' && kind.case === 'setTabParent' && kind.value.tab!.tabId === 'child')) {
        h.harness.mutateConfirmed((state) => {
          const child = state.tabs.child!
          const parentTabId = phase === 'before child' ? 'other' : ''
          const parentRev = child.parentRev + (phase === 'before restoration' ? 2n : 1n)
          return { ...state, tabs: { ...state.tabs, child: { ...child, parentTabId, parentRev } } }
        })
        if (h.harness.speculativeState.tabs.child!.parentRev === h.harness.confirmedState.tabs.child!.parentRev
          && h.harness.speculativeState.tabs[kind.value.tab!.tabId]!.workspaceId === h.harness.confirmedState.tabs[kind.value.tab!.tabId]!.workspaceId) {
          return { kind: 'rejected', reason: new Error('The hierarchy changed.') }
        }
      }
      return { kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: h.harness.confirmedState.rev + 1n }) }
    }
    await h.moveCheckout(SOURCE, h.place(), 'leave')
    const moved = h.tabsOf(h.requests[0]!.workspaceId)
    expect(moved.second).toBe('')
    if (phase === 'before restoration')
      expect(moved.child).toBe('')
    else if (phase === 'before root')
      expect(h.tabsOf(SOURCE)).toMatchObject({ root: '', sibling: 'root', child: '' })
    else
      expect(h.tabsOf(SOURCE)).toMatchObject({ child: 'other', grandchild: 'child' })
    dispose()
  }))

  // testdata/checkout_title_conformance.json holds the rule. These cases test what the move asks the Worker.
  it.each([
    ['the repository of a checkout on the default branch', '/src/leapmux', { repoRoot: '/src/leapmux', attachedBranch: 'main' }, 'origin/main', 'leapmux'],
    ['the repository of a linked worktree on the default branch', '/src/leapmux-fix', { repoRoot: '/src/leapmux', attachedBranch: 'main' }, 'origin/main', 'leapmux'],
    ['the repository on a detached HEAD', '/src/leapmux-fix', { repoRoot: '/src/leapmux', attachedBranch: '' }, 'origin/main', 'leapmux'],
    ['another branch', '/src/leapmux', { repoRoot: '/src/leapmux', attachedBranch: 'feat/pkce' }, 'origin/main', 'feat/pkce'],
    ['the branch of a repository without a default base', '/src/leapmux', { repoRoot: '/src/leapmux', attachedBranch: 'main' }, undefined, 'main'],
    ['the branch that the sidebar shows when the Worker does not answer', '/src/leapmux-fix', undefined, undefined, 'fix-login'],
  ])('takes %s as the title', (_label, toplevel, info, defaultBase, title) => createRoot(async (dispose) => {
    const h = setup()
    getGitInfo.mockImplementation(async () => {
      if (!info)
        throw new ConnectError('offline', Code.Unavailable)
      return info
    })
    listGitBranchChanges.mockImplementation(async () => {
      if (!defaultBase)
        throw new ConnectError('no default base', Code.FailedPrecondition)
      return { baseRef: defaultBase }
    })
    await h.moveCheckout(SOURCE, h.place(toplevel), 'open')
    expect(h.requests[0]!.title).toBe(title)
    expect(getGitInfo).toHaveBeenCalledExactlyOnceWith('w1', { path: toplevel })
    // The base that the user chose for a review does not count.
    for (const [, request] of listGitBranchChanges.mock.calls)
      expect(request).toEqual({ path: toplevel, baseRef: '' })
    dispose()
  }))

  it('creates no workspace when the account changes before the Worker answers', () => createRoot(async (dispose) => {
    const h = setup()
    const info = deferred<{ repoRoot: string, attachedBranch: string }>()
    getGitInfo.mockReturnValue(info.promise)
    const moving = h.moveCheckout(SOURCE, h.place(), 'open')
    h.sectionStore.reset()
    info.resolve({ repoRoot: '/src/leapmux', attachedBranch: 'fix-login' })
    expect(await moving).toBeUndefined()
    expect(listGitBranchChanges).not.toHaveBeenCalled()
    expect(h.createWorkspace).not.toHaveBeenCalled()
    dispose()
  }))

  it('does not open the new workspace that the caller archives', () => createRoot(async (dispose) => {
    const h = setup()
    expect(await h.moveCheckout(SOURCE, h.place(), 'leave')).toBe(h.requests[0]!.workspaceId)
    expect(h.selectWorkspace).not.toHaveBeenCalled()
    dispose()
  }))

  it.each([
    ['one refused root', { second: 'rejected' }, '1 tab did not move.', { other: '', second: '' }],
    ['a refused parent, whose children stay with it', { root: 'rejected' }, '3 tabs did not move.', { other: '', root: '', child: 'root', grandchild: 'child' }],
    ['a refused child', { child: 'rejected' }, '2 tabs did not move.', { other: '', child: '', grandchild: 'child' }],
  ] as const)('opens the new workspace and counts the tabs that stayed after %s', (_label, outcomes, message, stayed) => createRoot(async (dispose) => {
    const warn = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const h = setup()
    failMoves(h, outcomes)
    // Undefined tells the caller not to archive.
    expect(await h.moveCheckout(SOURCE, h.place(), 'leave')).toBeUndefined()
    expect(warn).toHaveBeenCalledExactlyOnceWith(message)
    expect(h.tabsOf(SOURCE)).toEqual(stayed)
    expect(h.selectWorkspace).toHaveBeenCalledExactlyOnceWith(h.requests[0]!.workspaceId)
    dispose()
  }))

  it('keeps the parent of a moved tab whose own child stayed', () => createRoot(async (dispose) => {
    vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const h = setup()
    failMoves(h, { grandchild: 'rejected' })
    await h.moveCheckout(SOURCE, h.place(), 'leave')
    expect(h.tabsOf(SOURCE)).toEqual({ other: '', grandchild: '' })
    expect(h.tabsOf(h.requests[0]!.workspaceId)).toEqual({ root: '', child: 'root', second: '' })
    dispose()
  }))

  it('repeats an unknown create once with the same ID, then moves no tab', () => createRoot(async (dispose) => {
    const warn = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const h = setup()
    const reason = new ConnectError('lost', Code.Unavailable)
    h.createWorkspace.mockImplementation(async (request) => {
      h.requests.push(request)
      throw reason
    })
    expect(await h.moveCheckout(SOURCE, h.place(), 'open')).toBeUndefined()
    expect(h.requests).toHaveLength(2)
    expect(h.requests[1]!.workspaceId).toBe(h.requests[0]!.workspaceId)
    expect(warn).toHaveBeenCalledExactlyOnceWith('No tab moved, because the Hub did not confirm the new workspace.', reason)
    expect(Object.keys(h.tabsOf(SOURCE))).toHaveLength(5)
    expect(h.harness.submittedCommands).toEqual([])
    dispose()
  }))

  it('continues when the repeated create succeeds', () => createRoot(async (dispose) => {
    const h = setup()
    h.createWorkspace.mockRejectedValueOnce(new ConnectError('lost', Code.Unavailable))
    expect(await h.moveCheckout(SOURCE, h.place(), 'open')).toBeDefined()
    expect(h.createWorkspace).toHaveBeenCalledTimes(2)
    expect(h.createWorkspace.mock.calls[1]![0].workspaceId).toBe(h.createWorkspace.mock.calls[0]![0].workspaceId)
    dispose()
  }))

  it('does not repeat a create that the Hub refused', () => createRoot(async (dispose) => {
    const warn = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const h = setup()
    h.createWorkspace.mockRejectedValue(new ConnectError('refused', Code.FailedPrecondition))
    expect(await h.moveCheckout(SOURCE, h.place(), 'open')).toBeUndefined()
    expect(h.createWorkspace).toHaveBeenCalledOnce()
    expect(warn).toHaveBeenCalledOnce()
    dispose()
  }))

  it('never repeats the create in another account', () => createRoot(async (dispose) => {
    const warn = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const h = setup()
    h.createWorkspace.mockImplementation(async () => {
      h.sectionStore.reset()
      throw new Error('The account changed.')
    })
    expect(await h.moveCheckout(SOURCE, h.place(), 'open')).toBeUndefined()
    expect(h.createWorkspace).toHaveBeenCalledOnce()
    expect(warn).not.toHaveBeenCalled()
    dispose()
  }))

  it('moves nothing when the wait for the first tile ends without one', () => createRoot(async (dispose) => {
    const h = setup()
    h.waitForFirstTile.mockResolvedValue(undefined)
    expect(await h.moveCheckout(SOURCE, h.place(), 'open')).toBeUndefined()
    expect(h.harness.submittedCommands).toEqual([])
    dispose()
  }))

  /** Change the tabs of the checkout while the new workspace is created. */
  async function moveDuring(h: ReturnType<typeof setup>, change: () => void) {
    const tile = deferred<string>()
    h.waitForFirstTile.mockReturnValue(tile.promise)
    const moving = h.moveCheckout(SOURCE, h.place(), 'leave')
    await settle()
    change()
    tile.resolve(NEW_TILE)
    return moving
  }

  it.each<[string, (h: ReturnType<typeof setup>) => void, Record<string, string>]>([
    ['a tab that closed', h => closeTabs(h, 'second'), { root: '', child: 'root', grandchild: 'child' }],
    ['the child of a closed parent', h => closeTabs(h, 'root'), { child: '', grandchild: 'child', second: '' }],
    ['a new tab', h => h.add('new', '/src/leapmux-fix'), { root: '', child: 'root', grandchild: 'child', second: '', new: '' }],
    ['a new child', h => h.add('new', '/src/leapmux-fix', 'second'), { root: '', child: 'root', grandchild: 'child', second: '', new: 'second' }],
  ])('moves the present tabs after the wait for the new workspace: %s', (_label, change, expected) => createRoot(async (dispose) => {
    const warn = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const h = setup()
    const created = await moveDuring(h, () => change(h))
    expect(h.tabsOf(created!)).toEqual(expected)
    expect(h.tabsOf(SOURCE)).toEqual({ other: '' })
    expect(warn).not.toHaveBeenCalled()
    dispose()
  }))

  it('moves a tab also that opens while the others move', () => createRoot(async (dispose) => {
    const h = setup()
    let moves = 0
    h.harness.onCommit = (cmd: LayoutCommand) => {
      if (cmd.kind.case === 'moveTab' && ++moves === 4)
        h.add('late', '/src/leapmux-fix')
      return { kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: h.harness.confirmedState.rev + 1n }) }
    }
    const created = await h.moveCheckout(SOURCE, h.place(), 'leave')
    expect(Object.keys(h.tabsOf(created!)).sort()).toEqual(['child', 'grandchild', 'late', 'root', 'second'])
    expect(h.tabsOf(SOURCE)).toEqual({ other: '' })
    dispose()
  }))

  it('creates no workspace when every tab of the checkout closed before', () => createRoot(async (dispose) => {
    const warn = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const h = setup()
    const place = h.place()
    closeTabs(h, 'root', 'child', 'grandchild', 'second')
    expect(await h.moveCheckout(SOURCE, place, 'leave')).toBeUndefined()
    expect(h.createWorkspace).not.toHaveBeenCalled()
    expect(warn).toHaveBeenCalledExactlyOnceWith('No tab moved, because the tabs of this checkout closed.')
    dispose()
  }))

  it('resolves no workspace to archive when every tab closed during the creation', () => createRoot(async (dispose) => {
    const warn = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})
    const h = setup()
    expect(await moveDuring(h, () => closeTabs(h, 'root', 'child', 'grandchild', 'second'))).toBeUndefined()
    expect(warn).toHaveBeenCalledExactlyOnceWith('No tab moved, because the tabs of this checkout closed.')
    dispose()
  }))

  it('ignores a second click while the first move runs', () => createRoot(async (dispose) => {
    const h = setup()
    const tile = deferred<string>()
    h.waitForFirstTile.mockReturnValue(tile.promise)
    const place = h.place()
    const first = h.moveCheckout(SOURCE, place, 'open')
    expect(await h.moveCheckout(SOURCE, place, 'open')).toBeUndefined()
    tile.resolve(NEW_TILE)
    expect(await first).toBeDefined()
    expect(h.createWorkspace).toHaveBeenCalledOnce()
    dispose()
  }))
})
