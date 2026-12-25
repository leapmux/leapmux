import type { WorkspaceCreationRequest } from './useWorkspaceCreation'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { AccountKeyringStore } from '~/stores/accountKeyring.store'
import type { DraftTab } from '~/stores/draftTabs.store'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkspaceArchiveState } from '~/generated/proto/leapmux/v1/common_pb'
import { ListSectionsResponseSchema, SectionType, Sidebar } from '~/generated/proto/leapmux/v1/section_pb'
import { CreateWorkspaceResponseSchema, ListTabsResponseSchema, UpdateWorkspaceMetaResponseSchema, WorkspaceSchema, WorkspaceTabSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { GitMode } from '~/hooks/useGitModeState'
import { deserializeDraftTabs, serializeDraftTabs } from '~/stores/draftTabs.persistence'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { createSectionStore } from '~/stores/section.store'
import { deferred, settle } from '~/test-support/async'
import { fakeKeyring, fakeSealedTitle, fakeTitleOf } from '~/test-support/workspaceTitles'
import { draftWorkspaceTitle, isDefinitiveWorkspaceCreationError, useWorkspaceCreation } from './useWorkspaceCreation'

interface MetaRequest { workspaceId: string, sealedMeta: Uint8Array, expectedRevision: bigint }
interface CreateRequest { workspaceId: string, sealedMeta: Uint8Array, sectionId: string }

/** What the Hub does with the workspaces of one user, as `WorkspaceService` does it. */
class FakeHub {
  readonly workspaces = new Map<string, Workspace>()
  readonly placed = new Map<string, string>()
  readonly tabs = new Map<string, number>()
  readonly creates: CreateRequest[] = []
  /** Runs before the Hub sees the next create. */
  beforeCreate: ((req: CreateRequest) => void | Promise<void>)[] = []
  /** Runs after the Hub stored the next create, before its answer. */
  afterCreate: ((req: CreateRequest) => void | Promise<void>)[] = []
  /** Runs after the Hub stored the next title, before its answer. */
  afterUpdate: (() => Promise<void>)[] = []
  /** Runs before the Hub sees the next move. */
  beforeMove: (() => Promise<void>)[] = []

  async create(req: CreateRequest) {
    this.creates.push(req)
    await this.beforeCreate.shift()?.(req)
    if (!this.workspaces.has(req.workspaceId)) {
      this.workspaces.set(req.workspaceId, create(WorkspaceSchema, {
        id: req.workspaceId,
        sealedMeta: req.sealedMeta,
        revision: 1n,
        archiveState: WorkspaceArchiveState.ACTIVE,
      }))
      this.placed.set(req.workspaceId, req.sectionId)
    }
    await this.afterCreate.shift()?.(req)
    return create(CreateWorkspaceResponseSchema, { workspace: this.workspaces.get(req.workspaceId)! })
  }

  async updateMeta(req: MetaRequest) {
    const row = this.workspaces.get(req.workspaceId)!
    if (row.revision !== req.expectedRevision)
      throw new ConnectError('stale revision', Code.Aborted)
    const workspace = create(WorkspaceSchema, { ...row, sealedMeta: req.sealedMeta, revision: row.revision + 1n })
    this.workspaces.set(req.workspaceId, workspace)
    await this.afterUpdate.shift()?.()
    return create(UpdateWorkspaceMetaResponseSchema)
  }

  /** Every workspace as its title and its section. */
  state() {
    return [...this.workspaces.values()].map(row => ({
      title: titleText(row),
      section: this.placed.get(row.id),
    }))
  }
}

function titleText(row: Workspace): string {
  const title = fakeTitleOf(row)
  return title.kind === 'open' ? title.title : `(${title.kind})`
}

let hub: FakeHub

vi.mock('~/api/clients', () => ({
  sectionClient: {
    listSections: async () => create(ListSectionsResponseSchema, {
      items: [...hub.placed].map(([workspaceId, sectionId]) => ({ workspaceId, sectionId, position: 'n' })),
    }),
  },
  workspaceClient: {
    createWorkspace: vi.fn((req: CreateRequest) => hub.create(req)),
    updateWorkspaceMeta: (req: MetaRequest) => hub.updateMeta(req),
    moveWorkspace: async (req: { workspaceId: string, sectionId: string }) => {
      await hub.beforeMove.shift()?.()
      hub.placed.set(req.workspaceId, req.sectionId)
      return {}
    },
    listTabs: async (req: { workspaceIds: string[] }) => create(ListTabsResponseSchema, {
      tabs: req.workspaceIds.flatMap(id => Array.from({ length: hub.tabs.get(id) ?? 0 }, () => create(WorkspaceTabSchema, { workspaceId: id }))),
    }),
  },
}))

const lost = () => Promise.reject(new ConnectError('lost', Code.Unavailable))

interface MountOptions {
  titles?: AccountKeyringStore
  /** The saved drafts of an earlier page load. */
  saved?: unknown
  /** The saved drafts arrive later. */
  draftsLoaded?: () => boolean
  link?: { workerId?: string }
}

function mount(opts: MountOptions = {}) {
  return createRoot((dispose) => {
    const drafts = createDraftTabStore()
    if (opts.saved)
      drafts.hydratePersisted(deserializeDraftTabs(opts.saved))
    const sectionStore = createSectionStore()
    sectionStore.setSections([
      { id: 'in-progress', sectionType: SectionType.WORKSPACES_IN_PROGRESS },
      { id: 'other', sectionType: SectionType.WORKSPACES_IN_PROGRESS },
    ].map(init => create(ListSectionsResponseSchema, { sections: [{ ...init, sidebar: Sidebar.LEFT }] }).sections[0]!))
    const [tiles, setTiles] = createSignal<Record<string, string>>({})
    const [linked, setLinked] = createSignal(opts.link !== undefined)
    const [active, setActive] = createSignal<string | null>(null)
    let intent = 0
    const titles = opts.titles ?? fakeKeyring()
    const refreshes = vi.fn(async () => {})
    const creation = useWorkspaceCreation({
      sectionStore,
      titles,
      drafts,
      layout: {
        hasProjectedTreeFor: id => tiles()[id] !== undefined,
        firstLeafIdFor: id => tiles()[id],
      },
      loadWorkspaces: refreshes,
      loadSections: async () => {},
      selectionIntent: () => intent,
      select: open,
      clearSelection: () => open(null),
      startLink: {
        requested: linked,
        workerId: () => opts.link?.workerId,
        clear: () => setLinked(false),
      },
      draftsLoaded: opts.draftsLoaded ?? (() => true),
    })
    /** Open a workspace as `handleSelectWorkspace` of the app shell does, or none as `switchWorkspace(null)` does. */
    function open(id: string | null) {
      if (id !== null)
        creation.stopStarting()
      intent++
      setActive(id)
    }
    /** The layout of a new workspace arrives. */
    const deliver = (id: string) => setTiles(rows => ({ ...rows, [id]: `tile-${id}` }))
    /** The part of `useLauncher.submit` that belongs to a draft without a workspace. */
    const launch = async (draft: DraftTab) => {
      drafts.promote(draft.id)
      drafts.update(draft.id, { phase: 'sending' })
      try {
        const target = await creation.ensureWorkspaceForDraft(draft.id)
        if (target)
          drafts.adoptWorkspace(draft.id, target.workspaceId, target.tileId)
        return target
      }
      catch (error) {
        drafts.fail(draft.id, String(error), true)
        return undefined
      }
    }
    return { dispose, drafts, creation, titles, refreshes, active, open, deliver, launch, welcome: drafts.welcome, linked, saved: () => structuredClone(serializeDraftTabs(drafts)) }
  })
}

type Harness = ReturnType<typeof mount>

function prompt(h: Harness, text: string): DraftTab {
  const draft = h.welcome()
  h.drafts.editForm(draft.id, 'agent', { prompt: text })
  return draft
}

/** Launch a draft whose workspace gets its first tile at once. */
async function launchNow(h: Harness, draft: DraftTab) {
  const launched = h.launch(draft)
  await settle()
  for (const id of hub.workspaces.keys())
    h.deliver(id)
  return launched
}

function request(overrides: Partial<WorkspaceCreationRequest> = {}): WorkspaceCreationRequest {
  return { workspaceId: 'a', title: 'Title', sectionId: 'in-progress', ...overrides }
}

beforeEach(() => {
  hub = new FakeHub()
})

describe('ensureWorkspaceForDraft', () => {
  it('creates the workspace, selects it, and waits for its first tile', async () => {
    const h = mount()
    h.creation.startWorkspace()
    const draft = prompt(h, 'Fix the login. Then test it.')
    const launched = h.launch(draft)
    await settle()
    const id = hub.creates[0]!.workspaceId
    expect(hub.state()).toEqual([{ title: 'Fix the login', section: 'in-progress' }])
    expect(h.active()).toBe(id)
    expect(h.creation.startingWorkspace()).toBe(false)
    expect(h.creation.workspaceToReveal()).toBe(id)
    expect(h.creation.awaitedLayout()?.workspaceId).toBe(id)
    // The draft keeps the ID until the tile arrives, so a reload can continue.
    expect(draft).toMatchObject({ workspaceId: '', pendingWorkspaceId: id })

    h.deliver(id)
    expect(await launched).toEqual({ workspaceId: id, tileId: `tile-${id}` })
    expect(draft.workspaceId).toBe(id)
    expect(draft.pendingWorkspaceId).toBeUndefined()
    h.dispose()
  })

  it('uses one workspace when the tab fails after the workspace exists', async () => {
    const h = mount()
    const draft = prompt(h, 'Fix it')
    await launchNow(h, draft)
    h.drafts.fail(draft.id, 'The Worker refused the tab.', true)
    expect(draft).toMatchObject({ phase: 'editing', workspaceId: hub.creates[0]!.workspaceId })
    // The launcher asks for a workspace only for a draft without one.
    expect(hub.creates).toHaveLength(1)
    h.dispose()
  })

  it.each([
    ['on the same page', false],
    ['after a reload', true],
  ])('gives the workspace of a lost answer the title of the second prompt %s', async (_label, reload) => {
    let h = mount()
    hub.afterCreate.push(lost)
    const first = prompt(h, 'First prompt')
    await h.launch(first)
    expect(first.pendingWorkspaceId).toBe(hub.creates[0]!.workspaceId)
    expect(first.forms.agent.error).toContain('lost')
    if (reload) {
      const saved = h.saved()
      h.dispose()
      h = mount({ saved })
    }
    await launchNow(h, prompt(h, 'Second prompt'))
    expect(hub.state()).toEqual([{ title: 'Second prompt', section: 'in-progress' }])
    expect(hub.creates.map(req => req.workspaceId)).toEqual([hub.creates[0]!.workspaceId, hub.creates[0]!.workspaceId])
    h.dispose()
  })

  it('moves the workspace of a lost answer to the section of the second launch', async () => {
    const h = mount()
    hub.afterCreate.push(lost)
    await h.launch(prompt(h, 'Same prompt'))
    h.creation.startWorkspace({ sectionId: 'other' })
    await launchNow(h, prompt(h, 'Other prompt'))
    expect(hub.state()).toEqual([{ title: 'Other prompt', section: 'other' }])
    h.dispose()
  })

  it('sends the same workspace again when the Hub never received the first request', async () => {
    const h = mount()
    hub.beforeCreate.push(lost)
    const draft = prompt(h, 'Prompt')
    await h.launch(draft)
    expect(hub.state()).toEqual([])
    await launchNow(h, draft)
    expect(hub.state()).toEqual([{ title: 'Prompt', section: 'in-progress' }])
    expect(hub.creates[1]!.workspaceId).toBe(hub.creates[0]!.workspaceId)
    h.dispose()
  })

  it('takes a new ID after a definite refusal', async () => {
    const h = mount()
    hub.beforeCreate.push(() => Promise.reject(new ConnectError('taken', Code.AlreadyExists)))
    const draft = prompt(h, 'Prompt')
    await h.launch(draft)
    expect(draft.pendingWorkspaceId).toBeUndefined()
    await launchNow(h, draft)
    expect(hub.creates[1]!.workspaceId).not.toBe(hub.creates[0]!.workspaceId)
    expect(hub.workspaces.size).toBe(1)
    h.dispose()
  })

  // The user can find the workspace of a lost answer in the sidebar and work in it.
  it.each<[string, (id: string) => void]>([
    ['a tab', id => hub.tabs.set(id, 1)],
    ['a tab, although the title is the same', (id) => {
      hub.tabs.set(id, 1)
      hub.workspaces.set(id, create(WorkspaceSchema, { ...hub.workspaces.get(id)!, sealedMeta: fakeSealedTitle('Second') }))
    }],
    ['another title', id => void hub.updateMeta({ workspaceId: id, sealedMeta: fakeSealedTitle('Renamed'), expectedRevision: 1n })],
    ['an archive', id => hub.workspaces.set(id, create(WorkspaceSchema, { ...hub.workspaces.get(id)!, archiveState: WorkspaceArchiveState.ARCHIVED }))],
  ])('never reuses the workspace of a lost answer that got %s', async (_label, use) => {
    const h = mount()
    hub.afterCreate.push(lost)
    await h.launch(prompt(h, 'First'))
    const used = hub.creates[0]!.workspaceId
    use(used)
    const before = hub.workspaces.get(used)
    h.creation.startWorkspace()
    const draft = prompt(h, 'Second')
    const target = await launchNow(h, draft)
    expect(target?.workspaceId).not.toBe(used)
    expect(hub.workspaces.get(used)).toBe(before)
    expect(hub.workspaces.size).toBe(2)
    expect(titleText(hub.workspaces.get(target!.workspaceId)!)).toBe('Second')
    expect(h.active()).toBe(target!.workspaceId)
    h.dispose()
  })

  it('keeps the new ID when the answer for the replacement is lost also', async () => {
    const h = mount()
    hub.afterCreate.push(lost)
    await h.launch(prompt(h, 'First'))
    hub.tabs.set(hub.creates[0]!.workspaceId, 1)
    hub.afterCreate.push(() => {}, lost)
    const draft = prompt(h, 'Second')
    await h.launch(draft)
    expect(draft.pendingWorkspaceId).toBe(hub.creates[2]!.workspaceId)
    await launchNow(h, draft)
    expect(hub.workspaces.size).toBe(2)
    h.dispose()
  })

  it('does not write the title again when the retry has the same one', async () => {
    const h = mount()
    hub.afterCreate.push(lost)
    const draft = prompt(h, 'Same')
    await h.launch(draft)
    await launchNow(h, draft)
    expect(hub.state()).toEqual([{ title: 'Same', section: 'in-progress' }])
    expect(hub.workspaces.get(hub.creates[0]!.workspaceId)!.revision).toBe(1n)
    h.dispose()
  })

  // Each correction is a request of its own, so its answer can be lost also.
  it.each([
    ['the answer to the new title is lost', () => hub.afterUpdate.push(lost)],
    ['the move to the section fails', () => hub.beforeMove.push(lost)],
  ])('continues in the same workspace after %s', async (_label, fail) => {
    const h = mount()
    hub.afterCreate.push(lost)
    await h.launch(prompt(h, 'First'))
    h.creation.startWorkspace({ sectionId: 'other' })
    fail()
    const draft = prompt(h, 'Second')
    await h.launch(draft)
    expect(draft).toMatchObject({ phase: 'editing', pendingWorkspaceId: hub.creates[0]!.workspaceId })
    await launchNow(h, draft)
    expect(hub.state()).toEqual([{ title: 'Second', section: 'other' }])
    h.dispose()
  })

  it('returns the prompt after a reload during the request, and creates one workspace', async () => {
    const held = deferred<void>()
    let h = mount()
    hub.afterCreate.push(() => held.promise)
    void h.launch(prompt(h, 'Prompt'))
    await settle()
    const saved = h.saved()
    h.dispose()
    h = mount({ saved })
    const draft = h.welcome()
    expect(draft).toMatchObject({ phase: 'editing', pendingWorkspaceId: hub.creates[0]!.workspaceId })
    expect(draft.forms.agent.prompt).toBe('Prompt')
    held.resolve()
    await launchNow(h, draft)
    expect(hub.workspaces.size).toBe(1)
    h.dispose()
  })

  it('sends nothing without the key, and keeps the ID of an earlier attempt', async () => {
    let sealable = true
    const titles = fakeKeyring({
      sealTitle: async (_id, title) => {
        if (!sealable)
          throw new Error('This device has no key.')
        return fakeSealedTitle(title)
      },
    })
    const h = mount({ titles })
    hub.afterCreate.push(lost)
    const draft = prompt(h, 'Prompt')
    await h.launch(draft)
    sealable = false
    await h.launch(draft)
    expect(hub.creates).toHaveLength(1)
    expect(draft.forms.agent.error).toContain('This device has no key.')
    expect(draft.pendingWorkspaceId).toBe(hub.creates[0]!.workspaceId)
    h.dispose()
  })

  it('does not take the user away from a workspace that they opened during the launch', async () => {
    const h = mount()
    const held = deferred<void>()
    hub.afterCreate.push(() => held.promise)
    h.creation.startWorkspace()
    const draft = prompt(h, 'Prompt')
    const launched = h.launch(draft)
    h.open('elsewhere')
    held.resolve()
    await settle()
    expect(h.active()).toBe('elsewhere')
    expect(h.creation.workspaceToReveal()).toBeUndefined()
    // The tab still opens in its new workspace.
    h.deliver(hub.creates[0]!.workspaceId)
    expect((await launched)?.workspaceId).toBe(hub.creates[0]!.workspaceId)
    h.dispose()
  })

  it('stops when the account changes or the draft closes before the first tile arrives', async () => {
    const h = mount()
    const closed = prompt(h, 'Closed')
    const first = h.launch(closed)
    await settle()
    h.drafts.remove(closed.id)
    expect(await first).toBeUndefined()

    const other = h.launch(prompt(h, 'Other account'))
    await settle()
    h.creation.reset()
    expect(await other).toBeUndefined()
    expect(h.creation.awaitedLayout()).toBeUndefined()
    h.dispose()
  })

  it('selects nothing when the account ends during the request', async () => {
    const h = mount()
    const held = deferred<void>()
    hub.afterCreate.push(() => held.promise)
    const launched = h.launch(prompt(h, 'Prompt'))
    await settle()
    h.creation.reset()
    held.resolve()
    await launched
    expect(h.active()).toBeNull()
    expect(h.creation.workspaceToReveal()).toBeUndefined()
    h.dispose()
  })
})

describe('createWorkspace', () => {
  it('refreshes the lists and remembers its title, so the row shows it at once', async () => {
    const rememberTitle = vi.fn()
    const h = mount({ titles: fakeKeyring({ rememberTitle }) })
    expect(await h.creation.createWorkspace(request())).toBe('a')
    expect(rememberTitle).toHaveBeenCalledExactlyOnceWith('a', hub.creates[0]!.sealedMeta, 'Title')
    expect(h.refreshes).toHaveBeenCalled()
    h.dispose()
  })

  it('asks the Hub for the same layout again, once at a time', async () => {
    const h = mount()
    await h.creation.createWorkspace(request())
    const { layoutRetry } = h.creation.awaitedLayout()!
    const held = deferred<void>()
    hub.afterCreate.push(() => held.promise)
    const running = layoutRetry.run()
    await layoutRetry.run()
    expect(layoutRetry.busy()).toBe(true)
    expect(hub.creates).toHaveLength(2)
    expect(hub.creates[1]).toMatchObject({ workspaceId: 'a', sealedMeta: hub.creates[0]!.sealedMeta })
    held.reject(new ConnectError('unavailable', Code.Unavailable))
    await running
    expect(layoutRetry.busy()).toBe(false)
    expect(layoutRetry.error()).toContain('unavailable')
    await layoutRetry.run()
    expect(layoutRetry.error()).toBeUndefined()
    // The tile arrived, so a late click sends nothing.
    h.creation.clearAwaitedLayout()
    await layoutRetry.run()
    expect(hub.creates).toHaveLength(3)
    h.dispose()
  })

  it.each([
    [Code.InvalidArgument, true],
    [Code.NotFound, true],
    [Code.FailedPrecondition, true],
    [Code.AlreadyExists, true],
    [Code.PermissionDenied, true],
    [Code.Unavailable, false],
    [Code.DeadlineExceeded, false],
    [Code.Internal, false],
  ])('answers for code %s whether no workspace can exist: %s', (code, definite) => {
    expect(isDefinitiveWorkspaceCreationError(new ConnectError('x', code))).toBe(definite)
    expect(isDefinitiveWorkspaceCreationError(new Error('no code'))).toBe(false)
  })
})

describe('startWorkspace', () => {
  it('shows the launcher over an open workspace, and creates nothing before the launch', async () => {
    const h = mount()
    h.open('existing')
    h.creation.startWorkspace({ sectionId: 'other' })
    expect(h.active()).toBeNull()
    expect(h.creation.startingWorkspace()).toBe(true)
    expect(hub.creates).toEqual([])
    await launchNow(h, prompt(h, 'Write the docs'))
    expect(hub.state()).toEqual([{ title: 'Write the docs', section: 'other' }])
    h.dispose()
  })

  it('keeps the draft when the user opens another workspace instead', () => {
    const h = mount()
    h.creation.startWorkspace()
    const draft = prompt(h, 'Half a thought')
    h.open('existing')
    h.creation.stopStarting()
    expect(h.creation.startingWorkspace()).toBe(false)
    expect(h.drafts.get(draft.id)?.forms.agent.prompt).toBe('Half a thought')
    h.dispose()
  })

  it('puts the chosen section and folder on the draft, and removes both at a plain start', () => {
    const h = mount()
    prompt(h, 'Keep me')
    h.creation.startWorkspace({
      sectionId: 'other',
      startPoint: { kind: 'repo', workerId: 'w1', gitToplevel: '/repo', isWorktree: false },
    })
    expect(h.welcome()).toMatchObject({ targetSectionId: 'other', scratch: false, origin: { exact: true } })
    expect(h.welcome().forms.agent).toMatchObject({ workerId: 'w1', workingDir: '/repo', prompt: 'Keep me' })
    expect(h.welcome().forms.terminal).toMatchObject({ workerId: 'w1', workingDir: '/repo' })

    h.creation.startWorkspace()
    expect(h.welcome().targetSectionId).toBeUndefined()
    expect(h.welcome().forms.agent).toMatchObject({ workerId: '', workingDir: '', prompt: 'Keep me' })
    expect(h.welcome().forms.terminal).toMatchObject({ workerId: '', workingDir: '' })
    h.dispose()
  })

  it('replaces the draft of a launcher that is on screen, and keeps the last text of its form', () => {
    const h = mount()
    // The launcher mounts one form for one draft object, and that form reads the object until it leaves the screen.
    const mounted = prompt(h, 'Typed before')
    h.creation.startWorkspace({ scratch: true })
    const replaced = h.welcome()
    expect(replaced).not.toBe(mounted)
    expect(replaced).toMatchObject({ id: mounted.id, scratch: true })
    expect(replaced.forms.agent.prompt).toBe('Typed before')
    // A form that leaves the screen writes the text that its editor did not report yet.
    h.drafts.editForm(mounted.id, 'agent', { prompt: 'Typed before the click' })
    expect(h.welcome().forms.agent.prompt).toBe('Typed before the click')
    h.dispose()
  })

  it.each(['agent', 'terminal'] as const)('starts a scratch %s with an empty folder', (mode) => {
    const h = mount()
    h.creation.startWorkspace({ startPoint: { kind: 'repo', workerId: 'w1', gitToplevel: '/repo', isWorktree: false } })
    h.creation.startWorkspace({ mode, scratch: true })
    expect(h.welcome()).toMatchObject({ mode, scratch: true })
    expect(h.welcome().forms[mode].workingDir).toBe('')
    h.creation.startWorkspace()
    expect(h.welcome()).toMatchObject({ mode: 'agent', scratch: false })
    h.dispose()
  })

  it.each([
    ['before the Hub answers', true],
    ['before the first tile arrives', false],
  ])('changes nothing %s to a launch, and the new workspace opens', async (_label, beforeAnswer) => {
    const h = mount()
    h.creation.startWorkspace({ sectionId: 'other' })
    const draft = prompt(h, 'Prompt')
    const held = deferred<void>()
    if (beforeAnswer)
      hub.beforeCreate.push(() => held.promise)
    const launched = h.launch(draft)
    await settle()
    h.open('elsewhere')
    h.creation.startWorkspace({ mode: 'terminal', scratch: true })
    expect(h.welcome()).toBe(draft)
    expect(draft).toMatchObject({ mode: 'agent', scratch: false, targetSectionId: 'other' })
    expect(h.active()).toBeNull()
    held.resolve()
    await settle()
    const id = hub.creates[0]!.workspaceId
    h.deliver(id)
    expect((await launched)?.workspaceId).toBe(id)
    expect(h.active()).toBe(id)
    expect(h.creation.startingWorkspace()).toBe(false)
    h.dispose()
  })

  it('does not take the user from a workspace that they opened after the second start', async () => {
    const h = mount()
    h.creation.startWorkspace()
    const held = deferred<void>()
    hub.beforeCreate.push(() => held.promise)
    const launched = h.launch(prompt(h, 'Prompt'))
    await settle()
    h.creation.startWorkspace()
    h.open('elsewhere')
    held.resolve()
    await settle()
    h.deliver(hub.creates[0]!.workspaceId)
    await launched
    expect(h.active()).toBe('elsewhere')
    h.dispose()
  })

  it('shows the same draft with its error when the launch fails', async () => {
    const h = mount()
    h.creation.startWorkspace()
    const draft = prompt(h, 'Prompt')
    hub.beforeCreate.push(() => Promise.reject(new ConnectError('refused', Code.InvalidArgument)))
    const launched = h.launch(draft)
    h.creation.startWorkspace()
    await launched
    expect(h.welcome()).toBe(draft)
    expect(draft.forms.agent).toMatchObject({ prompt: 'Prompt', error: expect.stringContaining('refused') })
    expect(h.creation.startingWorkspace()).toBe(true)
    h.dispose()
  })

  it('ends with the account', () => {
    const h = mount()
    h.creation.startWorkspace()
    h.creation.reset()
    expect(h.creation.startingWorkspace()).toBe(false)
    h.dispose()
  })
})

describe('the start link', () => {
  function savedPrompt() {
    const h = mount()
    const draft = prompt(h, 'Saved prompt')
    h.drafts.promote(draft.id)
    h.drafts.selectDraft(draft.id)
    h.drafts.editForm(draft.id, 'agent', { workerId: 'saved-worker', workingDir: '/saved' })
    const saved = h.saved()
    h.dispose()
    return saved
  }

  it('waits for the saved drafts, then gives the saved prompt the Worker of the link', () => {
    const [draftsLoaded, setDraftsLoaded] = createSignal(false)
    const saved = savedPrompt()
    const h = mount({ link: { workerId: 'linked' }, draftsLoaded })
    expect(h.creation.startingWorkspace()).toBe(false)
    expect(h.linked()).toBe(true)
    h.drafts.hydratePersisted(deserializeDraftTabs(saved))
    setDraftsLoaded(true)
    expect(h.creation.startingWorkspace()).toBe(true)
    expect(h.welcome().forms.agent).toMatchObject({ prompt: 'Saved prompt', workerId: 'linked', workingDir: '' })
    // The link works once. A reload opens the last used workspace.
    expect(h.linked()).toBe(false)
    h.dispose()
  })

  it('starts without a Worker when the link has none', () => {
    const h = mount({ link: {} })
    expect(h.creation.startingWorkspace()).toBe(true)
    expect(h.welcome().forms.agent.workerId).toBe('')
    h.dispose()
  })
})

describe('draftWorkspaceTitle', () => {
  it.each<[string, (h: Harness) => void, string]>([
    ['the prompt', h => h.drafts.editForm(h.welcome().id, 'agent', { prompt: 'Fix it', workingDir: '/repo' }), 'Fix it'],
    ['the command of a terminal', (h) => {
      h.drafts.update(h.welcome().id, { mode: 'terminal' })
      h.drafts.editForm(h.welcome().id, 'terminal', { initialCommand: 'make test', workingDir: '/repo' })
    }, 'make test'],
    ['the branch of a new worktree', h => h.drafts.editForm(h.welcome().id, 'agent', {
      workingDir: '/repo',
      git: { mode: GitMode.CreateWorktree, worktreeBranch: 'fix-login', worktreeBranchError: null, worktreeBaseBranch: 'main' },
    }), 'fix-login'],
    ['the folder', h => h.drafts.editForm(h.welcome().id, 'agent', { workingDir: '/src/leapmux' }), 'leapmux'],
    ['no folder of a scratch start', (h) => {
      h.drafts.update(h.welcome().id, { scratch: true })
      h.drafts.editForm(h.welcome().id, 'agent', { workingDir: '/data/scratch/x7' })
    }, 'New workspace'],
  ])('takes %s', (_label, edit, title) => {
    const h = mount()
    edit(h)
    expect(draftWorkspaceTitle(h.welcome())).toBe(title)
    h.dispose()
  })
})
