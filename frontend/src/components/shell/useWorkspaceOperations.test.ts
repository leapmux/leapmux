import type { NotificationToastContent } from '~/components/common/Toast'
import type { UseWorkspaceOperationsProps } from '~/components/shell/useWorkspaceOperations'
import type { CheckoutPlace } from '~/components/workspace/workspaceTabTree.model'
import type { Section, SectionItem } from '~/generated/proto/leapmux/v1/section_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { Tab } from '~/stores/tab.types'
import type { RenameResult, WorkspaceTitlesStore } from '~/stores/workspaceTitles.store'
import { create } from '@bufbuild/protobuf'
import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { Code } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { deleteOnMachines } from '~/components/automation/automationActions'
import { provideAutomationShell } from '~/components/automation/automationShell'
import { useWorkspaceOperations } from '~/components/shell/useWorkspaceOperations'
import {
  resetWorkspaceListStateForTests,
  setSectionFilterQuery,
  setWorkspaceSortOrder,
  toggleSectionFilter,
} from '~/components/workspace/workspaceListState'
import { AutomationChangeKind } from '~/generated/proto/leapmux/v1/automation_pb'
import { TabType, WorkspaceArchiveState } from '~/generated/proto/leapmux/v1/common_pb'
import { SectionType } from '~/generated/proto/leapmux/v1/section_pb'
import { CleanupWorkspaceResponseSchema } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { DeleteWorkspaceResponseSchema, WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { KEY_WORKSPACE_MRU, localStorageClearForTests, localStorageSet, resetStorageAccountForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { laneClientId, resetTabInstanceIdForTest } from '~/lib/sync/clientId'
import { createSectionStore } from '~/stores/section.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { deferred, settle } from '~/test-support/async'
import { automationSpec } from '~/test-support/automationForm'
import { TEST_USER_ID } from '~/test-support/testAccount'
import { fakeWorkspaceTitles, setFakeTitle, titledWorkspace } from '~/test-support/workspaceTitles'
import { createWorkspaceMoves } from './useWorkspaceLoader'
import { readWorkspaceMru } from './workspaceSwitcher'

interface TabRefLike { tabType: TabType, tabId: string }
interface WorkerTabsLike { workerId: string, tabs: TabRefLike[] }
interface MoveWorkspaceRequestLike {
  workspaceId: string
  sectionId: string
  position: string
  expectedArchiveState: WorkspaceArchiveState
  clientId?: string
  clientSeq?: bigint
}

interface DeleteWorkspaceRequestLike {
  requireArchived?: boolean
  workspaceId: string
  clientId?: string
  clientSeq?: bigint
}

const mockDeleteWorkspace = vi.fn<(req: DeleteWorkspaceRequestLike) => Promise<{ workerTabs: WorkerTabsLike[] }>>()
const mockSetWorkspacePinned = vi.fn<(req: { workspaceId: string, pinned: boolean }) => Promise<unknown>>()
const mockCleanupWorkspace = vi.fn<(workerId: string, req: { tabs: TabRefLike[] }) => Promise<unknown>>()
const mockMoveWorkspace = vi.fn<(req: MoveWorkspaceRequestLike) => Promise<unknown>>()
const mockDeleteScratchFolder = vi.fn<(workerId: string, req: { scratchId: string }) => Promise<unknown>>()
const mockShowWarnToast = vi.fn()
const mockShowWarningNotificationToast = vi.fn<(content: NotificationToastContent, err?: unknown) => void>()
const mockShowStickyWarnToast = vi.fn()

vi.mock('~/api/clients', () => ({
  workspaceClient: {
    deleteWorkspace: async (req: DeleteWorkspaceRequestLike) => create(DeleteWorkspaceResponseSchema, await mockDeleteWorkspace(req)),
    setWorkspacePinned: (...args: unknown[]) => mockSetWorkspacePinned(...args as [{ workspaceId: string, pinned: boolean }]),
    // Stubbed, and its ABSENCE used to hide a bug: `moveWorkspace` threw on
    // `undefined.moveWorkspace`, the hook's own catch swallowed it into a
    // toast, and every test that moved a workspace passed for the wrong
    // reason.
    moveWorkspace: (...args: unknown[]) => mockMoveWorkspace(...args as [MoveWorkspaceRequestLike]),
  },
}))

const mockCopyText = vi.hoisted(() => vi.fn())
vi.mock('~/lib/clipboard', async importOriginal => ({
  ...await importOriginal<typeof import('~/lib/clipboard')>(),
  copyTextToClipboard: mockCopyText,
}))

const automationRpc = vi.hoisted(() => ({ changeAutomationState: vi.fn(), getAutomation: vi.fn(), saveAutomation: vi.fn() }))
vi.mock('~/api/workerRpc', () => ({
  workerAutomation: automationRpc,
  workerPrivate: {
    deleteScratchFolder: (...args: unknown[]) => mockDeleteScratchFolder(...args as [string, { scratchId: string }]),
  },
  workerTab: {
    cleanupWorkspace: (...args: unknown[]) =>
      mockCleanupWorkspace(...args as [string, { tabs: TabRefLike[] }]),
  },
}))

vi.mock('~/components/common/Toast', () => ({
  showWarnToast: (...args: unknown[]) => mockShowWarnToast(...args),
  showWarnToastWithLoggedCause: (...args: unknown[]) => mockShowWarnToast(...args),
  showWarningNotificationToast: (...args: unknown[]) => mockShowWarningNotificationToast(...args as [NotificationToastContent, unknown]),
  showStickyWarnToast: (...args: unknown[]) => mockShowStickyWarnToast(...args),
}))

interface HarnessOpts {
  onConfirmDelete?: UseWorkspaceOperationsProps['onConfirmDelete']
  titles?: WorkspaceTitlesStore
  onDeleteWorkspace?: (deletedId: string) => void
  isWorkerOnline?: (workerId: string) => boolean
}

/**
 * The smallest wiring `deleteWorkspace` needs: a section store (consulted only
 * for the post-delete "which workspace next" walk) plus the callbacks it awaits.
 *
 * Deliberately does NOT stub `deleteWorkspace` -- each test owns that, because
 * the worker/tab grouping it answers with is the input under test. There is no
 * tab accessor to configure any more: the Hub reads the tabs inside the delete
 * transaction and returns them, so the response IS the whole input.
 */
function harness(opts: HarnessOpts = {}) {
  return createRoot(dispose => ({
    dispose,
    ops: useWorkspaceOperations({
      isWorkerOnline: opts.isWorkerOnline ?? (() => true),
      titles: opts.titles ?? fakeWorkspaceTitles(),
      workspaces: () => [] as Workspace[],
      activeWorkspaceId: () => null,
      sectionStore: createSectionStore(),
      loadSections: async () => {},
      onSelectWorkspace: () => {},
      onRefreshWorkspaces: () => {},
      onDeleteWorkspace: opts.onDeleteWorkspace ?? (() => {}),
      getTabMru: () => undefined,
      getMruVersion: () => 0,
      ...(opts.onConfirmDelete !== undefined
        ? { onConfirmDelete: opts.onConfirmDelete }
        : {}),
    }),
  }))
}

/**
 * Every tab each worker was handed, as `type:id` pairs keyed by worker id.
 *
 * The TYPE is part of the key on purpose. An earlier version of this helper
 * projected it away and compared id lists only, which made the suite blind to
 * the field the Worker actually switches on: `handleCleanupWorkspace` routes on
 * tab_type and falls through to `default:` for an unrecognized one, closing
 * NOTHING. Sending the right ids with the wrong types would have passed.
 */
function cleanupCalls(): Map<string, string[]> {
  const out = new Map<string, string[]>()
  for (const [workerId, req] of mockCleanupWorkspace.mock.calls)
    out.set(workerId, req.tabs.map(t => `${TabType[t.tabType]}:${t.tabId}`))
  return out
}

describe('useWorkspaceOperations deleteWorkspace', () => {
  beforeEach(() => {
    mockDeleteWorkspace.mockReset()
    mockCleanupWorkspace.mockReset()
    mockCleanupWorkspace.mockResolvedValue(create(CleanupWorkspaceResponseSchema))
    mockShowWarnToast.mockReset()
  })

  it('hands each worker only the tabs it hosts, with their types intact', async () => {
    mockDeleteWorkspace.mockResolvedValue({
      workerTabs: [
        {
          workerId: 'w1',
          tabs: [
            { tabType: TabType.AGENT, tabId: 'a-1' },
            { tabType: TabType.TERMINAL, tabId: 't-1' },
          ],
        },
        {
          workerId: 'w2',
          tabs: [
            { tabType: TabType.FILE, tabId: 'f-2' },
          ],
        },
      ],
    })
    const h = harness()
    try {
      await h.ops.deleteWorkspace('ws-1')

      const calls = cleanupCalls()
      expect(calls.get('w1')).toEqual(['AGENT:a-1', 'TERMINAL:t-1'])
      // Tab ids are unique per user, not per worker, so a leaked id is a live
      // tab on the wrong machine that CleanupWorkspace would close.
      expect(calls.get('w2')).toEqual(['FILE:f-2'])
      expect(mockDeleteWorkspace).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ workspaceId: 'ws-1' }))
      expect(mockShowWarnToast).not.toHaveBeenCalled()
    }
    finally {
      h.dispose()
    }
  })

  /**
   * The ordering problem this design removed. The client used to snapshot the
   * tab list from its own CRDT projection BEFORE calling delete, because nothing
   * could answer afterwards. That was three bugs at once: a tab a peer opened in
   * between was missed, the accessor was optional so a caller that omitted it
   * silently asked every worker to close nothing, and the projection it read is
   * a strict SUBSET of the owned tabs, so a projection-hidden tab was
   * structurally unreachable rather than merely reclaimed late.
   *
   * Now the Hub reads the authoritative rows inside the delete transaction. The
   * assertion is that the client sends what the RESPONSE said, with no local
   * snapshot involved -- so a projection that is empty, stale, or absent cannot
   * change what gets torn down.
   */
  it('tears down exactly what the delete response named', async () => {
    mockDeleteWorkspace.mockResolvedValue({
      workerTabs: [
        {
          workerId: 'w1',
          tabs: [
            { tabType: TabType.AGENT, tabId: 'a-hidden' },
          ],
        },
      ],
    })
    const h = harness()
    try {
      await h.ops.deleteWorkspace('ws-1')
      expect(cleanupCalls().get('w1')).toEqual(['AGENT:a-hidden'])
    }
    finally {
      h.dispose()
    }
  })

  /**
   * The wire shape permits an empty group, and such a worker must still be
   * called rather than skipped: the call is a harmless no-op its orphan
   * reconciler covers, and skipping it would silently narrow the fan-out.
   */
  it('calls a worker whose tab group is empty', async () => {
    mockDeleteWorkspace.mockResolvedValue({
      workerTabs: [
        { workerId: 'w-empty', tabs: [] },
      ],
    })
    const h = harness()
    try {
      await h.ops.deleteWorkspace('ws-1')
      expect(cleanupCalls().get('w-empty')).toEqual([])
    }
    finally {
      h.dispose()
    }
  })

  it('makes no cleanup calls when the workspace held no tabs', async () => {
    mockDeleteWorkspace.mockResolvedValue({ workerTabs: [] })
    const h = harness()
    try {
      await h.ops.deleteWorkspace('ws-1')

      expect(mockDeleteWorkspace).toHaveBeenCalledWith(expect.objectContaining({ workspaceId: 'ws-1' }))
      expect(mockCleanupWorkspace).not.toHaveBeenCalled()
      expect(mockShowWarnToast).not.toHaveBeenCalled()
    }
    finally {
      h.dispose()
    }
  })

  it.each(['pendingTabs', 'failedTabs'] as const)('reports pending cleanup when a Worker returns %s', async (field) => {
    const target = { tabType: TabType.FILE, tabId: 'file-1' }
    mockDeleteWorkspace.mockResolvedValue({
      workerTabs: [
        {
          workerId: 'w1',
          tabs: [target],
        },
      ],
    })
    mockCleanupWorkspace.mockResolvedValue(create(CleanupWorkspaceResponseSchema, {
      [field]: [target],
    }))
    const onDeleteWorkspace = vi.fn()
    const h = harness({ onDeleteWorkspace })
    try {
      await h.ops.deleteWorkspace('ws-1')

      expect(onDeleteWorkspace).toHaveBeenCalledExactlyOnceWith('ws-1')
      expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Workspace deleted. Worker cleanup is pending.')
    }
    finally {
      h.dispose()
    }
  })

  /**
   * The per-worker cleanup is best effort by design: an offline worker's RPC
   * rejects, and the delete has already committed on the hub. Surfacing that as
   * "Failed to delete workspace" would be a lie, and awaiting it unguarded
   * would abort the refresh/selection work that follows.
   */
  it('completes the delete when a worker cleanup rejects', async () => {
    mockCleanupWorkspace.mockRejectedValue(new Error('worker offline'))
    mockDeleteWorkspace.mockResolvedValue({
      workerTabs: [
        {
          workerId: 'w1',
          tabs: [
            { tabType: TabType.AGENT, tabId: 'a-1' },
          ],
        },
      ],
    })
    const onDeleteWorkspace = vi.fn()
    const h = harness({ onDeleteWorkspace })
    try {
      await h.ops.deleteWorkspace('ws-1')

      expect(onDeleteWorkspace).toHaveBeenCalledExactlyOnceWith('ws-1')
      expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Workspace deleted. Worker cleanup is pending.')
    }
    finally {
      h.dispose()
    }
  })

  it('evicts the deleted workspace from MRU, notifies onDeleteWorkspace, and refreshes lists', async () => {
    setStorageAccountForTests(TEST_USER_ID)
    localStorageSet(KEY_WORKSPACE_MRU, ['ws-3', 'ws-archived', 'ws-2', 'ws-1'])
    mockDeleteWorkspace.mockResolvedValue({ workerTabs: [] })

    const onDeleteWorkspace = vi.fn()
    const onRefreshWorkspaces = vi.fn(async () => {})
    const loadSections = vi.fn(async () => {})

    const h = createRoot((dispose) => {
      const sectionStore = createSectionStore()
      sectionStore.setSections([
        section('s-progress', SectionType.WORKSPACES_IN_PROGRESS),
        section('s-archived', SectionType.WORKSPACES_ARCHIVED),
      ])
      sectionStore.setItems([
        item('ws-1', 's-progress', 'a'),
        item('ws-2', 's-progress', 'b'),
        item('ws-3', 's-progress', 'c'),
        item('ws-archived', 's-archived', 'a'),
      ])
      return {
        dispose,
        ops: useWorkspaceOperations({
          isWorkerOnline: () => true,
          titles: fakeWorkspaceTitles(),
          workspaces: () => [
            ws('ws-1'),
            ws('ws-2'),
            ws('ws-3'),
            ws('ws-archived'),
          ],
          activeWorkspaceId: () => 'ws-3',
          sectionStore,
          loadSections,
          onSelectWorkspace: () => {},
          onRefreshWorkspaces,
          onDeleteWorkspace,
          getTabMru: () => undefined,
          getMruVersion: () => 0,
        }),
      }
    })
    try {
      await h.ops.deleteWorkspace('ws-3')
      expect(onDeleteWorkspace).toHaveBeenCalledExactlyOnceWith('ws-3')
      expect(onRefreshWorkspaces).toHaveBeenCalledOnce()
      expect(loadSections).toHaveBeenCalledOnce()
      expect(readWorkspaceMru()).toEqual(['ws-archived', 'ws-2', 'ws-1'])
    }
    finally {
      h.dispose()
    }
  })

  it('completes delete cleanup without throwing when no storage account is set', async () => {
    mockDeleteWorkspace.mockResolvedValue({ workerTabs: [] })
    const onDeleteWorkspace = vi.fn()
    const onRefreshWorkspaces = vi.fn()
    resetStorageAccountForTests()

    const h = createRoot((dispose) => {
      const sectionStore = createSectionStore()
      sectionStore.setSections([
        section('s-progress', SectionType.WORKSPACES_IN_PROGRESS),
      ])
      sectionStore.setItems([
        item('ws-1', 's-progress', 'a'),
        item('ws-2', 's-progress', 'b'),
      ])
      return {
        dispose,
        ops: useWorkspaceOperations({
          isWorkerOnline: () => true,
          titles: fakeWorkspaceTitles(),
          workspaces: () => [
            ws('ws-1'),
            ws('ws-2'),
          ],
          activeWorkspaceId: () => 'ws-1',
          sectionStore,
          loadSections: async () => {},
          onSelectWorkspace: () => {},
          onRefreshWorkspaces,
          onDeleteWorkspace,
          getTabMru: () => undefined,
          getMruVersion: () => 0,
        }),
      }
    })
    try {
      await h.ops.deleteWorkspace('ws-1')
      expect(onDeleteWorkspace).toHaveBeenCalledExactlyOnceWith('ws-1')
      expect(onRefreshWorkspaces).toHaveBeenCalledOnce()
    }
    finally {
      h.dispose()
      setStorageAccountForTests(TEST_USER_ID)
    }
  })
})

