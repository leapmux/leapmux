import type { SectionDefContext } from './buildSectionDef'
import type { MarkdownLocalLinkContextValue } from '~/components/chat/markdownLocalLinks'
import type { FilesSectionProps } from '~/components/tree/FilesSection'
import type { AttentionItem } from '~/components/workspace/attentionQueue'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useMarkdownLocalLinks } from '~/components/chat/markdownLocalLinks'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { SectionSchema, SectionType } from '~/generated/proto/leapmux/v1/section_pb'
import { buildSectionDef, SECTION_DEFAULT_SIZES } from './buildSectionDef'

const captured = vi.hoisted(() => ({
  todosMounts: 0,
  localLinkCtx: undefined as MarkdownLocalLinkContextValue | undefined,
  filesProps: undefined as FilesSectionProps | undefined,
  isLocalWorkerFn: undefined as ((workerId: string) => boolean) | undefined,
}))

vi.mock('~/components/workspace/WorkspaceSectionContent', () => ({
  WorkspaceSectionContent: (props: { isLocalWorkerFn?: (workerId: string) => boolean }) => {
    captured.isLocalWorkerFn = props.isLocalWorkerFn
    const el = document.createElement('div')
    el.dataset.testid = 'mock-workspace-section'
    return el
  },
}))

vi.mock('~/components/todo/GoalsAndTodos', () => ({
  GoalsAndTodos: () => {
    captured.todosMounts += 1
    captured.localLinkCtx = useMarkdownLocalLinks()
    const el = document.createElement('div')
    el.dataset.testid = 'mock-goals-and-todos'
    return el
  },
}))

vi.mock('~/components/tree/FilesSection', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/components/tree/FilesSection')>()
  return {
    ...actual,
    FilesSection: (props: FilesSectionProps) => {
      captured.filesProps = props
      const el = document.createElement('div')
      el.dataset.testid = 'mock-files-section'
      return el
    },
  }
})

/** A context with only the fields the section under test reads. Preserves getter descriptors on `over`. */
function context(over: Partial<SectionDefContext> = {}): SectionDefContext {
  const base = {
    activeTodos: [],
    activeGoal: {
      progress: {},
      actions: ['set'],
    },
    showGoalsAndTodos: true,
    showBackgroundTasks: true,
    activeBackgroundTasks: [],
    activeBackgroundTasksFailed: false,
    showNeedsAttention: false,
    attentionItems: [],
  }
  return Object.defineProperties(base, Object.getOwnPropertyDescriptors(over)) as unknown as SectionDefContext
}

function sectionOf(sectionType: SectionType, name: string) {
  return create(SectionSchema, { id: `s-${sectionType}`, name, sectionType })
}

describe('section default sizes', () => {
  /**
   * The definition each sidebar actually reads, not the table's own literals.
   * Asserting the constant against the numbers it declares three lines away
   * exercises nothing: deleting every `defaultSize:` line still passed.
   */
  it('puts the declared size of each section type on its definition', () => {
    expect(buildSectionDef(sectionOf(SectionType.TODOS, 'Goals & To-dos'), context()).defaultSize)
      .toBe(SECTION_DEFAULT_SIZES[SectionType.TODOS])
    expect(buildSectionDef(sectionOf(SectionType.BACKGROUND_TASKS, 'Background tasks'), context()).defaultSize)
      .toBe(SECTION_DEFAULT_SIZES[SectionType.BACKGROUND_TASKS])
    expect(buildSectionDef(sectionOf(SectionType.NEEDS_ATTENTION, 'Needs attention'), context()).defaultSize)
      .toBe(SECTION_DEFAULT_SIZES[SectionType.NEEDS_ATTENTION])
  })

  it('uses the requested 0.55:0.20:0.25 right-sidebar ratio', () => {
    expect([
      SECTION_DEFAULT_SIZES[SectionType.FILES],
      SECTION_DEFAULT_SIZES[SectionType.TODOS],
      SECTION_DEFAULT_SIZES[SectionType.BACKGROUND_TASKS],
    ]).toEqual([0.55, 0.2, 0.25])
  })

  // A workspace section declares nothing, and distributeSectionSizes gives it a
  // share of what the declared ones leave. A number here would over-subscribe
  // the sidebar the moment a second workspace section appeared.
  it('declares no size for a workspace section', () => {
    expect(SECTION_DEFAULT_SIZES[SectionType.WORKSPACES_CUSTOM]).toBeUndefined()
  })

  it('renders no 0/0 rail badge for a goal-only section', () => {
    const definition = buildSectionDef(sectionOf(SectionType.TODOS, 'Goals & To-dos'), context())
    const { container } = render(() => definition.railBadge?.())
    expect(container.textContent).toBe('')
  })

  it('builds Needs attention with reactive visibility, count badges, and Clear done header action', async () => {
    const makeAttention = (id: string, dismissable: boolean): AttentionItem => ({
      key: `${TabType.AGENT}:${id}`,
      tab: {
        type: TabType.AGENT,
        id,
        title: `Agent ${id}`,
        workspaceId: 'ws-1',
        tileId: 'tile-1',
        position: '0',
      } as Tab,
      workspaceId: 'ws-1',
      workspaceTitle: 'Work',
      tier: dismissable
        ? 'ready'
        : 'action',
      reasonLabel: dismissable
        ? 'Ready'
        : 'Needs permission',
      subtitle: 'Work · app/main',
      pendingCount: dismissable
        ? 0
        : 1,
      timestamp: 100,
      dismissable,
    })

    const [items, setItems] = createSignal<AttentionItem[]>([
      makeAttention('a1', false),
    ])
    const onClearDismissableAttention = vi.fn()
    const ctx = context({
      get showNeedsAttention() { return items().length > 0 },
      get attentionItems() { return items() },
      onClearDismissableAttention,
    })
    const def = buildSectionDef(sectionOf(SectionType.NEEDS_ATTENTION, 'Needs attention'), ctx)

    expect(def.visible).toBe(true)
    expect(def.testId).toBe('section-header-needs_attention')

    const rail = render(() => def.railBadge?.())
    expect(rail.container.textContent).toBe('1')

    const actions = render(() => def.headerActions?.())
    expect(actions.queryByTestId('needs-attention-clear-done')).toBeNull()

    // Adding a dismissable item toggles Clear done reactively without remounting headerActions.
    setItems([
      makeAttention('a1', false),
      makeAttention('a2', true),
    ])
    expect(rail.container.textContent).toBe('2')
    const clearBtn = screen.getByTestId('needs-attention-clear-done')
    await fireEvent.click(clearBtn)
    expect(onClearDismissableAttention).toHaveBeenCalledTimes(1)

    setItems([])
    expect(rail.container.textContent).toBe('')
    expect(actions.queryByTestId('needs-attention-clear-done')).toBeNull()
  })
})

