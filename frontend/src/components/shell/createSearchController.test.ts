import type { SearchControllerDeps } from './createSearchController'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ReviewCommentAnchorSchema, ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import {
  ArtifactHitTargetSchema,
  AutomationHitTargetSchema,
  ChatHitTargetSchema,
  CodeHitTargetSchema,
  MemoryHitTargetSchema,
  ReviewHitTargetSchema,
  SearchDomain,
  SearchHitSchema,
  SearchSourceLocatorSchema,
  SearchTextSegmentSchema,
} from '~/generated/proto/leapmux/v1/search_pb'
import { createSearchStore } from '~/stores/search.store'
import { createSearchController } from './createSearchController'
import { createPendingSearchJumps } from './searchHitTargets'

function makeTab(id: string, workerId: string, workingDir?: string): Tab {
  return {
    id,
    type: TabType.AGENT,
    title: id,
    workerId,
    workingDir,
  } as Tab
}

function setupController(overrides: Partial<SearchControllerDeps> = {}) {
  let accountEndListener: (() => void) | undefined
  let dispose!: () => void
  let controller!: ReturnType<typeof createSearchController>
  let store!: ReturnType<typeof createSearchStore>
  let pendingJumps!: ReturnType<typeof createPendingSearchJumps>

  const mocks = {
    loadArchivedWorkspaceOfTab: vi.fn(async () => undefined as string | undefined),
    locateTabOnHub: vi.fn(async () => undefined as string | undefined),
    revealTab: vi.fn(),
    revealChatTarget: vi.fn(async () => {}),
    openFile: vi.fn(),
    openArtifactGroup: vi.fn(),
    openArtifact: vi.fn(),
    openMemory: vi.fn(),
    showWorkspace: vi.fn(),
    jumpToDraftComment: vi.fn(),
    openDraftsDrawer: vi.fn(),
    findAutomation: vi.fn(),
    openAutomationRuns: vi.fn(),
    editAutomation: vi.fn(),
    closeOverview: vi.fn(),
  }

  createRoot((d) => {
    dispose = d
    store = createSearchStore({ debounceMs: 0 })
    pendingJumps = createPendingSearchJumps()
    controller = createSearchController({
      searchStore: store,
      pendingSearchJumps: pendingJumps,
      isMobileLayout: () => false,
      activeWorkspaceId: () => 'ws-1',
      getLocalActiveWorkingDir: () => '/repo/active',
      workers: () => [
        { id: 'w-on', online: true },
        { id: 'w-off', online: false },
      ],
      getWorkerName: id => (id === 'w-on' ? 'Mac Studio' : undefined),
      allTabs: () => [makeTab('ag-open', 'w-on', '/repo/a')],
      tabsForWorkspace: () => [
        makeTab('ag-open', 'w-on', '/repo/a'),
        makeTab('ag-dup', 'w-on', '/repo/a'),
        makeTab('ag-b', 'w-on', '/repo/b'),
      ],
      resolveArtifactTargetTileId: () => 'tile-1',
      allDraftComments: () => [],
      onAccountEnd: (fn) => {
        accountEndListener = fn
        return () => {
          accountEndListener = undefined
        }
      },
      ...mocks,
      ...overrides,
    })
  })

  return {
    controller,
    store,
    pendingJumps,
    mocks,
    triggerAccountEnd: () => accountEndListener?.(),
    dispose,
  }
}