// ---------------------------------------------------------------------------
// buildSectionGroups
// ---------------------------------------------------------------------------

function ws(id: string): Workspace {
  return titledWorkspace(id, id)
}

function section(id: string, sectionType: SectionType): Section {
  return { id, sectionType } as Section
}

function item(workspaceId: string, sectionId: string, position: string): SectionItem {
  return { workspaceId, sectionId, position } as SectionItem
}

/**
 * Builds the harness with a populated section store and workspace list, and
 * returns the grouped result keyed by section id.
 */
function groupsFor(workspaces: Workspace[], sections: Section[], items: SectionItem[]) {
  return createRoot((dispose) => {
    const sectionStore = createSectionStore()
    sectionStore.setSections(sections)
    sectionStore.setItems(items)
    const ops = useWorkspaceOperations({
      isWorkerOnline: () => true,
      titles: fakeWorkspaceTitles(),
      workspaces: () => workspaces,
      activeWorkspaceId: () => null,
      sectionStore,
      loadSections: async () => {},
      onSelectWorkspace: () => {},
      onRefreshWorkspaces: () => {},
      onDeleteWorkspace: () => {},
      getTabMru: () => undefined,
      getMruVersion: () => 0,
    })
    const built = ops.buildSectionGroups(sections)
    dispose()
    return new Map(built.map(g => [
      g.section.id,
      g.workspaces.map(w => w.id),
    ]))
  })
}

describe('useWorkspaceOperations buildSectionGroups', () => {
  const inProgress = section('s-progress', SectionType.WORKSPACES_IN_PROGRESS)
  const archived = section('s-archived', SectionType.WORKSPACES_ARCHIVED)

  it('combines explicit and implicit Workspaces placements without duplicating rows', () => {
    const groups = groupsFor(
      [
        ws('main'),
        ws('side'),
        ws('orphan'),
        ws('old'),
      ],
      [
        inProgress,
        archived,
      ],
      [
        item('side', '', 'a'),
        item('main', 's-progress', 'a'),
        item('old', 's-archived', 'a'),
      ],
    )
    expect([
      ...groups.keys(),
    ]).toEqual(['s-progress', 's-archived'])
    expect(groups.get('s-progress')).toEqual(['main', 'side', 'orphan'])
    expect(groups.get('s-archived')).toEqual(['old'])
  })

  it('lists each section\'s workspaces in position order', () => {
    const groups = groupsFor(
      [
        ws('w1'),
        ws('w2'),
      ],
      [inProgress, archived],
      [
        item('w2', 's-progress', 'b'),
        item('w1', 's-progress', 'a'),
      ],
    )
    expect(groups.get('s-progress')).toEqual(['w1', 'w2'])
    expect(groups.get('s-archived')).toEqual([])
  })

  it('renders a workspace once when the item table carries it twice', () => {
    // A CLI- or cross-worker-created workspace reaches the client through both
    // the CRDT projection and the lifecycle event, so the item table can hold
    // two rows for it until they reconcile. Rendering per item put two nodes
    // with the same `workspace-item-<id>` test id on screen -- a duplicated row
    // for the user and a Playwright strict-mode violation for any spec that
    // addresses the row by id.
    const groups = groupsFor(
      [
        ws('w1'),
      ],
      [inProgress],
      [
        item('w1', 's-progress', 'a'),
        item('w1', 's-progress', 'b'),
      ],
    )
    expect(groups.get('s-progress')).toEqual(['w1'])
  })

  it('renders a workspace once when it is assigned to two sections', () => {
    // Mid-move the same workspace can hold an item in both the old and the new
    // section. It must stay in ONE of them rather than appear in both.
    const groups = groupsFor(
      [
        ws('w1'),
      ],
      [inProgress, archived],
      [
        item('w1', 's-progress', 'a'),
        item('w1', 's-archived', 'a'),
      ],
    )
    const all = [
      ...groups.values(),
    ].flat()
    expect(all).toEqual(['w1'])
  })

  it('appends unassigned workspaces to the in-progress section exactly once', () => {
    const groups = groupsFor(
      [
        ws('w1'),
        ws('w2'),
      ],
      [inProgress, archived],
      [
        item('w1', 's-progress', 'a'),
      ],
    )
    expect(groups.get('s-progress')).toEqual(['w1', 'w2'])
  })

  it('does not append an unassigned workspace that a section already placed', () => {
    // `unassigned` is computed from the whole item table, so a workspace whose
    // only item lives in ARCHIVED is not unassigned -- but a workspace placed
    // by a section during this very build must not be re-appended either.
    const groups = groupsFor(
      [
        ws('w1'),
      ],
      [inProgress, archived],
      [
        item('w1', 's-archived', 'a'),
      ],
    )
    expect(groups.get('s-archived')).toEqual(['w1'])
    expect(groups.get('s-progress')).toEqual([])
  })
})

/**
 * `renameWorkspace` sends the CLEANED title, not the raw one.
 *
 * The Worker applies `validate.SanitizeName` to whatever arrives, so a raw send
 * would compare as a change although the title stays the same.
 */
describe('useWorkspaceOperations renameWorkspace', () => {
  const rename = vi.fn<WorkspaceTitlesStore['rename']>()
  const titles = () => fakeWorkspaceTitles({ rename })
  beforeEach(() => {
    rename.mockReset()
    rename.mockResolvedValue({ kind: 'renamed' })
    mockShowWarnToast.mockReset()
  })

  it('tracks loading per workspace while a rename request is in flight', async () => {
    const held = deferred<RenameResult>()
    rename.mockReturnValueOnce(held.promise)
    const h = harness({ titles: titles() })
    titledWorkspace('a', 'Old A')
    const pending = h.ops.renameWorkspace('a', 'First')
    expect(h.ops.isWorkspaceLoading('a')).toBe(true)
    expect(h.ops.isWorkspaceLoading('b')).toBe(false)
    held.resolve({ kind: 'renamed' })
    await pending
    expect(rename).toHaveBeenCalledTimes(1)
    expect(h.ops.isWorkspaceLoading('a')).toBe(false)
    h.dispose()
  })

  async function type(typed: string) {
    const h = harness({ titles: titles() })
    try {
      titledWorkspace('ws-1', 'Old')
      await h.ops.renameWorkspace('ws-1', typed)
    }
    finally {
      h.dispose()
    }
  }

  it.each([
    ['a repeated space', 'Auth  fix', 'Auth fix'],
    ['a tab', 'Auth\tfix', 'Auth fix'],
    ['surrounding whitespace', '  Auth fix  ', 'Auth fix'],
    ['a newline', 'Auth\nfix', 'Auth fix'],
    ['a no-break space', 'Auth\u00A0fix', 'Auth fix'],
    ['an invisible format character', 'Auth\u200Bfix', 'Authfix'],
    ['a control character', 'Auth\u0000fix', 'Authfix'],
  ])('sends the cleaned title when the input carries %s', async (_label, typed, stored) => {
    await type(typed)
    expect(rename).toHaveBeenCalledExactlyOnceWith('ws-1', stored, 'change-of-Old')
  })

  // The punctuation the rule now KEEPS must reach the Worker untouched, so the
  // clean does not become a second, stricter character ban on this side.
  it('sends visible punctuation unchanged', async () => {
    await type('100% of $HOME "quoted"')
    expect(rename.mock.lastCall![1]).toBe('100% of $HOME "quoted"')
  })

  it('sends nothing for the same title', async () => {
    await type(' Old ')
    expect(rename).not.toHaveBeenCalled()
  })

  // The title can change while the editor is open, and the user did not see the new one.
  it('states the title that the user saw when the editor opened', async () => {
    const h = harness({ titles: titles() })
    titledWorkspace('ws-1', 'Old')
    setFakeTitle('ws-1', { kind: 'known', title: 'Release 1.5', changeId: 'other' })
    await h.ops.renameWorkspace('ws-1', 'New', { title: 'Old', changeId: 'change-of-Old' })
    expect(rename).toHaveBeenCalledExactlyOnceWith('ws-1', 'New', 'change-of-Old')
    h.dispose()
  })

  it('gives a title to a workspace that has none', async () => {
    const h = harness({ titles: titles() })
    titledWorkspace('ws-1')
    setFakeTitle('ws-1', { kind: 'known', title: '', changeId: '' })
    await h.ops.renameWorkspace('ws-1', 'New')
    expect(rename).toHaveBeenCalledExactlyOnceWith('ws-1', 'New', '')
    h.dispose()
  })

  it.each([
    ['shows the title of the other device', 'Release 1.5', ['Another device renamed this workspace to "Release 1.5".']],
    ['says nothing when the other device chose the same title', 'New', undefined],
  ])('after an earlier rename %s', async (_label, other, toast) => {
    rename.mockResolvedValue({ kind: 'conflict', title: { kind: 'known', title: other, changeId: 'x' } })
    await type('New')
    expect(mockShowWarnToast.mock.lastCall).toEqual(toast)
  })

  it('says so when the rename fails', async () => {
    const failure = new Error('offline')
    rename.mockRejectedValue(failure)
    await type('New')
    expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Failed to rename workspace', failure)
  })

  // A title that cleans to nothing is not a rename. It takes the same answer
  // an empty input takes: cancel, and send no RPC.
  it.each([
    ['an empty input', ''],
    ['only whitespace', '   '],
    ['only invisible characters', '\u200B\uFEFF\u00AD'],
  ])('sends nothing for %s', async (_label, typed) => {
    await type(typed)
    expect(rename).not.toHaveBeenCalled()
  })
})