describe('local link context and directory reveal forwarding', () => {
  beforeEach(() => {
    captured.todosMounts = 0
    captured.localLinkCtx = undefined
    captured.filesProps = undefined
  })

  it('provides a reactive MarkdownLocalLinkProvider to GoalsAndTodos when onActivateLocalLink is present', () => {
    const [workerId, setWorkerId] = createSignal('w-1')
    const [workingDir, setWorkingDir] = createSignal('/repo-a')
    const [homeDir, setHomeDir] = createSignal('/home/alice')
    const [os, setOs] = createSignal('linux')
    const onActivateLocalLink = vi.fn()

    const ctx = context({
      get workerId() { return workerId() },
      get workingDir() { return workingDir() },
      get homeDir() { return homeDir() },
      workerInfoFn: () => ({
        os: os(),
      } as ReturnType<SectionDefContext['workerInfoFn']>),
      onActivateLocalLink,
    })

    const definition = buildSectionDef(sectionOf(SectionType.TODOS, 'Goals & To-dos'), ctx)
    render(() => definition.content())

    expect(captured.todosMounts).toBe(1)
    expect(captured.localLinkCtx).toBeDefined()
    expect(captured.localLinkCtx?.workerId).toBe('w-1')
    expect(captured.localLinkCtx?.baseDir).toBe('/repo-a')
    expect(captured.localLinkCtx?.workingDir).toBe('/repo-a')
    expect(captured.localLinkCtx?.homeDir).toBe('/home/alice')
    expect(captured.localLinkCtx?.flavor).toBe('posix')

    // Reactive updates propagate through getters without remounting GoalsAndTodos.
    setWorkerId('w-2')
    setWorkingDir('C:\\RepoB')
    setHomeDir('C:\\Users\\Alice')
    setOs('windows')

    expect(captured.todosMounts).toBe(1)
    expect(captured.localLinkCtx?.workerId).toBe('w-2')
    expect(captured.localLinkCtx?.baseDir).toBe('C:\\RepoB')
    expect(captured.localLinkCtx?.workingDir).toBe('C:\\RepoB')
    expect(captured.localLinkCtx?.homeDir).toBe('C:\\Users\\Alice')
    expect(captured.localLinkCtx?.flavor).toBe('win32')

    captured.localLinkCtx?.onActivate('./notes.md')
    expect(onActivateLocalLink).toHaveBeenCalledWith('./notes.md', {
      workerId: 'w-2',
      baseDir: 'C:\\RepoB',
      workingDir: 'C:\\RepoB',
      homeDir: 'C:\\Users\\Alice',
      flavor: 'win32',
    })
  })

  it('reactively activates and deactivates local links when onActivateLocalLink changes after mount', () => {
    const onActivateLocalLink = vi.fn()
    const [handler, setHandler] = createSignal<SectionDefContext['onActivateLocalLink']>(undefined)
    const ctx = context({
      workerId: 'w-1',
      workingDir: '/repo',
      homeDir: '/home/alice',
      workerInfoFn: () => ({ os: 'linux' } as ReturnType<SectionDefContext['workerInfoFn']>),
      get onActivateLocalLink() { return handler() },
    })

    const definition = buildSectionDef(sectionOf(SectionType.TODOS, 'Goals & To-dos'), ctx)
    render(() => definition.content())

    expect(captured.todosMounts).toBe(1)
    expect(captured.localLinkCtx?.workerId ?? '').toBe('')

    setHandler(() => onActivateLocalLink)
    expect(captured.todosMounts).toBe(1)
    expect(captured.localLinkCtx?.workerId).toBe('w-1')

    captured.localLinkCtx?.onActivate('./a.md')
    expect(onActivateLocalLink).toHaveBeenCalledTimes(1)

    setHandler(undefined)
    expect(captured.localLinkCtx?.workerId ?? '').toBe('')
  })

  it('forwards directoryReveal and onDirectoryRevealHandled to FilesSection', () => {
    const [reveal, setReveal] = createSignal<{ path: string, nonce: number } | undefined>({
      path: '/repo/docs',
      nonce: 3,
    })
    const onDirectoryRevealHandled = vi.fn()
    const ctx = context({
      workerId: 'w-1',
      workingDir: '/repo',
      homeDir: '/home/alice',
      fileTreePath: '/repo',
      onFileSelect: () => {},
      activeTabReady: true,
      workerInfoFn: () => ({ os: 'linux' } as ReturnType<SectionDefContext['workerInfoFn']>),
      setFilesSectionHandle: () => {},
      get directoryReveal() { return reveal() },
      onDirectoryRevealHandled,
    })

    const definition = buildSectionDef(sectionOf(SectionType.FILES, 'Files'), ctx)
    render(() => definition.content())

    expect(captured.filesProps?.directoryReveal).toEqual({ path: '/repo/docs', nonce: 3 })
    expect(captured.filesProps?.onDirectoryRevealHandled).toBe(onDirectoryRevealHandled)

    setReveal({ path: '/repo/src', nonce: 4 })
    expect(captured.filesProps?.directoryReveal).toEqual({ path: '/repo/src', nonce: 4 })
  })
})

