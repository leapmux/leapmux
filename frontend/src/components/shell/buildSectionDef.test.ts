import type { SectionDefContext } from './buildSectionDef'
import type { ArtifactsSectionProps } from '~/components/artifacts/ArtifactsSection'
import type { MarkdownLocalLinkContextValue } from '~/components/chat/markdownLocalLinks'
import type { FilesSectionProps } from '~/components/tree/FilesSection'
import type { AttentionItem, TabAttentionItem } from '~/components/workspace/attentionQueue'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { fireEvent, render } from '@solidjs/testing-library'
import { createComponent, createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { createWorkspaceArtifactsPresence } from '~/components/artifacts/artifactCatalog'
import { invalidateArtifactHistory } from '~/components/artifacts/artifactHistory'
import { useMarkdownLocalLinks } from '~/components/chat/markdownLocalLinks'
import { active } from '~/components/common/IconButton.css'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { SectionSchema, SectionType } from '~/generated/proto/leapmux/v1/section_pb'
import { WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { ChannelError } from '~/lib/channelError'
import { artifactListPage } from '~/test-support/artifactListPage'
import { settle } from '~/test-support/async'
import { fakeWorkspaceTitles } from '~/test-support/workspaceTitles'
import { buildSectionDef, SECTION_DEFAULT_SIZES } from './buildSectionDef'
import { CollapsibleSidebar } from './CollapsibleSidebar'

const sound = vi.hoisted(() => ({
  turnEndSound: vi.fn(() => 'ding-dong'),
  turnEndSoundVolume: vi.fn(() => 100),
  compactIndentation: () => false,
}))
vi.mock('~/context/PreferencesContext', async importOriginal => ({
  ...await importOriginal<typeof import('~/context/PreferencesContext')>(),
  usePreferences: () => sound,
}))

const captured = vi.hoisted(() => ({
  todosMounts: 0,
  workerReconnect: undefined as SectionDefContext['workerReconnect'] | undefined,
  localLinkCtx: undefined as MarkdownLocalLinkContextValue | undefined,
  filesProps: undefined as FilesSectionProps | undefined,
  artifactsProps: undefined as ArtifactsSectionProps | undefined,
  isLocalWorkerFn: undefined as ((workerId: string) => boolean) | undefined,
}))

vi.mock('~/components/workers/WorkerSectionContent', () => ({
  WorkerSectionContent: (props: Pick<SectionDefContext, 'workerReconnect'>) => {
    captured.workerReconnect = props.workerReconnect
    return null
  },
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

vi.mock('~/components/artifacts/ArtifactsSection', () => ({
  ArtifactsSection: (props: ArtifactsSectionProps) => {
    captured.artifactsProps = props
    const el = document.createElement('div')
    el.dataset.testid = 'mock-artifacts-section'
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
    attentionItems: [],
    attentionActions: { permissionPresets: () => undefined, answer: async () => 'answered', answerQuestion: async () => {}, review: async () => {}, snooze: async () => {} },
    reviewDebt: () => ({ workspaces: [], lines: 0 }),
    showArtifacts: true,
    showUsage: true,
    workspaceTitles: fakeWorkspaceTitles(),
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
    expect(buildSectionDef(sectionOf(SectionType.FILES, 'Files'), context()).defaultSize)
      .toBe(SECTION_DEFAULT_SIZES[SectionType.FILES])
    expect(buildSectionDef(sectionOf(SectionType.ARTIFACTS, 'Artifacts'), context()).defaultSize)
      .toBe(SECTION_DEFAULT_SIZES[SectionType.ARTIFACTS])
    expect(buildSectionDef(sectionOf(SectionType.TODOS, 'Goals & To-dos'), context()).defaultSize)
      .toBe(SECTION_DEFAULT_SIZES[SectionType.TODOS])
    expect(buildSectionDef(sectionOf(SectionType.BACKGROUND_TASKS, 'Background tasks'), context()).defaultSize)
      .toBe(SECTION_DEFAULT_SIZES[SectionType.BACKGROUND_TASKS])
    expect(buildSectionDef(sectionOf(SectionType.USAGE, 'Usage'), context()).defaultSize)
      .toBe(SECTION_DEFAULT_SIZES[SectionType.USAGE])
  })

  it('uses the requested 0.40:0.25:0.15:0.20 right-sidebar ratio', () => {
    expect([
      SECTION_DEFAULT_SIZES[SectionType.FILES],
      SECTION_DEFAULT_SIZES[SectionType.ARTIFACTS],
      SECTION_DEFAULT_SIZES[SectionType.TODOS],
      SECTION_DEFAULT_SIZES[SectionType.BACKGROUND_TASKS],
    ]).toEqual([0.4, 0.25, 0.15, 0.2])
  })

  // A workspace section declares nothing, and distributeSectionSizes gives it a
  // share of what the declared ones leave. A number here would over-subscribe
  // the sidebar the moment a second workspace section appeared.
  it('declares no size for a workspace section', () => {
    expect(buildSectionDef(sectionOf(SectionType.WORKSPACES_IN_PROGRESS, 'Workspaces'), context()).defaultSize).toBeUndefined()
    expect(buildSectionDef(sectionOf(SectionType.WORKSPACES_ARCHIVED, 'Archived'), context()).defaultSize).toBeUndefined()
  })

  it('gives the number of archived workspaces in the header, and only there', () => {
    const [ids, setIds] = createSignal<string[]>([])
    const wsOps = { isWorkspaceArchived: () => false, archivedWorkspaceIds: ids } as unknown as SectionDefContext['wsOps']
    const archived = buildSectionDef(sectionOf(SectionType.WORKSPACES_ARCHIVED, 'Archived'), context({ wsOps }))
    const active = buildSectionDef(sectionOf(SectionType.WORKSPACES_IN_PROGRESS, 'Workspaces'), context({ wsOps }))
    expect(archived.title).toBe('Archived')
    setIds(['a', 'b'])
    expect(archived.title).toBe('Archived (2)')
    expect(archived.railTitle).toBe('Archived')
    expect(active.title).toBe('Workspaces')
  })

  it('renders no 0/0 rail badge for a goal-only section', () => {
    const definition = buildSectionDef(sectionOf(SectionType.TODOS, 'Goals & To-dos'), context())
    const { container } = render(() => definition.railBadge?.())
    expect(container.textContent).toBe('')
  })

  it('offers both creation actions in the Workspaces header, even when empty or collapsed, and neither in Archived', () => {
    const start = vi.fn()
    const active = sectionOf(SectionType.WORKSPACES_IN_PROGRESS, 'Workspaces')
    const archived = sectionOf(SectionType.WORKSPACES_ARCHIVED, 'Archived')
    const ctx = context({
      sectionStore: { state: { sections: [active, archived] } } as unknown as SectionDefContext['sectionStore'],
      wsOps: {
        canAddToSection: (section: typeof active) => section.id === active.id,
        archivedWorkspaceIds: () => [],
      } as unknown as SectionDefContext['wsOps'],
      getWorkspacesForGroup: () => [],
      onStartWorkspace: start,
    })
    const header = render(() => buildSectionDef(active, ctx).headerActions?.({ open: () => false }))
    fireEvent.click(header.getByRole('button', { name: 'New Scratch Agent' }))
    fireEvent.click(header.getByRole('button', { name: 'New Workspace' }))
    expect(start.mock.calls).toEqual([
      [{ sectionId: active.id, mode: 'agent', scratch: true }],
      [{ sectionId: active.id }],
    ])
    header.unmount()
    const archive = render(() => buildSectionDef(archived, ctx).headerActions?.())
    expect(archive.queryByRole('button', { name: 'New Scratch Agent' })).toBeNull()
    expect(archive.queryByRole('button', { name: 'New Workspace' })).toBeNull()
  })

  it('keeps the bell, rail count and locate action reactive in Workspaces', async () => {
    const makeAttention = (id: string, dismissable: boolean): TabAttentionItem => ({
      kind: 'tab',
      key: `${TabType.AGENT}:${id}`,
      title: `Agent ${id}`,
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
    const section = sectionOf(SectionType.WORKSPACES_IN_PROGRESS, 'Workspaces')
    const locate = vi.fn()
    const [open, setOpen] = createSignal(true)
    const [setting, setSetting] = createSignal('ding-dong')
    const [volume, setVolume] = createSignal(100)
    sound.turnEndSound.mockImplementation(setting)
    sound.turnEndSoundVolume.mockImplementation(volume)
    const ctx = context({
      expandSection: () => setOpen(true),
      sectionStore: {
        state: {
          sections: [section],
        },
      } as unknown as SectionDefContext['sectionStore'],
      getWorkspacesForGroup: () => [
        create(WorkspaceSchema, { id: 'ws-1' }),
      ],
      view: {
        forWorkspace: () => [
          {
            ...makeAttention('other', false).tab,
            hasNotification: true,
          },
        ],
      } as unknown as SectionDefContext['view'],
      activeWorkspaceId: 'ws-1',
      displayedTabKey: '1:a1',
      tabItemOps: { onLocateTab: locate },
      wsOps: {
        isWorkspaceArchived: () => false,
        canAddToSection: () => true,
        archivedWorkspaceIds: () => [],
      } as unknown as SectionDefContext['wsOps'],
      get attentionItems() { return items() },
    })
    const def = buildSectionDef(section, ctx)
    const rail = render(() => def.railBadge?.())
    const actions = render(() => def.headerActions?.({ open }))
    const folded = render(() => def.foldedBadge?.())
    expect(rail.container.querySelector('[data-testid="sidebar-tab-notification"]')).toBeInTheDocument()
    expect(folded.container.querySelector('[data-testid="sidebar-tab-notification"]')).toBeInTheDocument()
    expect(rail.container.textContent).toBe('1')
    await fireEvent.click(actions.getByTestId('workspace-locate'))
    expect(locate).toHaveBeenCalledOnce()
    setItems([
      makeAttention('a1', false),
      makeAttention('a2', true),
    ])
    expect(rail.container.textContent).toBe('2')
    const bell = actions.getByTestId('needs-attention-toggle')
    const checkBell = (expanded: boolean, muted: boolean) => {
      const action = expanded ? 'Hide Updates' : 'Show Updates'
      expect(bell).toHaveAccessibleName(`${action} (2)${muted ? ' · Sound muted' : ''}`)
      expect(bell).toHaveTextContent('2')
      expect(bell).toHaveAttribute('aria-expanded', String(expanded))
      expect(bell.classList.contains(active)).toBe(expanded)
      expect(bell.querySelector('svg')).toHaveClass(muted ? 'lucide-bell-off' : 'lucide-bell')
    }
    checkBell(true, false)
    await fireEvent.click(bell)
    checkBell(false, false)
    setSetting('none')
    checkBell(false, true)
    await fireEvent.click(bell)
    checkBell(true, true)
    setVolume(0)
    setSetting('ding-dong')
    checkBell(true, true)
    setVolume(1)
    checkBell(true, false)
    setOpen(false)
    checkBell(false, false)
    await fireEvent.click(bell)
    checkBell(true, false)
    setItems([])
    expect(rail.container.textContent).toBe('')
    expect(actions.queryByTestId('needs-attention-toggle')).toBeNull()
  })
})

describe('local link context and directory reveal forwarding', () => {
  beforeEach(() => {
    captured.todosMounts = 0
    captured.localLinkCtx = undefined
    captured.filesProps = undefined
    captured.artifactsProps = undefined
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
      workerReconnect: {
        workerAction: vi.fn(),
        inlineAction: vi.fn(),
        localAction: vi.fn(),
        sshAction: vi.fn(),
        linkedHost: vi.fn(),
        gatewayAvailable: vi.fn(),
        gatewayUnavailableReason: vi.fn(),
        reconnectWorker: vi.fn(),
      },
      sshHostActions: {
        onOpenConnect,
        onReconnect: async () => {},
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

    render(() => definition.content())
    expect(captured.workerReconnect).toBe(ctx.workerReconnect)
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
        renameWorkspace: vi.fn(),
        moveWorkspace: vi.fn(),
        archiveWorkspace: vi.fn(),
        unarchiveWorkspace: vi.fn(),
        deleteWorkspace: vi.fn(),
        isWorkspaceArchived: () => false,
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

describe('artifacts section', () => {
  it('wires locate, expand-to-tab, refresh, badges, and multi-worker props', () => {
    const onOpenArtifactsLibrary = vi.fn()
    const refresh = vi.fn()
    const locateArtifact = vi.fn()
    const onOpenArtifact = vi.fn()
    const onOpenArtifactAsChild = vi.fn()
    const onOpenArtifactGroup = vi.fn()
    const onOpenArtifactGroupAsChild = vi.fn()
    const onRevealArtifactOrigin = vi.fn()
    const workers = [
      {
        workerId: 'w-1',
        workerName: 'Local',
        agentIds: ['a-1'],
        workingDirs: ['/repo'],
      },
    ]
    const ctx = context({
      workerId: '',
      workingDir: '/repo',
      activeWorkspaceId: 'ws-1',
      workspaceArchived: false,
      artifactWorkers: workers,
      activeArtifactTarget: { workerId: 'w-1', artifactId: 'art-1' },
      artifactsSectionHandle: () => ({ refresh, locateArtifact }),
      setArtifactsSectionHandle: vi.fn(),
      artifactsCount: () => 3,
      setArtifactsCount: vi.fn(),
      onOpenArtifact,
      onOpenArtifactAsChild,
      onOpenArtifactGroup,
      onOpenArtifactGroupAsChild,
      onOpenArtifactsLibrary,
      onRevealArtifactOrigin,
    })

    const definition = buildSectionDef(sectionOf(SectionType.ARTIFACTS, 'Artifacts'), ctx)
    expect(definition.testId).toBe('section-header-artifacts')
    expect(definition.visible).toBe(true)
    expect(definition.defaultOpen).toBe(true)

    const rail = render(() => definition.railBadge?.())
    expect(rail.container.textContent).toBe('3')
    const folded = render(() => definition.foldedBadge?.())
    expect(folded.container.textContent).toBe('3')

    const { getByTestId } = render(() => definition.headerActions?.())
    getByTestId('sidebar-artifacts-locate').click()
    getByTestId('sidebar-artifacts-expand').click()
    getByTestId('sidebar-artifacts-refresh').click()
    expect(locateArtifact).toHaveBeenCalledWith('w-1', 'art-1')
    expect(onOpenArtifactsLibrary).toHaveBeenCalledWith('w-1', '/repo')
    expect(refresh).toHaveBeenCalledOnce()

    render(() => definition.content())
    expect(captured.artifactsProps?.workers).toEqual(workers)
    expect(captured.artifactsProps?.workspaceId).toBe('ws-1')
    expect(captured.artifactsProps?.onOpenArtifact).toBe(onOpenArtifact)
    expect(captured.artifactsProps?.onOpenArtifactAsChild).toBe(onOpenArtifactAsChild)
    expect(captured.artifactsProps?.onOpenArtifactGroup).toBe(onOpenArtifactGroup)
    expect(captured.artifactsProps?.onOpenArtifactGroupAsChild).toBe(onOpenArtifactGroupAsChild)
    expect(captured.artifactsProps?.onRevealOrigin).toBe(onRevealArtifactOrigin)
  })

  it('forwards the group kind when locating an active artifact group tab', () => {
    const locateArtifact = vi.fn()
    const ctx = context({
      activeArtifactTarget: { workerId: 'w-1', artifactId: 'grp-1', kind: 'group' },
      artifactsSectionHandle: () => ({ refresh: vi.fn(), locateArtifact }),
    })
    const definition = buildSectionDef(sectionOf(SectionType.ARTIFACTS, 'Artifacts'), ctx)
    const { getByTestId } = render(() => definition.headerActions?.())
    getByTestId('sidebar-artifacts-locate').click()
    expect(locateArtifact).toHaveBeenCalledWith('w-1', 'grp-1', 'group')
  })

  it('retains the mounted section when only the offline Worker has scoped artifacts', async () => {
    let deny = false
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockImplementation(async (id) => {
      if (id === 'A' && deny)
        throw new ChannelError('rpc', 'denied', { code: Code.PermissionDenied })
      return artifactListPage({
        artifacts: id === 'A'
          ? [
              {
                latest: {
                  revision: {
                    ref: { artifactId: 'saved' },
                  },
                },
              },
            ]
          : [],
      })
    })
    const [offline, disconnect] = createSignal(false)
    const [withOther, include] = createSignal(true)
    const workers = () => [
      {
        workerId: 'A',
        offline: offline(),
        workingDirs: ['/repo'],
      },
      ...(withOther()
        ? [
            {
              workerId: 'B',
              workingDirs: ['/other'],
            },
          ]
        : []),
    ]
    const section = sectionOf(SectionType.ARTIFACTS, 'Artifacts')
    const view = render(() => {
      const present = createWorkspaceArtifactsPresence({
        workspaceId: () => 'ws',
        workers,
        openArtifacts: () => new Map(),
      })
      const ctx = context({
        get artifactWorkers() { return workers() },
        get showArtifacts() { return present() },
      })
      return createComponent(CollapsibleSidebar, {
        side: 'right',
        get sections() {
          return [
            buildSectionDef(section, ctx),
          ]
        },
        isCollapsed: false,
        onExpand() {},
      })
    })
    try {
      expect(view.queryByTestId('mock-artifacts-section')).toBeNull()
      const mounted = await view.findByTestId('mock-artifacts-section')
      disconnect(true)
      await settle()
      include(false)
      await settle()
      expect(view.getByTestId('mock-artifacts-section')).toBe(mounted)
      expect(captured.artifactsProps?.workers).toEqual(workers())
      expect(list.mock.calls.filter(([id]) => id === 'A')).toHaveLength(1)
      disconnect(false)
      await settle()
      expect(view.getByTestId('mock-artifacts-section')).toBe(mounted)
      deny = true
      invalidateArtifactHistory('A')
      await settle()
      expect(view.queryByTestId('mock-artifacts-section')).toBeNull()
    }
    finally {
      list.mockRestore()
    }
  })

  it('chooses only available artifact Workers for Expand and Refresh', () => {
    const open = vi.fn()
    const offline = { workerId: 'A', offline: true }
    const build = (alternative: boolean) => buildSectionDef(sectionOf(SectionType.ARTIFACTS, 'Artifacts'), context({
      workerId: 'A',
      artifactWorkers: [
        offline,
        ...(alternative
          ? [
              {
                workerId: 'B',
                workingDirs: ['/b'],
              },
            ]
          : []),
      ],
      onOpenArtifactsLibrary: open,
    }))
    const first = render(() => build(false).headerActions?.())
    expect(first.getByTestId('sidebar-artifacts-expand')).toBeDisabled()
    expect(first.getByTestId('sidebar-artifacts-refresh')).toBeDisabled()
    first.unmount()
    const next = render(() => build(true).headerActions?.())
    next.getByTestId('sidebar-artifacts-expand').click()
    expect(open).toHaveBeenCalledWith('B', '/b')
  })

  it('does not fall back to an offline ctx.workerId when artifactWorkers is explicitly empty', () => {
    const onOpenArtifactsLibrary = vi.fn()
    const ctx = context({
      workerId: 'w-offline',
      workingDir: '/offline',
      activeWorkspaceId: 'ws-1',
      artifactWorkers: [],
      onOpenArtifactsLibrary,
    })

    const definition = buildSectionDef(sectionOf(SectionType.ARTIFACTS, 'Artifacts'), ctx)
    const { container } = render(() => definition.content())
    expect(container.textContent).toContain('No online Worker')

    const { getByTestId } = render(() => definition.headerActions?.())
    expect(getByTestId('sidebar-artifacts-expand')).toBeDisabled()
    expect(getByTestId('sidebar-artifacts-refresh')).toBeDisabled()
  })

  it('gates visibility through ctx.showArtifacts', () => {
    const hidden = buildSectionDef(
      sectionOf(SectionType.ARTIFACTS, 'Artifacts'),
      context({ showArtifacts: false }),
    )
    expect(hidden.visible).toBe(false)

    const shown = buildSectionDef(
      sectionOf(SectionType.ARTIFACTS, 'Artifacts'),
      context({ showArtifacts: true }),
    )
    expect(shown.visible).toBe(true)
  })

  it('builds Usage as a collapsible, draggable, expanded-by-default section with railElement and open-tab action', () => {
    const onOpenUsageTab = vi.fn()
    const definition = buildSectionDef(
      sectionOf(SectionType.USAGE, 'Usage'),
      context({ onOpenUsageTab, workers: [] }),
    )
    expect(definition.defaultOpen).toBe(true)
    expect(definition.collapsible).toBe(true)
    expect(definition.draggable).toBe(true)
    expect(definition.railOnly).toBeUndefined()
    expect(definition.testId).toBe('section-header-usage')
    expect(definition.railElement).toBeTypeOf('function')

    const { getByTestId } = render(() => definition.headerActions?.())
    expect(getByTestId('sidebar-refresh-usage')).toBeDisabled()
    getByTestId('sidebar-open-usage-tab').click()
    expect(onOpenUsageTab).toHaveBeenCalledWith('overview')

    expect(buildSectionDef(sectionOf(SectionType.USAGE, 'Usage'), context({ showUsage: false })).visible).toBe(false)
    expect(buildSectionDef(sectionOf(SectionType.USAGE, 'Usage'), context({ showUsage: true })).visible).toBe(true)
  })
})