describe('useWorkspaceOperations deleteWorkspace with a scratch folder', () => {
  const folder = (workerId: string, scratchId = 's1') => ({ workerId, scratchId, path: `/data/scratch/${scratchId}` })
  const workerTabs = ['w1', 'w2'].map(workerId => ({ workerId, tabs: [{ tabType: TabType.TERMINAL, tabId: `t-${workerId}` }] }))
  const choose = (...scratchFolders: ReturnType<typeof folder>[]) => harness({ onConfirmDelete: async () => ({ scratchFolders }) })

  beforeEach(() => {
    vi.clearAllMocks()
    mockDeleteWorkspace.mockResolvedValue({ workerTabs })
    mockCleanupWorkspace.mockResolvedValue(create(CleanupWorkspaceResponseSchema))
    mockDeleteScratchFolder.mockResolvedValue({})
  })

  it('deletes only the chosen folder, after the cleanup of its Worker', async () => {
    const cleanup = deferred<unknown>()
    mockCleanupWorkspace.mockImplementation(workerId => workerId === 'w1'
      ? cleanup.promise
      : Promise.resolve(create(CleanupWorkspaceResponseSchema)))
    const h = choose(folder('w1'))
    const deleting = h.ops.deleteWorkspace('ws-1')
    await settle()
    expect(mockDeleteScratchFolder).not.toHaveBeenCalled()
    cleanup.resolve(create(CleanupWorkspaceResponseSchema))
    await deleting
    expect(mockDeleteScratchFolder).toHaveBeenCalledOnce()
    expect(mockDeleteScratchFolder.mock.calls[0]!.slice(0, 2)).toEqual(['w1', { scratchId: 's1' }])
    expect(mockShowWarningNotificationToast).not.toHaveBeenCalled()
    h.dispose()
  })

  it('deletes no folder that the user did not choose, and nothing after a cancel', async () => {
    const kept = choose()
    await kept.ops.deleteWorkspace('ws-1')
    expect(mockDeleteScratchFolder).not.toHaveBeenCalled()
    kept.dispose()

    mockDeleteWorkspace.mockClear()
    const cancelled = harness({ onConfirmDelete: async () => undefined })
    await cancelled.ops.deleteWorkspace('ws-1')
    expect(mockDeleteWorkspace).not.toHaveBeenCalled()
    cancelled.dispose()
  })

  it('deletes no folder when the Hub refuses to delete the workspace', async () => {
    mockDeleteWorkspace.mockRejectedValue(new Error('refused'))
    const h = choose(folder('w1'))
    await h.ops.deleteWorkspace('ws-1')
    expect(mockDeleteScratchFolder).not.toHaveBeenCalled()
    h.dispose()
  })

  it.each([
    ['the Worker refuses', () => mockDeleteScratchFolder.mockRejectedValue(new Error('a tab uses this folder')), 1, 'a tab uses this folder'],
    ['the cleanup of its Worker fails', () => mockCleanupWorkspace.mockRejectedValue(new Error('channel closed')), 0, 'channel closed'],
  ])('says that the folder stays when %s, and offers its path', async (_label, fail, requests, reason) => {
    fail()
    const onDeleteWorkspace = vi.fn()
    const h = harness({ onDeleteWorkspace, onConfirmDelete: async () => ({ scratchFolders: [folder('w1')] }) })
    await h.ops.deleteWorkspace('ws-1')
    expect(mockDeleteScratchFolder).toHaveBeenCalledTimes(requests)
    expect(mockShowWarningNotificationToast).toHaveBeenCalledOnce()
    const [content] = mockShowWarningNotificationToast.mock.calls[0]!
    expect(content.title).toBe('The scratch folder was not deleted.')
    expect(content.body).toContain(reason)
    expect(content.body).toContain('/data/scratch/s1')
    expect(content.destination?.label).toBe('Copy Path')
    content.destination!.run()
    expect(mockCopyText).toHaveBeenCalledExactlyOnceWith('/data/scratch/s1')
    // The workspace is gone in any case.
    expect(onDeleteWorkspace).toHaveBeenCalledExactlyOnceWith('ws-1')
    h.dispose()
  })

  it('does not delay the list by a Worker that waits for a stopping tab', async () => {
    const waiting = deferred<unknown>()
    mockDeleteScratchFolder.mockReturnValue(waiting.promise)
    const onDeleteWorkspace = vi.fn()
    const h = harness({ onDeleteWorkspace, onConfirmDelete: async () => ({ scratchFolders: [folder('w1')] }) })
    const deleting = h.ops.deleteWorkspace('ws-1')
    await settle()
    expect(onDeleteWorkspace).toHaveBeenCalledOnce()
    waiting.resolve({})
    await deleting
    h.dispose()
  })
})

// ----- Bulk archive operations -----

/**
 * The hook wired to a populated section store, for the two bulk operations.
 *
 * They read the ARCHIVED section's items at the start of each run, so the store
 * has to be real rather than empty.
 */
function bulkHarness(archivedIds: readonly string[], opts: {
  onConfirmArchive?: (workspaceId: string) => Promise<boolean>
  onConfirmEmptyArchive?: (count: number) => Promise<boolean>
  onConfirmDelete?: UseWorkspaceOperationsProps['onConfirmDelete']
  onRefreshWorkspaces?: () => void
  loadSections?: () => Promise<void>
  onPostArchiveWorkspace?: (workspaceId: string) => void
  onConfirmArchiveCheckout?: () => Promise<boolean>
  moveCheckout?: UseWorkspaceOperationsProps['moveCheckout']
  titles?: WorkspaceTitlesStore
  isWorkerOnline?: (workerId: string) => boolean
  onDeleteWorkspace?: (deletedId: string) => void
} = {}) {
  const inProgress = section('s-progress', SectionType.WORKSPACES_IN_PROGRESS)
  const archived = section('s-archived', SectionType.WORKSPACES_ARCHIVED)
  return createRoot((dispose) => {
    const sectionStore = createSectionStore()
    sectionStore.setSections([inProgress, archived])
    sectionStore.setItems(archivedIds.map((id, i) => item(id, 's-archived', `p${i}`)))
    const ops = useWorkspaceOperations({
      isWorkerOnline: opts.isWorkerOnline ?? (() => true),
      titles: opts.titles ?? fakeWorkspaceTitles(),
      workspaces: () => archivedIds.map(ws),
      activeWorkspaceId: () => null,
      sectionStore,
      loadSections: opts.loadSections ?? (async () => {}),
      onSelectWorkspace: () => {},
      onRefreshWorkspaces: opts.onRefreshWorkspaces ?? (() => {}),
      onDeleteWorkspace: opts.onDeleteWorkspace ?? (() => {}),
      getTabMru: () => undefined,
      getMruVersion: () => 0,
      // The optional callbacks stay omitted when the harness passed none.
      ...(opts.onConfirmArchiveCheckout !== undefined
        ? { onConfirmArchiveCheckout: opts.onConfirmArchiveCheckout }
        : {}),
      ...(opts.moveCheckout !== undefined
        ? { moveCheckout: opts.moveCheckout }
        : {}),
      ...(opts.onConfirmDelete !== undefined
        ? { onConfirmDelete: opts.onConfirmDelete }
        : {}),
      ...(opts.onConfirmArchive !== undefined
        ? { onConfirmArchive: opts.onConfirmArchive }
        : {}),
      ...(opts.onConfirmEmptyArchive !== undefined
        ? { onConfirmEmptyArchive: opts.onConfirmEmptyArchive }
        : {}),
      ...(opts.onPostArchiveWorkspace !== undefined
        ? { onPostArchiveWorkspace: opts.onPostArchiveWorkspace }
        : {}),
    })
    return { dispose, ops, sectionStore }
  })
}

describe('useWorkspaceOperations archive lifecycle', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('keeps a newer archive snapshot while the second bulk move waits', async () => {
    const first = deferred<unknown>()
    const second = deferred<unknown>()
    mockMoveWorkspace.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise)
    const h = bulkHarness(['a', 'b'])
    const moving = h.ops.unarchiveAll()
    h.sectionStore.setItems([
      item('a', 's-archived', 'p0'),
      item('b', 's-archived', 'p1'),
    ])
    first.resolve({})
    await settle()
    expect(mockMoveWorkspace).toHaveBeenCalledTimes(2)
    expect(h.ops.isWorkspaceArchived('a')).toBe(true)
    second.resolve({})
    await moving
    h.dispose()
  })

  it('skips a queued bulk move when a peer already moved it', async () => {
    const first = deferred<unknown>()
    mockMoveWorkspace.mockReturnValueOnce(first.promise)
    const h = bulkHarness(['a', 'b'])
    const moving = h.ops.unarchiveAll()
    h.sectionStore.setItems([
      item('b', 's-progress', 'a'),
    ])
    first.resolve({})
    await moving
    expect(mockMoveWorkspace).toHaveBeenCalledOnce()
    expect(h.sectionStore.getSectionForWorkspace('b')).toBe('s-progress')
    h.dispose()
  })

  it('stops a bulk move across reset even with identical sections on login', async () => {
    const first = deferred<unknown>()
    const loadSections = vi.fn(async () => {})
    mockMoveWorkspace.mockReturnValueOnce(first.promise)
    const h = bulkHarness(['a', 'b'], { loadSections })
    const sections = [...h.sectionStore.state.sections]
    const moving = h.ops.unarchiveAll()
    h.sectionStore.reset()
    h.sectionStore.setSections(sections)
    h.sectionStore.setItems([
      item('b', 's-archived', 'p0'),
    ])
    first.resolve({})
    await moving
    expect(mockMoveWorkspace).toHaveBeenCalledOnce()
    expect(loadSections).not.toHaveBeenCalled()
    expect(h.sectionStore.getSectionForWorkspace('a')).toBeUndefined()
    expect(h.ops.isWorkspaceLoading('a')).toBe(false)
    h.dispose()
  })

  it.each(['active', 'failed'])('skips archive expansion when the refresh result is %s', async (result) => {
    const first = deferred<unknown>()
    mockMoveWorkspace.mockReturnValueOnce(first.promise)
    const expand = vi.fn()
    const h = bulkHarness([], {
      onPostArchiveWorkspace: expand,
      loadSections: async () => {
        if (result === 'failed')
          h.sectionStore.setError('failed')
        else
          h.sectionStore.setItems([])
      },
    })
    const moving = h.ops.archiveWorkspace('a')
    first.resolve({})
    await moving
    expect(expand).not.toHaveBeenCalled()
    h.dispose()
  })

  // The Worker fan-out belongs to the HUB. MoveWorkspace nudges
  // every Worker that hosts one of this workspace's tabs inside the call, and
  // the Worker applies the state through the same path its reconcile pass uses.
  // A second fan-out from the browser would deliver the same effect over a
  // path that exists only while this tab is open, and that an archive from any
  // other client would skip entirely.
  it('leaves the Worker fan-out to the Hub', async () => {
    const h = bulkHarness([])

    await h.ops.archiveWorkspace('workspace-1')

    // The Archived section decides the state, and an empty position lets the
    // Hub append after the section's tail. The request states the state this
    // side holds, so the Hub refuses the move when another device changed it.
    expect(mockMoveWorkspace).toHaveBeenCalledWith(expect.objectContaining({
      workspaceId: 'workspace-1',
      sectionId: 's-archived',
      position: '',
      expectedArchiveState: WorkspaceArchiveState.ACTIVE,
    }))
    // The mock of ~/api/workerRpc offers cleanupWorkspace alone, so any other
    // Worker call throws, and the archive must not call this one either.
    expect(mockCleanupWorkspace).not.toHaveBeenCalled()
    h.dispose()
  })

  it('applies the local archived state after the Hub call, then refreshes', async () => {
    const order: string[] = []
    const h = bulkHarness([], {
      loadSections: async () => {
        order.push('sections')
      },
      onPostArchiveWorkspace: () => {
        order.push('local-cleanup')
      },
    })

    await h.ops.archiveWorkspace('workspace-1')

    expect(order).toEqual(['sections', 'local-cleanup'])
    h.dispose()
  })

  it('reports the Hub call failing and applies no local state', async () => {
    mockMoveWorkspace.mockRejectedValue(new Error('hub offline'))
    const cleanups: string[] = []
    const h = bulkHarness([], {
      onPostArchiveWorkspace: () => cleanups.push('local-cleanup'),
    })

    await h.ops.archiveWorkspace('workspace-1')

    expect(mockShowWarnToast).toHaveBeenCalledWith('Failed to archive workspace', expect.any(Error))
    expect(cleanups).toEqual([])
    h.dispose()
  })

  // A refusal requires a fresh read even when the archive event is delayed.
  it('reloads the sections when the hub refuses an archive', async () => {
    mockMoveWorkspace.mockRejectedValue(new Error('the workspace is already archived'))
    let reloads = 0
    const h = bulkHarness([], {
      loadSections: async () => {
        reloads += 1
      },
    })

    await h.ops.archiveWorkspace('workspace-1')

    expect(reloads).toBe(1)
    expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Failed to archive workspace', expect.any(Error))
    h.dispose()
  })

  it('reloads the sections when the hub refuses an unarchive', async () => {
    mockMoveWorkspace.mockRejectedValue(new Error('the workspace is not archived'))
    let reloads = 0
    const h = bulkHarness(['w1'], {
      loadSections: async () => {
        reloads += 1
      },
    })

    await h.ops.unarchiveWorkspace('w1')

    expect(reloads).toBe(1)
    expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Failed to unarchive workspace', expect.any(Error))
    // The store write waits for the Hub, so the refused move left the local
    // state where it was.
    expect(h.sectionStore.getSectionForWorkspace('w1')).toBe('s-archived')
    h.dispose()
  })

  // The client now specifies the destination section itself, so the section
  // it sends is the one the local state files the workspace under.
  it('files the workspace under the Archived section it sent', async () => {
    mockMoveWorkspace.mockResolvedValueOnce({})
    const h = bulkHarness([])

    await h.ops.archiveWorkspace('workspace-1')

    expect(mockMoveWorkspace.mock.calls[0]?.[0].sectionId).toBe('s-archived')
    expect(h.sectionStore.getSectionForWorkspace('workspace-1')).toBe('s-archived')
    h.dispose()
  })

  it('sends nothing when the user declines to archive', async () => {
    const cleanups: string[] = []
    const h = bulkHarness([], {
      onConfirmArchive: async () => false,
      onPostArchiveWorkspace: () => cleanups.push('local-cleanup'),
    })

    await h.ops.archiveWorkspace('workspace-1')

    expect(mockMoveWorkspace).not.toHaveBeenCalled()
    expect(cleanups).toEqual([])
    expect(h.sectionStore.getSectionForWorkspace('workspace-1')).toBeUndefined()
    h.dispose()
  })

  // With no Archived section the client has no destination to send, so it
  // sends no move and raises no toast.
  it('sends nothing when the sidebar holds no Archived section', async () => {
    const h = bulkHarness([])
    h.sectionStore.setSections([
      section('s-progress', SectionType.WORKSPACES_IN_PROGRESS),
    ])

    await h.ops.archiveWorkspace('workspace-1')

    expect(mockMoveWorkspace).not.toHaveBeenCalled()
    expect(mockShowWarnToast).not.toHaveBeenCalled()
    h.dispose()
  })

  it('unarchives into the In progress section, which the Hub appends to', async () => {
    mockMoveWorkspace.mockResolvedValueOnce({})
    const h = bulkHarness(['w1'])

    await h.ops.unarchiveWorkspace('w1')

    expect(mockMoveWorkspace).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      workspaceId: 'w1',
      sectionId: 's-progress',
      position: '',
      expectedArchiveState: WorkspaceArchiveState.ARCHIVED,
    }))
    expect(h.sectionStore.getSectionForWorkspace('w1')).toBe('s-progress')
    h.dispose()
  })

  it('sends no unarchive when the sidebar holds no In progress section', async () => {
    const h = bulkHarness(['w1'])
    h.sectionStore.setSections([
      section('s-archived', SectionType.WORKSPACES_ARCHIVED),
    ])

    await h.ops.unarchiveWorkspace('w1')

    expect(mockMoveWorkspace).not.toHaveBeenCalled()
    expect(h.sectionStore.getSectionForWorkspace('w1')).toBe('s-archived')
    h.dispose()
  })
})