describe('workers section header actions', () => {
  it('renders both connect ssh and register worker buttons without altering sidebar-register-worker', () => {
    const onOpenConnect = vi.fn()
    const onRegisterWorker = vi.fn()
    const ctx = context({
      workers: [],
      sshHosts: [],
      sshHostActions: {
        onOpenConnect,
        onConnect: vi.fn(),
        onDisconnect: vi.fn(),
        onEdit: vi.fn(),
        onRemove: vi.fn(),
        onVerifyKey: vi.fn(),
      },
      onRegisterWorker,
    })

    const definition = buildSectionDef(sectionOf(SectionType.WORKERS, 'Workers'), ctx)
    const { getByTestId } = render(() => definition.headerActions?.())

    const sshBtn = getByTestId('sidebar-connect-ssh')
    const registerBtn = getByTestId('sidebar-register-worker')
    expect(sshBtn).toBeInTheDocument()
    expect(registerBtn).toBeInTheDocument()

    sshBtn.click()
    registerBtn.click()
    expect(onOpenConnect).toHaveBeenCalledOnce()
    expect(onRegisterWorker).toHaveBeenCalledOnce()
  })

  it('threads reactive localWorkerId into WorkspaceSectionContent isLocalWorkerFn', () => {
    captured.isLocalWorkerFn = undefined
    const [localId, setLocalId] = createSignal('')
    const section = sectionOf(SectionType.WORKSPACES_IN_PROGRESS, 'Workspaces')
    const ctx = context({
      sectionStore: {
        state: {
          sections: [section],
        },
      } as unknown as SectionDefContext['sectionStore'],
      getWorkspacesForGroup: () => [],
      activeWorkspaceId: null,
      wsOps: {
        startRename: vi.fn(),
        moveWorkspace: vi.fn(),
        archiveWorkspace: vi.fn(),
        unarchiveWorkspace: vi.fn(),
        deleteWorkspace: vi.fn(),
        isWorkspaceArchived: () => false,
        renamingWorkspaceId: () => null,
        renameValue: () => '',
        onRenameInput: vi.fn(),
        commitRename: vi.fn(),
        cancelRename: vi.fn(),
        isWorkspaceLoading: () => false,
      } as unknown as SectionDefContext['wsOps'],
      workers: [
        { id: 'dist-local', autoRegistered: false } as SectionDefContext['workers'][number],
        { id: 'remote-1', autoRegistered: false } as SectionDefContext['workers'][number],
      ],
      localSolo: false,
      get localWorkerId() { return localId() },
    })

    const definition = buildSectionDef(section, ctx)
    render(() => definition.content())

    expect(captured.isLocalWorkerFn).toBeTypeOf('function')
    expect(captured.isLocalWorkerFn!('dist-local')).toBe(false)
    expect(captured.isLocalWorkerFn!('remote-1')).toBe(false)

    setLocalId('dist-local')
    expect(captured.isLocalWorkerFn!('dist-local')).toBe(true)
    expect(captured.isLocalWorkerFn!('remote-1')).toBe(false)

    setLocalId('')
    expect(captured.isLocalWorkerFn!('dist-local')).toBe(false)
  })
})