describe('createSearchController (DESIGN-16)', () => {
  it('steps through the active tab using its own query and returns to quick search on close', async () => {
    const { controller, store, mocks, dispose } = setupController({ activeTabId: () => 'search' })
    createRoot((end) => {
      try {
        const tab = createSearchStore({ seed: { ...store.snapshot(), rawQuery: 'local' } })
        const hit = create(SearchHitSchema, {
          domain: SearchDomain.CHAT,
          workerId: 'w-on',
          target: { case: 'chat', value: create(ChatHitTargetSchema, { agentId: 'ag-open', seq: 4n, messageId: 'message' }) },
        })
        vi.spyOn(tab, 'stepNextResult').mockReturnValue(hit)
        vi.spyOn(tab, 'stepPreviousResult').mockReturnValue(hit)
        vi.spyOn(store, 'stepNextResult')
        controller.registerTab('search', tab)
        controller.stepNextResult()
        controller.stepPreviousResult()
        expect(store.stepNextResult).not.toHaveBeenCalled()
      }
      finally {
        end()
      }
    })
    try {
      await vi.waitFor(() => expect(mocks.revealChatTarget).toHaveBeenCalledTimes(2))
      expect(mocks.revealChatTarget).toHaveBeenCalledWith(expect.objectContaining({ query: 'local', navigationCause: 'cycle' }))
      controller.stepNextResult()
      expect(store.stepNextResult).toHaveBeenCalledOnce()
    }
    finally {
      dispose()
    }
  })

  it('computes runtime search context and deduplicated workspace roots per online Worker', () => {
    const { controller, dispose } = setupController()
    try {
      const ctx = controller.readSearchContext()
      expect(ctx.activeWorkspaceId).toBe('ws-1')
      expect(ctx.activeWorkingDir).toBe('/repo/active')
      expect(ctx.onlineWorkerIds).toEqual(['w-on'])
      expect(ctx.offlineWorkerIds).toEqual(['w-off'])
      expect(ctx.workspaceRootsByWorker.get('w-on')).toEqual(['/repo/a', '/repo/b'])
      expect(controller.workerOptions()).toEqual([
        { id: 'w-on', label: 'Mac Studio' },
        { id: 'w-off', label: 'w-off' },
      ])
    }
    finally {
      dispose()
    }
  })

  it('resolves open, archived, and failover successor tabs via resolveTabForSearch', async () => {
    const tabs: Tab[] = [makeTab('ag-open', 'w-on', '/repo/a')]
    const { controller, mocks, dispose } = setupController({
      allTabs: () => tabs,
      loadArchivedWorkspaceOfTab: vi.fn(async (tabId: string) => {
        if (tabId === 'ag-arch') {
          tabs.push(makeTab('ag-arch', 'w-on', '/repo/arch'))
          return 'ag-arch'
        }
        return undefined
      }),
      locateTabOnHub: vi.fn(async (tabId: string) => {
        if (tabId === 'ag-old') {
          tabs.push(makeTab('ag-succ', 'w-on', '/repo/succ'))
          return 'ag-succ'
        }
        return undefined
      }),
    })
    try {
      expect((await controller.resolveTabForSearch('ag-open'))?.id).toBe('ag-open')
      expect((await controller.resolveTabForSearch('ag-arch'))?.id).toBe('ag-arch')
      expect((await controller.resolveTabForSearch('ag-old'))?.id).toBe('ag-succ')
      expect(await controller.resolveTabForSearch('ag-missing')).toBeUndefined()
      expect(mocks.closeOverview).not.toHaveBeenCalled()
    }
    finally {
      dispose()
    }
  })

  it('shows a message of an earlier attempt over the tab that the Hub finds for it', async () => {
    const live = makeTab('ag-now', 'w-on', '/repo/now')
    const { controller, mocks, dispose } = setupController({
      allTabs: () => [live],
      locateTabOnHub: async id => (id === 'ag-before' ? 'ag-now' : undefined),
    })
    try {
      const tab = await controller.resolveTabForSearch('ag-before')
      controller.showAttemptMessage(tab, { agentId: 'ag-before', workerId: 'w-on', targetSeq: 7n, targetMessageId: 'm7' })
      expect(mocks.revealTab).toHaveBeenCalledExactlyOnceWith(live)
      expect(controller.previousAttempt()).toEqual({
        agentId: 'ag-before',
        workerId: 'w-on',
        targetSeq: 7n,
        targetMessageId: 'm7',
        agentTitle: 'ag-now',
        workingDir: '/repo/now',
      })
    }
    finally {
      dispose()
    }
  })

  it('opens live chat, historical failover attempt, and ignores closed chat without successor', async () => {
    const tabs: Tab[] = [
      makeTab('ag-live', 'w-on', '/repo/live'),
      makeTab('ag-succ', 'w-on', '/repo/succ'),
    ]
    const { controller, store, mocks, triggerAccountEnd, dispose } = setupController({
      allTabs: () => tabs,
      locateTabOnHub: vi.fn(async (id: string) => (id === 'ag-prev' ? 'ag-succ' : undefined)),
    })
    try {
      store.setRawQuery('type:chat needle')

      // Closed chat without live successor stays no-op.
      controller.handleOpenHit(create(SearchHitSchema, {
        domain: SearchDomain.CHAT,
        hitId: 'chat:closed',
        workerId: 'w-on',
        isClosed: true,
        target: { case: 'chat', value: create(ChatHitTargetSchema, { agentId: 'ag-dead', seq: 1n }) },
      }))
      await Promise.resolve()
      expect(mocks.revealChatTarget).not.toHaveBeenCalled()
      expect(controller.previousAttempt()).toBeUndefined()

      // Live open chat delegates to revealChatTarget with stripped highlight query + partField.
      controller.handleOpenHit(create(SearchHitSchema, {
        domain: SearchDomain.CHAT,
        hitId: 'chat:live',
        workerId: 'w-on',
        locator: create(SearchSourceLocatorSchema, { partId: 'p-1' }),
        target: {
          case: 'chat',
          value: create(ChatHitTargetSchema, {
            agentId: 'ag-live',
            messageId: 'm-1',
            seq: 5n,
            partField: 'thinking',
          }),
        },
      }))
      await vi.waitFor(() => {
        expect(mocks.revealChatTarget).toHaveBeenCalledWith(expect.objectContaining({
          workerId: 'w-on',
          agentId: 'ag-live',
          seq: 5n,
          partId: 'p-1',
          partField: 'thinking',
          query: 'needle',
        }))
      })

      // Historical attempt reveals live tab and sets previousAttempt, then accountEnd clears it.
      controller.handleOpenHit(create(SearchHitSchema, {
        domain: SearchDomain.CHAT,
        hitId: 'chat:hist',
        workerId: 'w-on',
        locator: create(SearchSourceLocatorSchema, { partId: 'p-2' }),
        target: {
          case: 'chat',
          value: create(ChatHitTargetSchema, {
            agentId: 'ag-old-attempt',
            liveAgentId: 'ag-live',
            messageId: 'm-old',
            seq: 2n,
            partField: 'tool_output',
            isHistoricalAttempt: true,
          }),
        },
      }))
      await vi.waitFor(() => {
        expect(controller.previousAttempt()?.agentId).toBe('ag-old-attempt')
        expect(controller.previousAttempt()?.targetPartField).toBe('tool_output')
        expect(controller.previousAttempt()?.workingDir).toBe('/repo/live')
      })
      expect(mocks.revealTab).toHaveBeenCalled()

      triggerAccountEnd()
      expect(controller.previousAttempt()).toBeUndefined()
    }
    finally {
      dispose()
    }
  })

  it('dispatches code, artifact, memory, review (existing/synthesized/drawer), and automation hits', () => {
    const existingDraft = {
      workerId: 'w-on',
      comment: create(ReviewDraftCommentSchema, { id: 'c-existing', body: 'existing' }),
    }
    const { controller, store, pendingJumps, mocks, dispose } = setupController({
      allDraftComments: () => [existingDraft],
      findAutomation: vi.fn((id: string) => (id === 'auto-1'
        ? { workerId: 'w-on', automation: { name: 'Nightly', workspaceId: 'ws-2' } }
        : undefined)),
    })
    try {
      store.setRawQuery('retry')

      // Code hit sets pending fileSearchWindow and opens file.
      controller.handleOpenHit(create(SearchHitSchema, {
        domain: SearchDomain.CODE,
        hitId: 'code:1',
        workerId: 'w-on',
        locator: create(SearchSourceLocatorSchema, { line: 42, startByte: 100n, endByte: 105n }),
        target: {
          case: 'code',
          value: create(CodeHitTargetSchema, { rootPath: '/repo', relPath: 'src/a.ts', absPath: '/repo/src/a.ts' }),
        },
      }))
      expect(pendingJumps.fileSearchWindow.active()?.targetLine).toBe(42)
      expect(mocks.openFile).toHaveBeenCalledTimes(1)

      // Artifact revision sets artifactSearchQuery and calls openArtifact; group calls openArtifactGroup.
      controller.handleOpenHit(create(SearchHitSchema, {
        domain: SearchDomain.ARTIFACT,
        hitId: 'art:1',
        workerId: 'w-on',
        title: 'Plan',
        target: {
          case: 'artifact',
          value: create(ArtifactHitTargetSchema, { artifactId: 'a-1', revisionId: 'r-1' }),
        },
      }))
      expect(pendingJumps.artifactSearchQuery.active()?.artifactId).toBe('a-1')
      expect(mocks.openArtifact).toHaveBeenCalledTimes(1)

      controller.handleOpenHit(create(SearchHitSchema, {
        domain: SearchDomain.ARTIFACT,
        hitId: 'art:grp',
        workerId: 'w-on',
        title: 'Group',
        target: {
          case: 'artifact',
          value: create(ArtifactHitTargetSchema, { isGroup: true, groupId: 'g-1' }),
        },
      }))
      expect(mocks.openArtifactGroup).toHaveBeenCalledTimes(1)

      // A Memory hit opens the matching entry.
      controller.handleOpenHit(create(SearchHitSchema, {
        domain: SearchDomain.MEMORY,
        hitId: 'mem:1',
        workerId: 'w-on',
        target: { case: 'memory', value: create(MemoryHitTargetSchema, { entryId: 'e-1', level: 'user' }) },
      }))
      expect(mocks.openMemory).toHaveBeenCalledTimes(1)

      // Review hits: existing draft -> synthesized anchor -> fallback drawer.
      controller.handleOpenHit(create(SearchHitSchema, {
        domain: SearchDomain.REVIEW,
        hitId: 'rev:1',
        workerId: 'w-on',
        target: { case: 'review', value: create(ReviewHitTargetSchema, { commentId: 'c-existing', workspaceId: 'ws-2' }) },
      }))
      expect(mocks.showWorkspace).toHaveBeenCalledWith('ws-2')
      expect(mocks.jumpToDraftComment).toHaveBeenCalledWith(existingDraft)

      controller.handleOpenHit(create(SearchHitSchema, {
        domain: SearchDomain.REVIEW,
        hitId: 'rev:2',
        workerId: 'w-on',
        snippet: [create(SearchTextSegmentSchema, { text: 'fix me', matched: true })],
        target: {
          case: 'review',
          value: create(ReviewHitTargetSchema, {
            commentId: 'c-synth',
            workspaceId: 'ws-1',
            anchor: create(ReviewCommentAnchorSchema, {}),
          }),
        },
      }))
      expect(mocks.jumpToDraftComment).toHaveBeenCalledTimes(2)

      controller.handleOpenHit(create(SearchHitSchema, {
        domain: SearchDomain.REVIEW,
        hitId: 'rev:3',
        workerId: 'w-on',
        target: { case: 'review', value: create(ReviewHitTargetSchema, { commentId: 'c-no-anchor' }) },
      }))
      expect(mocks.openDraftsDrawer).toHaveBeenCalledTimes(1)

      // Automation hits: run vs edit definition.
      controller.handleOpenHit(create(SearchHitSchema, {
        domain: SearchDomain.AUTOMATION,
        hitId: 'auto:run',
        workerId: 'w-on',
        title: 'Run 1',
        target: { case: 'automation', value: create(AutomationHitTargetSchema, { automationId: 'auto-1', runId: 'run-1', isRun: true }) },
      }))
      expect(mocks.openAutomationRuns).toHaveBeenCalledWith(expect.objectContaining({ automationId: 'auto-1', name: 'Nightly' }))

      controller.handleOpenHit(create(SearchHitSchema, {
        domain: SearchDomain.AUTOMATION,
        hitId: 'auto:def',
        workerId: 'w-on',
        title: 'Nightly',
        target: { case: 'automation', value: create(AutomationHitTargetSchema, { automationId: 'auto-1' }) },
      }))
      expect(mocks.editAutomation).toHaveBeenCalledWith(expect.objectContaining({ automationId: 'auto-1' }))
    }
    finally {
      dispose()
    }
  })

  it('opens mobile surface on mobile layout and dialog surface on desktop', () => {
    let mobile = false
    const { controller, store, dispose } = setupController({ isMobileLayout: () => mobile })
    try {
      controller.openGlobalSearch('hello')
      expect(store.dialogOpen()).toBe(true)
      expect(store.mobileOpen()).toBe(false)

      mobile = true
      controller.openGlobalSearch('world')
      expect(store.mobileOpen()).toBe(true)
      expect(store.dialogOpen()).toBe(false)
    }
    finally {
      dispose()
    }
  })

  it('captures departing history, passes arrival lineRange for open files, and coalesces F4/Shift+F4 stepping via cycle cause', async () => {
    const captureDeparting = vi.fn()
    const causes: Array<'visit' | 'cycle'> = []
    const withCauseSpy = vi.fn((cause: 'visit' | 'cycle') => {
      causes.push(cause)
    })
    const withArrivalSubLocationSpy = vi.fn()
    const openFileTab = {
      id: 'file-1',
      type: TabType.FILE,
      title: 'index.ts',
      workerId: 'w-on',
      filePath: '/repo/index.ts',
    } as Tab
    const { controller, store, mocks, dispose } = setupController({
      allTabs: () => [makeTab('ag-live', 'w-on', '/repo'), openFileTab],
      navigationHistory: {
        captureDeparting,
        withCause: <T>(cause: 'visit' | 'cycle', fn: () => T): T => {
          withCauseSpy(cause)
          return fn()
        },
        withArrivalSubLocation: <T>(tab: Tab, sub: unknown, fn: () => T): T => {
          withArrivalSubLocationSpy(tab, sub, fn)
          return fn()
        },
      },
    })
    try {
      const codeHit = create(SearchHitSchema, {
        domain: SearchDomain.CODE,
        hitId: 'code:1',
        workerId: 'w-on',
        locator: create(SearchSourceLocatorSchema, { line: 42, startByte: 100n, endByte: 110n }),
        target: {
          case: 'code',
          value: create(CodeHitTargetSchema, { absPath: '/repo/index.ts', rootPath: '/repo', relPath: 'index.ts' }),
        },
      })
      const chatHit = create(SearchHitSchema, {
        domain: SearchDomain.CHAT,
        hitId: 'chat:1',
        workerId: 'w-on',
        target: {
          case: 'chat',
          value: create(ChatHitTargetSchema, { agentId: 'ag-live', seq: 9n, messageId: 'm-9' }),
        },
      })

      // Direct open calls captureDeparting + withArrivalSubLocation (with lineRange) for code hit.
      controller.handleOpenHit(codeHit)
      expect(captureDeparting).toHaveBeenCalledTimes(1)
      expect(withArrivalSubLocationSpy).toHaveBeenCalledWith(
        openFileTab,
        {
          kind: 'file',
          filePath: '/repo/index.ts',
          lineRange: { startLine: 42, endLine: 42 },
          fragment: 'L42',
        },
        expect.any(Function),
      )
      expect(withCauseSpy).not.toHaveBeenCalled()

      // F4 / Shift+F4 stepping runs inside withCause('cycle') and forwards navigationCause: 'cycle' for async chat hits.
      vi.spyOn(store, 'stepNextResult').mockReturnValueOnce(codeHit).mockReturnValueOnce(chatHit)
      vi.spyOn(store, 'stepPreviousResult').mockReturnValueOnce(codeHit)

      controller.stepNextResult()
      expect(causes).toEqual(['cycle'])

      controller.stepNextResult()
      await Promise.resolve()
      expect(mocks.revealChatTarget).toHaveBeenLastCalledWith(expect.objectContaining({
        agentId: 'ag-live',
        seq: 9n,
        navigationCause: 'cycle',
      }))

      controller.stepPreviousResult()
      expect(causes).toEqual(['cycle', 'cycle'])
    }
    finally {
      dispose()
    }
  })
})