// A move across the archive boundary is a lifecycle change on this side: it
// runs the archive or unarchive flow (the confirmation, the refresh). It is
// still ONE MoveWorkspace call that carries the destination and rank, so the
// workspace lands where it was dropped. These pin which flow each move takes.
describe('useWorkspaceOperations moveWorkspace across the archive boundary', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockMoveWorkspace.mockResolvedValue({})
  })

  it('unarchives into Workspaces with one call', async () => {
    const h = bulkHarness(['w1'])

    await h.ops.moveWorkspace('w1', 's-progress')

    expect(mockMoveWorkspace).toHaveBeenCalledOnce()
    expect(mockMoveWorkspace.mock.calls[0]?.[0]).toMatchObject({
      workspaceId: 'w1',
      sectionId: 's-progress',
      expectedArchiveState: WorkspaceArchiveState.ARCHIVED,
    })
    h.dispose()
  })

  // A failed unarchive is one failure, so it raises one toast, whose message
  // states the flow the user started (unarchive).
  it('reports one unarchive failure once', async () => {
    mockMoveWorkspace.mockRejectedValue(new Error('hub down'))
    const h = bulkHarness(['w1'])

    await h.ops.moveWorkspace('w1', 's-progress')

    expect(mockMoveWorkspace).toHaveBeenCalledOnce()
    expect(mockShowWarnToast).toHaveBeenCalledOnce()
    expect(mockShowWarnToast.mock.calls[0]?.[0]).toBe('Failed to unarchive workspace')
    h.dispose()
  })

  it('runs the archive flow when the destination IS the archive', async () => {
    const confirms: string[] = []
    const h = bulkHarness([], {
      onConfirmArchive: async (workspaceId) => {
        confirms.push(workspaceId)
        return true
      },
    })

    await h.ops.moveWorkspace('w1', 's-archived')

    expect(confirms).toEqual(['w1'])
    expect(mockMoveWorkspace).toHaveBeenCalledOnce()
    expect(mockMoveWorkspace).toHaveBeenCalledWith(expect.objectContaining({
      workspaceId: 'w1',
      sectionId: 's-archived',
      position: expect.any(String),
      expectedArchiveState: WorkspaceArchiveState.ACTIVE,
    }))
    h.dispose()
  })

  // Both sides are the archive, so nothing crosses. Reading the DESTINATION
  // alone would archive an already-archived workspace, which asks the user to
  // confirm an operation that already happened.
  it('reorders inside the archive without asking to archive again', async () => {
    const confirms: string[] = []
    const h = bulkHarness(['w1'], {
      onConfirmArchive: async (workspaceId) => {
        confirms.push(workspaceId)
        return true
      },
    })

    await h.ops.moveWorkspace('w1', 's-archived')

    expect(confirms).toEqual([])
    expect(mockMoveWorkspace).toHaveBeenCalledOnce()
    // A reorder inside the archive still states the archived side, so a
    // sidebar that missed an unarchive cannot archive the workspace again.
    expect(mockMoveWorkspace.mock.calls[0]?.[0]).toMatchObject({
      workspaceId: 'w1',
      sectionId: 's-archived',
      expectedArchiveState: WorkspaceArchiveState.ARCHIVED,
    })
    h.dispose()
  })

  // The ordinary same-side case is a plain move with the rank the client chose.
  it('moves with one call when neither side is archived', async () => {
    const h = bulkHarness([])

    await h.ops.moveWorkspace('w1', 's-progress')

    expect(mockMoveWorkspace).toHaveBeenCalledOnce()
    const sent = mockMoveWorkspace.mock.calls[0]?.[0]
    expect(sent).toMatchObject({ workspaceId: 'w1', sectionId: 's-progress', expectedArchiveState: WorkspaceArchiveState.ACTIVE })
    expect(sent?.position, 'the client sends the rank it computed').not.toBe('')
    expect(h.sectionStore.getItemsForSection('s-progress'), 'the local store files the workspace at the rank it sent').toEqual([
      expect.objectContaining({ workspaceId: 'w1', sectionId: 's-progress', position: sent?.position }),
    ])
    h.dispose()
  })

  it('sends the drop position of a same-side move and stores the same one', async () => {
    const h = bulkHarness([])

    await h.ops.moveWorkspace('w1', 's-progress', 'm-drop')

    expect(mockMoveWorkspace).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      workspaceId: 'w1',
      sectionId: 's-progress',
      position: 'm-drop',
      expectedArchiveState: WorkspaceArchiveState.ACTIVE,
    }))
    expect(h.sectionStore.getSectionForWorkspace('w1')).toBe('s-progress')
    expect(h.sectionStore.getItemsForSection('s-progress')[0]?.position).toBe('m-drop')
    h.dispose()
  })

  // The store write waits for the Hub, so a refused move leaves the sidebar
  // where it was.
  it('leaves the local store alone when the Hub refuses a same-side move', async () => {
    mockMoveWorkspace.mockRejectedValue(new Error('hub down'))
    const h = bulkHarness([])

    await h.ops.moveWorkspace('w1', 's-progress')

    expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Failed to move workspace', expect.any(Error))
    expect(h.sectionStore.getSectionForWorkspace('w1')).toBeUndefined()
    h.dispose()
  })

  // The refusal that matters here: another device archived the workspace,
  // and this sidebar still lists it in Workspaces. The reload shows
  // where the Hub holds it.
  it('reloads the sections when the hub refuses a same-side move', async () => {
    mockMoveWorkspace.mockRejectedValue(new Error('the workspace is archived'))
    let reloads = 0
    const h = bulkHarness([], {
      loadSections: async () => {
        reloads += 1
      },
    })

    await h.ops.moveWorkspace('w1', 's-progress')

    expect(reloads).toBe(1)
    h.dispose()
  })
})

describe('useWorkspaceOperations unarchiveAll', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockMoveWorkspace.mockResolvedValue({})
  })

  it('moves every archived workspace into In progress, appended by the Hub', async () => {
    const h = bulkHarness(['w1', 'w2', 'w3'])
    await h.ops.unarchiveAll()
    expect(mockMoveWorkspace.mock.calls.map(c => c[0])).toEqual([
      expect.objectContaining({
        workspaceId: 'w1',
        sectionId: 's-progress',
        position: '',
        expectedArchiveState: WorkspaceArchiveState.ARCHIVED,
      }),
      expect.objectContaining({
        workspaceId: 'w2',
        sectionId: 's-progress',
        position: '',
        expectedArchiveState: WorkspaceArchiveState.ARCHIVED,
      }),
      expect.objectContaining({
        workspaceId: 'w3',
        sectionId: 's-progress',
        position: '',
        expectedArchiveState: WorkspaceArchiveState.ARCHIVED,
      }),
    ])
    h.dispose()
  })

  it('does nothing for an empty archive', async () => {
    const h = bulkHarness([])
    await h.ops.unarchiveAll()
    expect(mockMoveWorkspace).not.toHaveBeenCalled()
    h.dispose()
  })

  // The loop must stay SEQUENTIAL. The hub computes each stored rank inside
  // MoveWorkspace by reading the destination's tail, so a
  // Promise.all rewrite would hand overlapping transactions the same tail. The
  // hub's own tie-break makes the resulting rank unique either way, but the
  // ORDER the user sees should be the order they archived in, and nothing else
  // in this file would fail if the loop stopped being ordered.
  it('issues one lifecycle RPC at a time, never overlapping them', async () => {
    let inFlight = 0
    let maxInFlight = 0
    const releases: Array<() => void> = []
    mockMoveWorkspace.mockImplementation(async () => {
      inFlight += 1
      maxInFlight = Math.max(maxInFlight, inFlight)
      await new Promise<void>((resolve) => {
        releases.push(resolve)
      })
      inFlight -= 1
      return {}
    })
    const h = bulkHarness(['w1', 'w2', 'w3'])
    const done = h.ops.unarchiveAll()
    // Drain one call at a time. If the loop fanned out, all three would already
    // be in flight before the first release.
    for (let i = 0; i < 3; i++) {
      await vi.waitFor(() => expect(releases).toHaveLength(i + 1))
      // The waitFor above proves the release landed; the throw is the type-level guard alone.
      const release = releases[i]
      if (release === undefined)
        throw new Error('expected a queued release')
      release()
    }
    await done
    expect(maxInFlight).toBe(1)
    h.dispose()
  })

  // One reload at the end, not one per workspace. A per-item refresh costs N
  // round trips to fetch N-1 states nobody sees; performDelete already takes
  // the same parameter for the same reason.
  it('reloads the sections once for the whole batch', async () => {
    let reloads = 0
    const h = bulkHarness(['w1', 'w2', 'w3'], {
      loadSections: async () => {
        reloads += 1
      },
    })
    await h.ops.unarchiveAll()
    expect(reloads).toBe(1)
    h.dispose()
  })

  it('reloads nothing when the archive is empty', async () => {
    let reloads = 0
    const h = bulkHarness([], {
      loadSections: async () => {
        reloads += 1
      },
    })
    await h.ops.unarchiveAll()
    expect(reloads).toBe(0)
    h.dispose()
  })

  it('warns for the workspace that failed and still moves the rest', async () => {
    // Both callees catch and toast, so "the loop continued" is true for every
    // loop shape including none. The TOAST is what says which one failed.
    mockMoveWorkspace.mockImplementation(async (req) => {
      if (req.workspaceId === 'w2')
        throw new Error('nope')
      return {}
    })
    const h = bulkHarness(['w1', 'w2', 'w3'])
    await h.ops.unarchiveAll()
    expect(mockMoveWorkspace).toHaveBeenCalledTimes(3)
    expect(mockShowWarnToast).toHaveBeenCalledTimes(1)
    expect(mockShowWarnToast.mock.calls[0]?.[0]).toBe('Failed to unarchive workspace')
    h.dispose()
  })

  // A refused unarchive inside the batch does not reload on its own: the batch
  // reloads once at the end, and that reload shows the refused one too.
  it('reloads the sections once for a batch in which the hub refused one', async () => {
    mockMoveWorkspace.mockImplementation(async (req) => {
      if (req.workspaceId === 'w2')
        throw new Error('the workspace is not archived')
      return {}
    })
    let reloads = 0
    const h = bulkHarness(['w1', 'w2', 'w3'], {
      loadSections: async () => {
        reloads += 1
      },
    })
    await h.ops.unarchiveAll()
    expect(reloads).toBe(1)
    h.dispose()
  })
})

describe('useWorkspaceOperations emptyArchive', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockDeleteWorkspace.mockResolvedValue({ workerTabs: [] })
  })

  it('asks ONCE, naming the count, and never asks per workspace', async () => {
    // The per-workspace confirm is not merely noisy: `confirmDeleteWsDialog` is
    // a single-slot dialog state, so N concurrent opens drop N-1 resolvers and
    // those awaits never settle.
    const onConfirmEmptyArchive = vi.fn(async () => true)
    const onConfirmDelete = vi.fn(async () => ({ scratchFolders: [] }))
    const h = bulkHarness(['w1', 'w2', 'w3'], { onConfirmEmptyArchive, onConfirmDelete })

    await h.ops.emptyArchive()

    expect(onConfirmEmptyArchive).toHaveBeenCalledTimes(1)
    expect(onConfirmEmptyArchive).toHaveBeenCalledWith(3)
    expect(onConfirmDelete).not.toHaveBeenCalled()
    expect(mockDeleteWorkspace.mock.calls.map(c => c[0].workspaceId)).toEqual(['w1', 'w2', 'w3'])
    h.dispose()
  })

  it('skips a workspace restored while a previous deletion waits', async () => {
    const first = deferred<{ workerTabs: WorkerTabsLike[] }>()
    mockDeleteWorkspace.mockReturnValueOnce(first.promise)
    const h = bulkHarness(['w1', 'w2', 'w3'])
    const deleting = h.ops.emptyArchive()
    h.sectionStore.moveWorkspace('w2', 's-progress', 'n')
    first.resolve({ workerTabs: [] })
    await deleting
    expect(mockDeleteWorkspace.mock.calls.map(([req]) => req.workspaceId)).toEqual(['w1', 'w3'])
    expect(mockDeleteWorkspace.mock.calls.map(([req]) => req.requireArchived)).toEqual([true, true])
    h.dispose()
  })

  it('stops deleting after the account changes during a batch', async () => {
    const first = deferred<{ workerTabs: WorkerTabsLike[] }>()
    mockDeleteWorkspace.mockReturnValueOnce(first.promise)
    const refresh = vi.fn()
    const h = bulkHarness(['w1', 'w2'], { onRefreshWorkspaces: refresh })
    const deleting = h.ops.emptyArchive()
    h.sectionStore.reset()
    first.resolve({ workerTabs: [] })
    await deleting
    expect(mockDeleteWorkspace).toHaveBeenCalledTimes(1)
    expect(refresh).not.toHaveBeenCalled()
    h.dispose()
  })

  it('deletes nothing when the confirm is declined', async () => {
    const h = bulkHarness(['w1', 'w2'], {
      onConfirmEmptyArchive: async () => false,
    })
    await h.ops.emptyArchive()
    expect(mockDeleteWorkspace).not.toHaveBeenCalled()
    h.dispose()
  })

  it('does not ask at all for an empty archive', async () => {
    // "Delete 0 archived workspaces?" is a prompt with no answer worth giving.
    const onConfirmEmptyArchive = vi.fn(async () => true)
    const h = bulkHarness([], { onConfirmEmptyArchive })
    await h.ops.emptyArchive()
    expect(onConfirmEmptyArchive).not.toHaveBeenCalled()
    expect(mockDeleteWorkspace).not.toHaveBeenCalled()
    h.dispose()
  })

  // The confirm is an unbounded await, and any workspace lifecycle event
  // reloads the sections under it. Deleting the pre-confirm snapshot would
  // destroy a workspace somebody had just taken OUT of the archive.
  it('deletes only what is still archived when the archive changed under the confirm', async () => {
    let store: ReturnType<typeof createSectionStore> | undefined
    const h = bulkHarness(['w1', 'w2', 'w3'], {
      onConfirmEmptyArchive: async () => {
        // w2 was unarchived on another device while the prompt was up.
        store!.setItems([
          item('w1', 's-archived', 'p0'),
          item('w3', 's-archived', 'p2'),
        ])
        return true
      },
    })
    store = h.sectionStore

    await h.ops.emptyArchive()

    expect(mockDeleteWorkspace.mock.calls.map(c => c[0].workspaceId)).toEqual(['w1', 'w3'])
    h.dispose()
  })

  // ...and the mirror: a workspace archived DURING the prompt was never part of
  // the count the user agreed to, so it survives.
  it('deletes no more than the count the confirm named', async () => {
    let store: ReturnType<typeof createSectionStore> | undefined
    const h = bulkHarness(['w1'], {
      onConfirmEmptyArchive: async () => {
        store!.setItems([
          item('w1', 's-archived', 'p0'),
          item('late', 's-archived', 'p1'),
        ])
        return true
      },
    })
    store = h.sectionStore

    await h.ops.emptyArchive()

    expect(mockDeleteWorkspace.mock.calls.map(c => c[0].workspaceId)).toEqual(['w1'])
    h.dispose()
  })

  // Both refresh calls are full-collection RPCs, so a per-item refresh fetches
  // N-1 states nobody ever sees.
  it('refreshes the lists ONCE for the whole batch, not once per workspace', async () => {
    const onRefreshWorkspaces = vi.fn()
    const h = bulkHarness(['w1', 'w2', 'w3'], {
      onConfirmEmptyArchive: async () => true,
      onRefreshWorkspaces,
    })

    await h.ops.emptyArchive()

    expect(mockDeleteWorkspace).toHaveBeenCalledTimes(3)
    expect(onRefreshWorkspaces).toHaveBeenCalledTimes(1)
    h.dispose()
  })

  // A single delete keeps its own refresh: only the bulk caller opts out.
  it('still refreshes once for a single delete', async () => {
    const onRefreshWorkspaces = vi.fn()
    const h = bulkHarness(['w1'], {
      onConfirmDelete: async () => ({ scratchFolders: [] }),
      onRefreshWorkspaces,
    })

    await h.ops.deleteWorkspace('w1')
    expect(mockDeleteWorkspace.mock.calls[0]![0].requireArchived).toBeFalsy()

    expect(onRefreshWorkspaces).toHaveBeenCalledTimes(1)
    h.dispose()
  })

  it('warns for the workspace that failed and still deletes the rest', async () => {
    mockDeleteWorkspace.mockImplementation(async (req) => {
      if (req.workspaceId === 'w2')
        throw new Error('nope')
      return { workerTabs: [] }
    })
    const h = bulkHarness(['w1', 'w2', 'w3'], {
      onConfirmEmptyArchive: async () => true,
    })
    await h.ops.emptyArchive()
    expect(mockDeleteWorkspace).toHaveBeenCalledTimes(3)
    expect(mockShowWarnToast).toHaveBeenCalledTimes(1)
    expect(mockShowWarnToast.mock.calls[0]?.[0]).toBe('Failed to delete workspace')
    h.dispose()
  })

  it('evicts only succeeded deletes from MRU, notifies onDeleteWorkspace for each succeeded id, and skips finishDelete if all fail', async () => {
    setStorageAccountForTests(TEST_USER_ID)
    localStorageSet(KEY_WORKSPACE_MRU, ['arch-1', 'arch-2', 'arch-3', 'ws-1'])
    mockDeleteWorkspace.mockImplementation(async (req) => {
      if (req.workspaceId === 'arch-2')
        throw new Error('delete failed')
      return { workerTabs: [] }
    })
    const onDeleteWorkspace = vi.fn()
    const onRefreshWorkspaces = vi.fn()

    const h = createRoot((dispose) => {
      const sectionStore = createSectionStore()
      sectionStore.setSections([
        section('s-progress', SectionType.WORKSPACES_IN_PROGRESS),
        section('s-archived', SectionType.WORKSPACES_ARCHIVED),
      ])
      sectionStore.setItems([
        item('ws-1', 's-progress', 'a'),
        item('arch-1', 's-archived', 'a'),
        item('arch-2', 's-archived', 'b'),
        item('arch-3', 's-archived', 'c'),
      ])
      return {
        dispose,
        ops: useWorkspaceOperations({
          isWorkerOnline: () => true,
          titles: fakeWorkspaceTitles(),
          workspaces: () => [
            ws('ws-1'),
            ws('arch-1'),
            ws('arch-2'),
            ws('arch-3'),
          ],
          activeWorkspaceId: () => 'arch-1',
          sectionStore,
          loadSections: async () => {},
          onSelectWorkspace: () => {},
          onRefreshWorkspaces,
          onDeleteWorkspace,
          getTabMru: () => undefined,
          getMruVersion: () => 0,
        }),
      }
    })
    try {
      await h.ops.emptyArchive()
      expect(readWorkspaceMru()).toEqual(['arch-2', 'ws-1'])
      expect(onDeleteWorkspace.mock.calls).toEqual([
        ['arch-1'],
        ['arch-3'],
      ])
      expect(onRefreshWorkspaces).toHaveBeenCalledOnce()
    }
    finally {
      h.dispose()
    }

    // All deletes failing skips finishDelete entirely.
    mockDeleteWorkspace.mockReset()
    mockDeleteWorkspace.mockRejectedValue(new Error('all failed'))
    localStorageSet(KEY_WORKSPACE_MRU, ['arch-2', 'ws-1'])
    const onDeleteAllFail = vi.fn()
    const onRefreshAllFail = vi.fn()
    const h2 = createRoot((dispose) => {
      const sectionStore = createSectionStore()
      sectionStore.setSections([
        section('s-progress', SectionType.WORKSPACES_IN_PROGRESS),
        section('s-archived', SectionType.WORKSPACES_ARCHIVED),
      ])
      sectionStore.setItems([
        item('ws-1', 's-progress', 'a'),
        item('arch-2', 's-archived', 'a'),
      ])
      return {
        dispose,
        ops: useWorkspaceOperations({
          isWorkerOnline: () => true,
          titles: fakeWorkspaceTitles(),
          workspaces: () => [
            ws('ws-1'),
            ws('arch-2'),
          ],
          activeWorkspaceId: () => 'arch-2',
          sectionStore,
          loadSections: async () => {},
          onSelectWorkspace: () => {},
          onRefreshWorkspaces: onRefreshAllFail,
          onDeleteWorkspace: onDeleteAllFail,
          getTabMru: () => undefined,
          getMruVersion: () => 0,
        }),
      }
    })
    try {
      await h2.ops.emptyArchive()
      expect(onDeleteAllFail).not.toHaveBeenCalled()
      expect(onRefreshAllFail).not.toHaveBeenCalled()
      expect(readWorkspaceMru()).toEqual(['arch-2', 'ws-1'])
    }
    finally {
      h2.dispose()
    }
  })
})

// ----- The view order: filter, then sort -----
//
// `getWorkspacesForGroup` is the ONE place the row list is produced, so every
// consumer -- the rows, the header menu's Collapse All, the repository list --
// sees the same order.

function viewOrder(
  titles: readonly string[],
  opts: { mru?: Record<string, number>, names?: Record<string, string[]> } = {},
): { ids: () => string[], dispose: () => void } {
  const inProgress = section('s-progress', SectionType.WORKSPACES_IN_PROGRESS)
  const workspaces = titles.map((title, i) => titledWorkspace(`w${i}`, title, {
    createdAt: timestampFromMs(Date.UTC(2026, i, 1)),
  }))
  return createRoot((dispose) => {
    const sectionStore = createSectionStore()
    sectionStore.setSections([inProgress])
    sectionStore.setItems(workspaces.map((w, i) => item(w.id, 's-progress', `p${i}`)))
    const ops = useWorkspaceOperations({
      isWorkerOnline: () => true,
      titles: fakeWorkspaceTitles(),
      workspaces: () => workspaces,
      activeWorkspaceId: () => null,
      sectionStore,
      loadSections: async () => {},
      onSelectWorkspace: () => {},
      onRefreshWorkspaces: () => {},
      onDeleteWorkspace: () => {},
      searchableNames: id => opts.names?.[id] ?? [],
      getTabsForWorkspace: (wsId: string) => {
        const mru = opts.mru?.[wsId]
        return mru === undefined
          ? []
          : [
              { id: `tab-${wsId}` } as Tab,
            ]
      },
      getTabMru: (tabId: string) => {
        const wsId = tabId.startsWith('tab-') ? tabId.slice(4) : tabId
        return opts.mru?.[wsId]
      },
      getMruVersion: () => 0,
    })
    return {
      dispose,
      ids: () => ops.getWorkspacesForGroup('s-progress', ops.buildSectionGroups([inProgress])).map(w => w.id),
    }
  })
}

describe('useWorkspaceOperations getWorkspacesForGroup', () => {
  beforeEach(() => {
    localStorageClearForTests()
    setStorageAccountForTests('u-1')
    resetWorkspaceListStateForTests()
  })

  it('returns the lexorank order under the default manual sort', () => {
    const v = viewOrder(['Charlie', 'alpha', 'Bravo'])
    expect(v.ids()).toEqual(['w0', 'w1', 'w2'])
    v.dispose()
  })

  it('applies the global sort', () => {
    const v = viewOrder(['Charlie', 'alpha', 'Bravo'])
    setWorkspaceSortOrder({ key: 'name', direction: 'asc' })
    expect(v.ids()).toEqual(['w1', 'w2', 'w0'])
    v.dispose()
  })

  it('ranks by the most recently activated TAB under the recent sort', () => {
    const v = viewOrder(['a', 'b', 'c'], {
      mru: { w0: 1, w1: 9, w2: 5 },
    })
    setWorkspaceSortOrder({ key: 'recent', direction: 'desc' })
    expect(v.ids()).toEqual(['w1', 'w2', 'w0'])
    v.dispose()
  })

  it('subscribes to getMruVersion only when workspace sort mode is recent', () => {
    const inProgress = section('s-progress', SectionType.WORKSPACES_IN_PROGRESS)
    const workspaces = [ws('w0'), ws('w1')]
    createRoot((dispose) => {
      try {
        const sectionStore = createSectionStore()
        sectionStore.setSections([inProgress])
        sectionStore.setItems([
          item('w0', 's-progress', 'a'),
          item('w1', 's-progress', 'b'),
        ])
        let mruVersionReads = 0
        const ops = useWorkspaceOperations({
          isWorkerOnline: () => true,
          titles: fakeWorkspaceTitles(),
          workspaces: () => workspaces,
          activeWorkspaceId: () => null,
          sectionStore,
          loadSections: async () => {},
          onSelectWorkspace: () => {},
          onRefreshWorkspaces: () => {},
          onDeleteWorkspace: () => {},
          getTabsForWorkspace: wsId => [{ id: `tab-${wsId}` } as Tab],
          getTabMru: tabId => (tabId === 'tab-w1' ? 5 : 1),
          getMruVersion: () => {
            mruVersionReads++
            return 0
          },
        })
        const groups = ops.buildSectionGroups([inProgress])

        setWorkspaceSortOrder({ key: 'manual', direction: 'asc' })
        ops.getWorkspacesForGroup('s-progress', groups)
        expect(mruVersionReads).toBe(0)

        setWorkspaceSortOrder({ key: 'recent', direction: 'desc' })
        const sorted = ops.getWorkspacesForGroup('s-progress', groups)
        expect(mruVersionReads).toBe(1)
        expect(sorted.map(w => w.id)).toEqual(['w1', 'w0'])
      }
      finally {
        dispose()
      }
    })
  })

  it('reuses the cached recent-sorted array when intra-workspace MRU updates keep workspace order unchanged', () => {
    const inProgress = section('s-progress', SectionType.WORKSPACES_IN_PROGRESS)
    const workspaces = [ws('w0'), ws('w1')]
    createRoot((dispose) => {
      try {
        const sectionStore = createSectionStore()
        sectionStore.setSections([inProgress])
        sectionStore.setItems([
          item('w0', 's-progress', 'a'),
          item('w1', 's-progress', 'b'),
        ])
        let mruW0 = 1
        let mruW1 = 5
        const [mruVersion, setMruVersion] = createSignal(0)
        const ops = useWorkspaceOperations({
          isWorkerOnline: () => true,
          titles: fakeWorkspaceTitles(),
          workspaces: () => workspaces,
          activeWorkspaceId: () => null,
          sectionStore,
          loadSections: async () => {},
          onSelectWorkspace: () => {},
          onRefreshWorkspaces: () => {},
          onDeleteWorkspace: () => {},
          getTabsForWorkspace: wsId => [{ id: `tab-${wsId}` } as Tab],
          getTabMru: tabId => (tabId === 'tab-w1' ? mruW1 : mruW0),
          getMruVersion: mruVersion,
        })
        const groups = ops.buildSectionGroups([inProgress])
        setWorkspaceSortOrder({ key: 'recent', direction: 'desc' })

        const first = ops.getWorkspacesForGroup('s-progress', groups)
        expect(first.map(w => w.id)).toEqual(['w1', 'w0'])

        // Touching a tab inside already-first w1 keeps array reference intact.
        mruW1 = 9
        setMruVersion(v => v + 1)
        const second = ops.getWorkspacesForGroup('s-progress', groups)
        expect(second).toBe(first)

        // Touching w0 past w1 reorders and returns a new array.
        mruW0 = 12
        setMruVersion(v => v + 1)
        const third = ops.getWorkspacesForGroup('s-progress', groups)
        expect(third).not.toBe(first)
        expect(third.map(w => w.id)).toEqual(['w0', 'w1'])
      }
      finally {
        dispose()
      }
    })
  })

  it('applies the section filter', () => {
    const v = viewOrder(['gentle-amber-fox', 'Bold Blue Bear', 'amber tooling'])
    toggleSectionFilter('s-progress')
    setSectionFilterQuery('s-progress', 'amber')
    expect(v.ids()).toEqual(['w0', 'w2'])
    v.dispose()
  })

  it('finds a workspace by the name of its repository also', () => {
    const v = viewOrder(['gentle-amber-fox', 'Bold Blue Bear'], { names: { w1: ['payments-api'] } })
    toggleSectionFilter('s-progress')
    setSectionFilterQuery('s-progress', 'payments')
    expect(v.ids()).toEqual(['w1'])
    v.dispose()
  })

  it('ignores a filter aimed at a DIFFERENT section', () => {
    const v = viewOrder(['gentle-amber-fox', 'Bold Blue Bear'])
    toggleSectionFilter('s-other')
    setSectionFilterQuery('s-other', 'amber')
    expect(v.ids()).toEqual(['w0', 'w1'])
    v.dispose()
  })

  it('filters BEFORE it sorts, so the sort sees the narrowed list', () => {
    const v = viewOrder(['zeta amber', 'Bold Blue Bear', 'alpha amber'])
    toggleSectionFilter('s-progress')
    setSectionFilterQuery('s-progress', 'amber')
    setWorkspaceSortOrder({ key: 'name', direction: 'asc' })
    expect(v.ids()).toEqual(['w2', 'w0'])
    v.dispose()
  })

  it('answers empty for a section that does not exist', () => {
    const v = viewOrder(['a'])
    expect(v.ids()).toEqual(['w0'])
    v.dispose()
  })
})

describe('useWorkspaceOperations pinned workspaces', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockSetWorkspacePinned.mockResolvedValue({})
    localStorageClearForTests()
    setStorageAccountForTests('u-1')
    resetWorkspaceListStateForTests()
  })

  it('puts the pinned rows first in every order, and never in the archive', () => {
    const inProgress = section('s-progress', SectionType.WORKSPACES_IN_PROGRESS)
    const archived = section('s-archived', SectionType.WORKSPACES_ARCHIVED)
    const rows = ['d', 'c', 'b', 'a'].map(id => titledWorkspace(id, id, { pinned: id === 'c' || id === 'a' }))
    createRoot((dispose) => {
      const sectionStore = createSectionStore()
      sectionStore.setSections([inProgress, archived])
      const ops = useWorkspaceOperations({
        isWorkerOnline: () => true,
        titles: fakeWorkspaceTitles(),
        workspaces: () => rows,
        activeWorkspaceId: () => null,
        sectionStore,
        loadSections: async () => {},
        onSelectWorkspace: () => {},
        onRefreshWorkspaces: () => {},
        onDeleteWorkspace: () => {},
        getTabMru: () => undefined,
        getMruVersion: () => 0,
      })
      const order = (id: string) => {
        sectionStore.setItems(rows.map((row, i) => item(row.id, id, `p${i}`)))
        return ops.getWorkspacesForGroup(id, ops.buildSectionGroups([inProgress, archived])).map(w => w.id)
      }
      expect(order('s-progress')).toEqual(['c', 'a', 'd', 'b'])
      setWorkspaceSortOrder({ key: 'name', direction: 'asc' })
      expect(order('s-progress')).toEqual(['a', 'c', 'b', 'd'])
      expect(order('s-archived')).toEqual(['a', 'b', 'c', 'd'])
      dispose()
    })
  })

  it('asks the Hub, shows that the row is busy, and reports a refusal', async () => {
    const h = harness()
    const held = deferred<unknown>()
    mockSetWorkspacePinned.mockReturnValueOnce(held.promise)
    const pinning = h.ops.setWorkspacePinned('ws-1', true)
    expect(h.ops.isWorkspaceLoading('ws-1')).toBe(true)
    held.resolve({})
    await pinning
    expect(mockSetWorkspacePinned).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ workspaceId: 'ws-1', pinned: true }))
    expect(h.ops.isWorkspaceLoading('ws-1')).toBe(false)
    expect(mockShowWarnToast).not.toHaveBeenCalled()

    const refusal = new Error('refused')
    mockSetWorkspacePinned.mockRejectedValueOnce(refusal)
    await h.ops.setWorkspacePinned('ws-1', false)
    expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('Failed to unpin workspace', refusal)
    expect(h.ops.isWorkspaceLoading('ws-1')).toBe(false)
    h.dispose()
  })
})

describe('useWorkspaceOperations checkout tabs', () => {
  const place = { kind: 'checkout', key: 'k', gitToplevel: '/repo' } as CheckoutPlace

  beforeEach(() => {
    vi.clearAllMocks()
    mockMoveWorkspace.mockResolvedValue({})
  })

  it('moves the tabs without a question, and archives nothing', async () => {
    const moveCheckout = vi.fn(async () => 'ws-new')
    const onConfirmArchiveCheckout = vi.fn(async () => true)
    const h = bulkHarness([], { moveCheckout, onConfirmArchiveCheckout })
    await h.ops.moveCheckoutTabs('ws-1', place)
    expect(moveCheckout).toHaveBeenCalledExactlyOnceWith('ws-1', place, 'open')
    expect(onConfirmArchiveCheckout).not.toHaveBeenCalled()
    expect(mockMoveWorkspace).not.toHaveBeenCalled()
    expect(h.ops.isWorkspaceLoading('ws-1')).toBe(false)
    h.dispose()
  })

  it('archives the new workspace after its own question, and asks no second one', async () => {
    const onConfirmArchive = vi.fn(async () => true)
    const h = bulkHarness([], { moveCheckout: async () => 'ws-new', onConfirmArchiveCheckout: async () => true, onConfirmArchive })
    await h.ops.archiveCheckoutTabs('ws-1', place)
    expect(mockMoveWorkspace).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      workspaceId: 'ws-new',
      sectionId: 's-archived',
      expectedArchiveState: WorkspaceArchiveState.ACTIVE,
    }))
    expect(onConfirmArchive).not.toHaveBeenCalled()
    h.dispose()
  })

  it('does nothing after a cancelled question', async () => {
    const moveCheckout = vi.fn(async () => 'ws-new')
    const h = bulkHarness([], { moveCheckout, onConfirmArchiveCheckout: async () => false })
    await h.ops.archiveCheckoutTabs('ws-1', place)
    expect(moveCheckout).not.toHaveBeenCalled()
    expect(mockMoveWorkspace).not.toHaveBeenCalled()
    h.dispose()
  })

  it('moves nothing when the account changed during the question', async () => {
    const moveCheckout = vi.fn(async () => 'ws-new')
    const h = bulkHarness([], {
      moveCheckout,
      onConfirmArchiveCheckout: async () => {
        h.sectionStore.reset()
        return true
      },
    })
    await h.ops.archiveCheckoutTabs('ws-1', place)
    expect(moveCheckout).not.toHaveBeenCalled()
    h.dispose()
  })

  it('archives nothing when a tab stayed', async () => {
    const h = bulkHarness([], { moveCheckout: async () => undefined, onConfirmArchiveCheckout: async () => true })
    await h.ops.archiveCheckoutTabs('ws-1', place)
    expect(mockMoveWorkspace).not.toHaveBeenCalled()
    h.dispose()
  })
})

// ----- Archived workspaces refuse a rename -----
//
// A Worker does not know the archive, so it accepts the title of an archived
// workspace. Only this guard refuses it, and a row can be dragged onto Archived
// while its inline input is open -- so `renameWorkspace` enforces the guard
// before sending.

describe('useWorkspaceOperations archived rename guard', () => {
  const rename = vi.fn<WorkspaceTitlesStore['rename']>()

  beforeEach(() => {
    vi.clearAllMocks()
    rename.mockResolvedValue({ kind: 'renamed' })
  })

  it('renames a workspace that is not archived', async () => {
    const h = bulkHarness([], { titles: fakeWorkspaceTitles({ rename }) })
    h.sectionStore.setItems([
      item('ws-live', 's-progress', 'p0'),
    ])
    titledWorkspace('ws-live', 'Live')
    await h.ops.renameWorkspace('ws-live', 'Live Renamed')
    expect(rename).toHaveBeenCalledExactlyOnceWith('ws-live', 'Live Renamed', 'change-of-Live')
    h.dispose()
  })

  it('sends no rename when the workspace is archived', async () => {
    const h = bulkHarness(['ws-archived'], { titles: fakeWorkspaceTitles({ rename }) })
    titledWorkspace('ws-archived', 'Archived')
    await h.ops.renameWorkspace('ws-archived', 'a new name')
    expect(rename).not.toHaveBeenCalled()
    h.dispose()
  })

  it('refuses while no machine is online', async () => {
    const [reason, setReason] = createSignal<string | undefined>('No machine is online.')
    const h = harness({ titles: fakeWorkspaceTitles({ rename, renameBlockedReason: reason }) })
    titledWorkspace('ws-live', 'Live')
    await h.ops.renameWorkspace('ws-live', 'New')
    expect(rename).not.toHaveBeenCalled()
    setReason(undefined)
    await h.ops.renameWorkspace('ws-live', 'New')
    expect(rename).toHaveBeenCalledTimes(1)
    h.dispose()
  })
})

// ----- Same-section reordering follows the view order -----
//
// A row drop resolves through the row's own `ws-<id>` droppable, which every
// row registers whatever the sort is. Suppressing the reorder is the HANDLER's
// job: dropping the sortable primitive instead also removed the droppable a
// CROSS-section drop needs to find a row.

describe('useWorkspaceOperations handleWorkspaceDragEnd', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockMoveWorkspace.mockResolvedValue({})
    localStorageClearForTests()
    setStorageAccountForTests('u-1')
    resetWorkspaceListStateForTests()
  })

  function dragHarness(loadSections: () => Promise<void> = async () => {}, pinned: readonly string[] = [], titles = fakeWorkspaceTitles()) {
    const inProgress = section('s-progress', SectionType.WORKSPACES_IN_PROGRESS)
    const archived = section('s-archived', SectionType.WORKSPACES_ARCHIVED)
    return createRoot((dispose) => {
      const sectionStore = createSectionStore()
      sectionStore.setSections([inProgress, archived])
      // The ids are what `handleWorkspaceDragEnd` derives from a droppable:
      // it strips the `ws-` prefix, so a row whose droppable is `ws-a` IS
      // workspace `a`. They used to be stored as `ws-a`, which resolved to
      // nothing -- harmless while every test asserted only a call count, and
      // wrong the moment one asks which section the workspace is in.
      sectionStore.setItems([
        item('a', 's-progress', 'a'),
        item('b', 's-progress', 'b'),
        item('c', '', 'c'),
        item('d', 's-archived', 'a'),
        item('e', 's-archived', 'b'),
      ])
      const ops = useWorkspaceOperations({
        isWorkerOnline: () => true,
        titles,
        workspaces: () => ['a', 'b', 'c', 'd', 'e'].map(id => titledWorkspace(id, id, { pinned: pinned.includes(id) })),
        activeWorkspaceId: () => null,
        sectionStore,
        loadSections,
        onPendingWorkspaceMove: createWorkspaceMoves(sectionStore, loadSections).submit,
        onSelectWorkspace: () => {},
        onRefreshWorkspaces: () => {},
        onDeleteWorkspace: () => {},
        getTabMru: () => undefined,
        getMruVersion: () => 0,
      })
      return { dispose, ops, sectionStore }
    })
  }

  function dragData(h: ReturnType<typeof dragHarness>, from: string, sectionId: string, groupRows?: readonly string[]) {
    const rows = h.ops.getWorkspacesForGroup(sectionId, h.ops.buildSectionGroups(h.sectionStore.state.sections))
    const pinned = rows.find(row => row.id === from)?.pinned ?? false
    const group = groupRows ? 'repository:repo' as const : undefined
    const scope = {
      pinned,
      archived: sectionId === 's-archived',
      group,
      peers: groupRows ?? rows.filter(row => row.pinned === pinned).map(row => row.id),
    }
    return { sectionId, groupRows: () => groupRows, scope: () => scope, liveGroup: (id: string) => groupRows?.includes(id) ? group : undefined }
  }

  /** One row dropped onto another, as solid-dnd reports it. */
  function drop(h: ReturnType<typeof dragHarness>, from: string, fromSection: string, onto: string, ontoSection: string, groupRows?: readonly string[]) {
    h.ops.handleWorkspaceDragEnd({
      draggable: {
        id: `ws-${from}`,
        data: dragData(h, from, fromSection, groupRows),
      },
      droppable: {
        id: `ws-${onto}`,
        data: { sectionId: ontoSection },
      },
    } as never)
  }

  it('reorders inside one group, and ignores a drop on a row of the other group', async () => {
    const h = dragHarness(undefined, ['a'])
    drop(h, 'a', 's-progress', 'b', 's-progress')
    drop(h, 'b', 's-progress', 'a', 's-progress')
    expect(mockMoveWorkspace).not.toHaveBeenCalled()
    drop(h, 'b', 's-progress', 'c', 's-progress')
    expect(mockMoveWorkspace).toHaveBeenCalledOnce()
    // The archive has no groups.
    drop(h, 'a', 's-progress', 'd', 's-archived')
    await settle()
    expect(mockMoveWorkspace).toHaveBeenCalledTimes(2)
    h.dispose()
  })

  // The list is a, b, c, and "a" and "c" are in one group of the sidebar.
  it.each<[string, string, string, string[], object | undefined]>([
    ['down, directly after its target', 'a', 'c', ['a', 'c'], { anchorWorkspaceId: 'c', afterAnchor: true }],
    ['to the top of the group, before its first other row', 'c', 'a', ['a', 'c'], { anchorWorkspaceId: 'a', afterAnchor: false }],
    ['onto a row of another group', 'c', 'b', ['a', 'c'], undefined],
  ])('moves a row of a repository %s', async (_, from, onto, group, anchor) => {
    const h = dragHarness()
    drop(h, from, 's-progress', onto, 's-progress', group)
    await settle()
    if (anchor)
      expect(mockMoveWorkspace).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ workspaceId: from, ...anchor }))
    else
      expect(mockMoveWorkspace).not.toHaveBeenCalled()
    h.dispose()
  })

  it.each(['pointer', 'keyboard'])('uses the same repository anchor for %s with an interleaved workspace', async (input) => {
    const h = dragHarness()
    h.sectionStore.setItems([item('a', 's-progress', 'a'), item('b', 's-progress', 'b'), item('c', 's-progress', 'c'), item('d', 's-progress', 'd')])
    // "b" belongs to another group, and it stands between "a" and "c".
    const group = ['a', 'c', 'd']
    if (input === 'keyboard')
      h.ops.reorderWorkspace('d', 's-progress', 'c', dragData(h, 'd', 's-progress', group))
    else
      drop(h, 'd', 's-progress', 'c', 's-progress', group)
    expect(h.ops.buildSectionGroups(h.sectionStore.state.sections)[0]!.workspaces.slice(0, 4).map(row => row.id)).toEqual(['a', 'd', 'b', 'c'])
    expect(mockMoveWorkspace).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ anchorWorkspaceId: 'a', afterAnchor: true }))
    await settle()
    h.dispose()
  })

  it('keeps actions available and ignores a drag failure after reset', async () => {
    const held = deferred<unknown>()
    const reload = vi.fn(async () => {})
    mockMoveWorkspace.mockReturnValueOnce(held.promise)
    const h = dragHarness(reload)
    drop(h, 'a', 's-progress', 'c', 's-progress')
    expect(h.ops.isWorkspaceLoading('a')).toBe(false)
    h.sectionStore.reset()
    held.reject(new Error('old account'))
    await settle()
    expect(h.ops.isWorkspaceLoading('a')).toBe(false)
    expect(reload).not.toHaveBeenCalled()
    expect(mockShowWarnToast).not.toHaveBeenCalled()
    h.dispose()
  })

  it('discards a queued reorder when both peers become pinned', async () => {
    const first = deferred<unknown>()
    mockMoveWorkspace.mockReturnValueOnce(first.promise)
    const pinned: string[] = []
    const h = dragHarness(undefined, pinned)
    drop(h, 'a', 's-progress', 'b', 's-progress')
    drop(h, 'b', 's-progress', 'c', 's-progress')
    pinned.push('b', 'c')
    first.resolve({})
    await settle()
    expect(mockMoveWorkspace).toHaveBeenCalledOnce()
    expect(mockMoveWorkspace.mock.calls[0]![0]).toMatchObject({ expectedPinned: false })
    h.dispose()
  })

  it.each(['pinned', 'group'])('refuses a reorder after the captured %s changes before release', async (changed) => {
    const pinned = changed === 'pinned' ? ['a', 'b'] : []
    const h = dragHarness(undefined, pinned)
    h.ops.handleWorkspaceDragEnd({
      draggable: {
        id: 'ws-a',
        data: {
          sectionId: 's-progress',
          groupRows: () => changed === 'group' ? ['a', 'b'] : undefined,
          scope: () => ({
            pinned: false,
            archived: false,
            group: changed === 'group' ? 'repository:original' : undefined,
            peers: ['a', 'b'],
          }),
          liveGroup: () => changed === 'group' ? 'repository:other' : undefined,
        },
      },
      droppable: { id: 'ws-b', data: { sectionId: 's-progress' } },
    } as never)
    await settle()
    expect(mockMoveWorkspace).not.toHaveBeenCalled()
    h.dispose()
  })

  it('refuses a pointer reorder while its Automation deletion is in progress', async () => {
    const automation = { automationId: 'auto-a', workerId: 'machine', workspaceId: 'a', name: 'A' }
    const h = dragHarness(undefined, [], fakeWorkspaceTitles({
      automationOf: ({ id }) => id === 'a' ? automation : undefined,
    }))
    const held = deferred<{ keptFolders: [] }>()
    automationRpc.changeAutomationState.mockReturnValueOnce(held.promise)
    const deletion = deleteOnMachines(automation)
    try {
      drop(h, 'a', 's-progress', 'b', 's-progress')
      expect(mockMoveWorkspace).not.toHaveBeenCalled()
    }
    finally {
      held.resolve({ keptFolders: [] })
      await deletion
      h.dispose()
    }
  })

  it('discards a queued reorder after the displayed repository membership changes', async () => {
    const first = deferred<unknown>()
    mockMoveWorkspace.mockReturnValueOnce(first.promise)
    const h = dragHarness()
    drop(h, 'a', 's-progress', 'b', 's-progress')
    const data = dragData(h, 'b', 's-progress', ['b', 'c'])
    let groupChanged = false
    h.ops.reorderWorkspace('b', 's-progress', 'c', {
      ...data,
      liveGroup: id => groupChanged && id === 'b' ? 'repository:another' : data.liveGroup(id),
    })
    groupChanged = true
    first.resolve({})
    await settle()
    expect(mockMoveWorkspace).toHaveBeenCalledOnce()
    h.dispose()
  })

  it('preserves implicit placement when reordering ranked rows', () => {
    const h = dragHarness()
    h.sectionStore.setItems([
      item('a', '', 'n'),
      item('b', '', 't'),
      item('c', '', 'w'),
    ])
    drop(h, 'c', 's-progress', 'b', 's-progress')
    const rows = h.ops.buildSectionGroups(h.sectionStore.state.sections)[0]!.workspaces
    expect(rows.slice(0, 3).map(row => row.id)).toEqual(['a', 'c', 'b'])
    expect(h.sectionStore.getItemsForSection('').map(row => row.workspaceId)).toEqual(['a', 'c', 'b'])
    expect(mockMoveWorkspace).toHaveBeenCalledWith(expect.objectContaining({
      anchorWorkspaceId: 'b',
      afterAnchor: false,
    }))
    h.dispose()
  })

  it('ignores a drop onto a workspace with no rank', () => {
    const h = dragHarness()
    h.sectionStore.setItems([
      item('a', 's-progress', 'n'),
      item('b', '', 'n'),
      item('c', '', 't'),
    ])
    drop(h, 'c', 's-progress', 'd', 's-progress')
    expect(h.sectionStore.getSectionForWorkspace('c')).toBe('')
    expect(mockMoveWorkspace).not.toHaveBeenCalled()
    h.dispose()
  })

  it('uses rank order even when the locale sorts y before w', () => {
    const h = dragHarness()
    const collator = new Intl.Collator('lt')
    const compare = vi.spyOn(String.prototype, 'localeCompare').mockImplementation(function (this: string, other) {
      return collator.compare(this, other)
    })
    try {
      h.sectionStore.setItems([
        item('a', 's-progress', 'w'),
        item('b', 's-progress', 'x'),
        item('c', 's-progress', 'y'),
      ])
      const order = () => h.ops.buildSectionGroups(h.sectionStore.state.sections)[0]!.workspaces.slice(0, 3).map(w => w.id)
      expect(order()).toEqual(['a', 'b', 'c'])
      drop(h, 'c', 's-progress', 'b', 's-progress')
      expect(order()).toEqual(['a', 'c', 'b'])
    }
    finally {
      compare.mockRestore()
      h.dispose()
    }
  })

  it('uses the target rank for implicit placements in Workspaces', () => {
    const h = dragHarness()
    h.sectionStore.setItems([
      item('a', 's-progress', 'n'),
      item('c', '', 'n'),
      item('b', '', 't'),
    ])
    drop(h, 'a', 's-progress', 'c', 's-progress')
    const target = h.ops.buildSectionGroups(h.sectionStore.state.sections)[0]!.workspaces
    expect(target.slice(0, 3).map(item => item.id)).toEqual(['c', 'a', 'b'])
    expect(h.sectionStore.getSectionForWorkspace('a')).toBe('s-progress')
    expect(h.sectionStore.assignments().get('a')?.position).toBe('q')
    expect(mockMoveWorkspace).toHaveBeenCalledWith(expect.objectContaining({
      sectionId: 's-progress',
      anchorWorkspaceId: 'c',
      afterAnchor: true,
    }))
    h.dispose()
  })

  it('reorders within a section under the default manual sort', () => {
    const h = dragHarness()
    drop(h, 'a', 's-progress', 'b', 's-progress')
    expect(mockMoveWorkspace).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      workspaceId: 'a',
      sectionId: 's-progress',
      anchorWorkspaceId: 'b',
      expectedPinned: false,
      expectedArchiveState: WorkspaceArchiveState.ACTIVE,
    }))
    h.dispose()
  })

  // The drop writes the store first, so a refusal must put the stored order
  // back. A stale sidebar is the case that reaches it: another device archived
  // the workspace, and the Hub refuses a reorder that states the active side.
  it('reloads the sections when the hub refuses a reorder', async () => {
    mockMoveWorkspace.mockRejectedValue(new Error('the workspace is archived'))
    let reloads = 0
    const h = dragHarness(async () => {
      reloads += 1
    })
    drop(h, 'a', 's-progress', 'b', 's-progress')
    await vi.waitFor(() => expect(reloads).toBe(1))
    expect(mockShowWarnToast).toHaveBeenCalledExactlyOnceWith('The Hub did not confirm the workspace order. Check the sidebar.')
    expect(h.ops.isWorkspaceLoading('a')).toBe(false)
    h.dispose()
  })

  it('does not reorder within a section while a non-manual sort is active', () => {
    const h = dragHarness()
    setWorkspaceSortOrder({ key: 'name', direction: 'asc' })
    drop(h, 'a', 's-progress', 'b', 's-progress')
    expect(mockMoveWorkspace).not.toHaveBeenCalled()
    h.dispose()
  })

  it('does not reorder within a section while that section is filtered', () => {
    const h = dragHarness()
    toggleSectionFilter('s-progress')
    setSectionFilterQuery('s-progress', 'a')
    drop(h, 'a', 's-progress', 'b', 's-progress')
    expect(mockMoveWorkspace).not.toHaveBeenCalled()
    h.dispose()
  })

  for (const mode of ['sorted', 'filtered']) {
    it(`keeps the target row when archiving from a ${mode} list`, async () => {
      const h = dragHarness()
      if (mode === 'sorted') {
        setWorkspaceSortOrder({ key: 'name', direction: 'asc' })
      }
      else {
        toggleSectionFilter('s-progress')
        setSectionFilterQuery('s-progress', 'a')
      }
      drop(h, 'a', 's-progress', 'd', 's-archived')
      await settle()
      expect(mockMoveWorkspace).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
        sectionId: 's-archived',
        anchorWorkspaceId: 'd',
        expectedArchiveState: WorkspaceArchiveState.ACTIVE,
      }))
      h.dispose()
    })
  }

  // A drag across the archive boundary runs the lifecycle flow, with the drop
  // position, in both directions.
  it('unarchives a workspace dragged OUT of the archive', async () => {
    const h = dragHarness()
    drop(h, 'd', 's-archived', 'a', 's-progress')
    await Promise.resolve()
    // The drop POSITION rides along, so the row lands where the user dropped
    // it instead of at the destination's end.
    expect(mockMoveWorkspace).toHaveBeenCalledWith(expect.objectContaining({
      workspaceId: 'd',
      sectionId: 's-progress',
      anchorWorkspaceId: 'a',
      expectedArchiveState: WorkspaceArchiveState.ARCHIVED,
    }))
    h.dispose()
  })

  it('archives a workspace dragged INTO the archive', async () => {
    const h = dragHarness()
    drop(h, 'a', 's-progress', 'd', 's-archived')
    await Promise.resolve()
    expect(mockMoveWorkspace).toHaveBeenCalledWith(expect.objectContaining({
      workspaceId: 'a',
      sectionId: 's-archived',
      anchorWorkspaceId: 'd',
      expectedArchiveState: WorkspaceArchiveState.ACTIVE,
    }))
    h.dispose()
  })

  // Both rows are already archived, so nothing crosses. Reading the DESTINATION
  // alone would send this through the archive flow and ask the user to confirm
  // archiving a workspace that is already archived.
  it('reorders inside the archive without a lifecycle call', async () => {
    const h = dragHarness()
    drop(h, 'e', 's-archived', 'd', 's-archived')
    await Promise.resolve()
    expect(mockMoveWorkspace).toHaveBeenCalledOnce()
    expect(mockMoveWorkspace.mock.calls[0]?.[0]).toMatchObject({
      workspaceId: 'e',
      sectionId: 's-archived',
      expectedArchiveState: WorkspaceArchiveState.ARCHIVED,
    })
    h.dispose()
  })
})

describe('useWorkspaceOperations sync client identity', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockMoveWorkspace.mockResolvedValue({})
    mockDeleteWorkspace.mockResolvedValue({ workerTabs: [] })
    mockCleanupWorkspace.mockResolvedValue(create(CleanupWorkspaceResponseSchema))
  })

  it('stamps workspaces lane clientId and strictly monotonic clientSeq across write RPCs', async () => {
    resetTabInstanceIdForTest('tab-ws-ops')
    const expectedClientId = laneClientId('workspaces')
    expect(expectedClientId).toBe('tab-ws-ops:workspaces')

    const h = bulkHarness([])
    try {
      await h.ops.archiveWorkspace('w1')
      await h.ops.deleteWorkspace('w1')

      const moveReq = mockMoveWorkspace.mock.calls[0]?.[0]
      const deleteReq = mockDeleteWorkspace.mock.calls[0]?.[0]

      expect(moveReq?.clientId).toBe(expectedClientId)
      expect(deleteReq?.clientId).toBe(expectedClientId)

      expect(typeof moveReq?.clientSeq).toBe('bigint')
      expect(typeof deleteReq?.clientSeq).toBe('bigint')
      expect(moveReq!.clientSeq!).toBeGreaterThan(0n)
      expect(deleteReq!.clientSeq!).toBeGreaterThan(moveReq!.clientSeq!)
    }
    finally {
      h.dispose()
    }
  })
})

describe('useWorkspaceOperations with the workspace of an Automation', () => {
  /** Each workspace whose ID starts with "a" belongs to an Automation. The machine stands after the dash. */
  const automationTitles = (overrides: Partial<WorkspaceTitlesStore> = {}) => fakeWorkspaceTitles({
    titleOf: ({ id }) => ({ kind: 'known', title: `Name of ${id}`, changeId: 'c' }),
    automationOf: ({ id }) => id.startsWith('a') ? { automationId: `automation-${id}`, workerId: id.split('-')[1]! } : undefined,
    ...overrides,
  })
  const deletions = () => automationRpc.changeAutomationState.mock.calls.map(([workerId, request]) => [workerId, request])
  const warnings = () => mockShowWarnToast.mock.calls.map(([message]) => message as string)
  const present = (name: string, revision = 7n) => ({ automation: { automationId: 'automation-a-mini', revision }, spec: automationSpec({ name }) })

  beforeEach(() => {
    vi.clearAllMocks()
    automationRpc.changeAutomationState.mockResolvedValue({ keptFolders: [] })
    automationRpc.saveAutomation.mockResolvedValue({ faults: [] })
    for (const id of ['mini', 'build'])
      workerInfoStore.applyIdentity(id, { name: id === 'mini' ? 'mac-mini' : 'build-server' })
  })

  it('empties the archive through each machine, and says which Automations stay', async () => {
    const onDeleteWorkspace = vi.fn()
    const h = bulkHarness(['u1', 'a-mini', 'u2', 'a-build'], { titles: automationTitles(), isWorkerOnline: id => id === 'mini', onDeleteWorkspace })
    await h.ops.emptyArchive()
    expect(mockDeleteWorkspace.mock.calls.map(([request]) => request.workspaceId)).toEqual(['u1', 'u2'])
    // Without its family and without its scratch folders.
    expect(deletions()).toEqual([['mini', { automationId: 'automation-a-mini', kind: AutomationChangeKind.DELETE, family: false, deleteScratch: false }]])
    expect(warnings()).toEqual(['1 Automation stays in the archive, because build-server is offline.'])
    expect(onDeleteWorkspace.mock.calls).toEqual([['u1'], ['a-mini'], ['u2']])
    h.dispose()
  })

  it('names each offline machine one time', async () => {
    const h = bulkHarness(['a-mini', 'a-build', 'a2-build'], { titles: automationTitles(), isWorkerOnline: () => false })
    await h.ops.emptyArchive()
    expect(warnings()).toEqual(['3 Automations stay in the archive, because mac-mini and build-server are offline.'])
    expect(deletions()).toEqual([])
    h.dispose()
  })

  it('goes on after an Automation that its machine does not delete', async () => {
    automationRpc.changeAutomationState.mockRejectedValue(new ChannelError('rpc', 'The disk is full.', { code: Code.Internal }))
    const h = bulkHarness(['a-mini', 'u1'], { titles: automationTitles() })
    await h.ops.emptyArchive()
    expect(warnings()).toEqual(['LeapMux could not delete “Name of a-mini”. The disk is full.'])
    expect(mockDeleteWorkspace).toHaveBeenCalledOnce()
    expect(h.ops.isWorkspaceLoading('a-mini')).toBe(false)
    h.dispose()
  })

  it('asks the dialog of an Automation, and never deletes its workspace at the Hub alone', async () => {
    const deleteAutomation = vi.fn(async () => true)
    const onConfirmDelete = vi.fn(async () => ({ scratchFolders: [] }))
    const h = harness({ titles: automationTitles(), onConfirmDelete })
    createRoot((dispose) => {
      provideAutomationShell({ deleteAutomation, openRun: () => {}, openWorkspace: () => {} })
      onTestFinished(dispose)
    })
    await h.ops.deleteWorkspace('a-mini')
    expect(deleteAutomation).toHaveBeenCalledExactlyOnceWith({ automationId: 'automation-a-mini', workerId: 'mini', workspaceId: 'a-mini', name: 'Name of a-mini' })
    expect([onConfirmDelete, mockDeleteWorkspace].map(call => call.mock.calls)).toEqual([[], []])
    h.dispose()
  })

  describe('rename', () => {
    const rename = async (typed: string, options: HarnessOpts = {}) => {
      const renameTitle = vi.fn(async () => ({ kind: 'renamed' as const }))
      const h = harness({ titles: automationTitles({ rename: renameTitle }), ...options })
      ws('a-mini')
      await h.ops.renameWorkspace('a-mini', typed)
      expect(renameTitle, 'only the machine changes the title of such a workspace').not.toHaveBeenCalled()
      h.dispose()
    }

    it('saves the Automation with the new name and the revision', async () => {
      automationRpc.getAutomation.mockResolvedValue(present('Name of a-mini'))
      await rename('New name')
      expect(automationRpc.saveAutomation).toHaveBeenCalledExactlyOnceWith('mini', { automationId: 'automation-a-mini', expectedRevision: 7n, spec: expect.objectContaining({ name: 'New name' }) })
      expect(warnings()).toEqual([])
    })

    it('says which name another device gave it', async () => {
      automationRpc.getAutomation.mockResolvedValue(present('Theirs'))
      await rename('New name')
      expect(automationRpc.saveAutomation).not.toHaveBeenCalled()
      expect(warnings()).toEqual(['Another device renamed this Automation to "Theirs".'])
    })

    it('is off with its reason while the machine is offline', async () => {
      const h = harness({ titles: automationTitles(), isWorkerOnline: () => false })
      expect(h.ops.renameBlockedReason(ws('a-mini'))).toBe('mac-mini is offline.')
      expect(h.ops.renameBlockedReason(ws('u1'))).toBeUndefined()
      await h.ops.renameWorkspace('a-mini', 'New name')
      expect(automationRpc.getAutomation).not.toHaveBeenCalled()
      h.dispose()
    })
  })

  it('blocks deleting an Automation workspace when forAutomation is set even if automationOf is unknown offline', async () => {
    const onConfirmDelete = vi.fn()
    const autoWs = create(WorkspaceSchema, { id: 'auto-offline', forAutomation: true })
    const h = createRoot((dispose) => {
      const sectionStore = createSectionStore()
      const archived = section('s-archived', SectionType.WORKSPACES_ARCHIVED)
      sectionStore.setSections([section('s-progress', SectionType.WORKSPACES_IN_PROGRESS), archived])
      sectionStore.setItems([item('auto-offline', 's-archived', 'p0')])
      const ops = useWorkspaceOperations({
        isWorkerOnline: () => false,
        titles: fakeWorkspaceTitles(),
        workspaces: () => [autoWs],
        activeWorkspaceId: () => null,
        sectionStore,
        loadSections: async () => {},
        onSelectWorkspace: () => {},
        onRefreshWorkspaces: () => {},
        onDeleteWorkspace: () => {},
        onConfirmDelete,
        onConfirmEmptyArchive: async () => true,
        getTabMru: () => undefined,
        getMruVersion: () => 0,
      })
      return { dispose, ops }
    })

    await h.ops.deleteWorkspace('auto-offline')
    expect(onConfirmDelete).not.toHaveBeenCalled()
    expect(mockDeleteWorkspace).not.toHaveBeenCalled()
    expect(warnings()).toEqual(['LeapMux cannot delete this Automation while its machine is offline.'])

    mockShowWarnToast.mockClear()
    await h.ops.emptyArchive()
    expect(mockDeleteWorkspace).not.toHaveBeenCalled()
    expect(warnings()).toEqual(['1 Automation stays in the archive, because its machine is offline.'])
    h.dispose()
  })
})
