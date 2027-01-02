import type { WorkspaceStartPoint } from '~/components/workspace/workspaceStartPoint'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { DraftTab, DraftTabStore } from '~/stores/draftTabs.store'
import type { createSectionStore } from '~/stores/section.store'
import type { WorkspaceTitlesStore } from '~/stores/workspaceTitles.store'
import { Code, ConnectError } from '@connectrpc/connect'
import { batch, createEffect, createRoot, createSignal, onCleanup, untrack } from 'solid-js'
import { unwrap } from 'solid-js/store'
import { sectionClient, workspaceClient } from '~/api/clients'
import { startPointDialogSetup } from '~/components/workspace/workspaceStartPoint'
import { WorkspaceArchiveState } from '~/generated/proto/leapmux/v1/common_pb'
import { GitMode, initialIntentForMode } from '~/hooks/useGitModeState'
import { formatErrorMessage } from '~/lib/errors'
import { laneClientId, nextLaneClientSeq } from '~/lib/sync/clientId'
import { generateId } from '~/lib/sync/id'
import { titleFromLaunch } from '~/lib/workspaceTitle'
import { newDraft, NO_WORKSPACE_TILE_ID } from '~/stores/draftTabs.store'
import { holdsTask, newMemoryTask } from '~/stores/memoryTask'

/** What starts in the new workspace. Every absent field takes its default. */
export interface StartWorkspaceArgs {
  sectionId?: string | null | undefined
  startPoint?: WorkspaceStartPoint | undefined
  mode?: 'agent' | 'terminal' | undefined
  scratch?: boolean | undefined
  /** The name of a repository whose shared memory the agent writes into its AGENTS.md, in a new worktree. */
  incorporateMemoryOf?: string | undefined
}

/** One new workspace. The client generates the ID, so a repeated request creates it only once. */
export interface WorkspaceCreationRequest {
  workspaceId: string
  title: string
  /** The Worker of its first tab, which gets the title. */
  workerId: string
  sectionId: string
}

interface WorkspaceCreationOptions {
  sectionStore: ReturnType<typeof createSectionStore>
  titles: Pick<WorkspaceTitlesStore, 'readTitle' | 'setFirstTitle'>
  drafts: DraftTabStore
  layout: {
    hasProjectedTreeFor: (workspaceId: string) => boolean
    firstLeafIdFor: (workspaceId: string) => string | null | undefined
  }
  loadWorkspaces: () => Promise<void>
  loadSections: () => Promise<void>
  selectionIntent: () => number
  /** Open a workspace. */
  select: (workspaceId: string) => void
  /** Leave the open workspace, so that the launcher without a workspace shows. */
  clearSelection: () => void
  /** The link `?newWorkspace=true&workerId=…`. It identifies a machine, not a repository. */
  startLink: {
    requested: () => boolean
    workerId: () => string | undefined
    clear: () => void
  }
  /** Whether the saved drafts of the present account are loaded. */
  draftsLoaded: () => boolean
}

export interface LayoutRetry {
  busy: () => boolean
  error: () => string | undefined
  run: () => Promise<void>
}

/** A workspace whose first tile did not arrive yet. */
interface AwaitedLayout {
  workspaceId: string
  layoutRetry: LayoutRetry
}

/** The Hub refused the request, so no workspace exists. After any other failure, one can exist. */
export function isDefinitiveWorkspaceCreationError(err: unknown): boolean {
  return err instanceof ConnectError && [
    Code.InvalidArgument,
    Code.NotFound,
    Code.FailedPrecondition,
    Code.AlreadyExists,
    Code.PermissionDenied,
  ].includes(err.code)
}

/** The Worker that a launch of `draft` starts the first tab on. */
function draftWorkerId({ mode, forms }: DraftTab): string {
  return forms[mode === 'file'
    ? 'browser'
    : mode].workerId
}

/** The title that the launch of `draft` gives its workspace. */
export function draftWorkspaceTitle(draft: DraftTab): string {
  if (draft.mode === 'browser' || draft.mode === 'file')
    return titleFromLaunch({ workingDir: draft.forms.browser.workingDir })
  if (draft.mode === 'computer')
    return 'Computer'
  const form = draft.forms[draft.mode]
  return titleFromLaunch({
    ...(draft.mode === 'agent'
      ? { prompt: draft.forms.agent.prompt }
      : { command: draft.forms.terminal.initialCommand }),
    newBranch: form.git?.mode === GitMode.CreateWorktree
      ? form.git.worktreeBranch
      : undefined,
    // The Worker chooses the path of a scratch folder, and its name says nothing.
    workingDir: draft.scratch
      ? undefined
      : form.workingDir,
  })
}

/**
 * Creates workspaces. A workspace exists from its first tab on, so no dialog asks for a
 * title: the launcher shows without a workspace, and its launch creates one.
 */
export function useWorkspaceCreation(opts: WorkspaceCreationOptions) {
  const [awaitedLayout, setAwaitedLayout] = createSignal<AwaitedLayout>()
  const [workspaceToReveal, setWorkspaceToReveal] = createSignal<string>()
  const [startingWorkspace, setStartingWorkspace] = createSignal(false)
  const tileWaiters = new Set<() => void>()
  let controllers = new Set<AbortController>()
  let generation = 0

  function reset() {
    generation++
    for (const controller of controllers)
      controller.abort()
    controllers = new Set()
    for (const cancel of tileWaiters)
      cancel()
    tileWaiters.clear()
    batch(() => {
      setAwaitedLayout(undefined)
      setWorkspaceToReveal(undefined)
      setStartingWorkspace(false)
    })
  }
  onCleanup(reset)

  function captureLifetime() {
    const accountCurrent = opts.sectionStore.captureSectionAccount()
    const captured = generation
    return () => accountCurrent() && captured === generation
  }

  function refresh() {
    void opts.loadWorkspaces()
    void opts.loadSections()
  }

  async function send(request: WorkspaceCreationRequest): Promise<{ workspace: Workspace, created: boolean }> {
    const controller = new AbortController()
    controllers.add(controller)
    try {
      const reply = await workspaceClient.createWorkspace({
        workspaceId: request.workspaceId,
        sectionId: request.sectionId,
        clientId: laneClientId('workspaces'),
        clientSeq: nextLaneClientSeq('workspaces'),
      }, { signal: controller.signal })
      if (!reply.workspace)
        throw new Error('The Hub returned no workspace.')
      return { workspace: reply.workspace, created: reply.created }
    }
    finally {
      controllers.delete(controller)
    }
  }

  /**
   * Whether nobody used the workspace of an earlier attempt. The user can have found it in
   * the sidebar while the answer was lost, and a late retry must not take it from them. A title
   * that this attempt does not give is a rename, and an unknown title can be one.
   */
  async function isUntouched(workspace: Workspace, { title, workerId }: WorkspaceCreationRequest): Promise<boolean> {
    if (workspace.archiveState === WorkspaceArchiveState.ARCHIVED)
      return false
    const [{ tabs }, present] = await Promise.all([
      workspaceClient.listTabs({ workspaceIds: [workspace.id] }),
      opts.titles.readTitle(workspace.id, workerId).catch(() => undefined),
    ])
    return tabs.length === 0 && (present === '' || present === title)
  }

  /** Move the workspace of an earlier attempt to the section of this one. */
  async function correctSection(workspaceId: string, sectionId: string): Promise<void> {
    if (!sectionId)
      return
    // The items of this browser can be older than the workspace.
    const { items } = await sectionClient.listSections({})
    if (items.find(item => item.workspaceId === workspaceId)?.sectionId === sectionId)
      return
    await workspaceClient.moveWorkspace({
      workspaceId,
      sectionId,
      expectedArchiveState: WorkspaceArchiveState.ACTIVE,
      clientId: laneClientId('workspaces'),
      clientSeq: nextLaneClientSeq('workspaces'),
    })
  }

  /**
   * Create a workspace, and resolve its ID. A repeated request with the same ID continues
   * the earlier attempt. `onNewId` reports another ID, which the caller must keep in place
   * of its own, before the request with it leaves. It does not wait for the title, which shows
   * at once and arrives at the Workers by itself.
   */
  async function createWorkspace(request: WorkspaceCreationRequest, onNewId: (workspaceId: string) => void = () => {}): Promise<string> {
    const current = captureLifetime()
    const requireCurrent = () => {
      if (!current())
        throw new Error('The account changed.')
    }
    let attempt = request
    let { workspace, created } = await send(attempt)
    requireCurrent()
    if (!created) {
      const untouched = await isUntouched(workspace, attempt)
      requireCurrent()
      if (untouched) {
        await correctSection(workspace.id, attempt.sectionId)
      }
      else {
        attempt = { ...attempt, workspaceId: generateId() }
        onNewId(attempt.workspaceId)
        workspace = (await send(attempt)).workspace
      }
      requireCurrent()
    }
    batch(() => {
      opts.titles.setFirstTitle(workspace.id, attempt.title, attempt.workerId)
      refresh()
      setAwaitedLayout({ workspaceId: workspace.id, layoutRetry: createLayoutRetry(workspace.id, attempt, current) })
    })
    return workspace.id
  }

  // A successful creation can precede the delivery of its first tile. The same request again
  // asks the Hub to send it, and creates nothing.
  function createLayoutRetry(workspaceId: string, request: WorkspaceCreationRequest, current: () => boolean): LayoutRetry {
    const [busy, setBusy] = createSignal(false)
    const [failure, setFailure] = createSignal<string>()
    const retry: LayoutRetry = {
      busy,
      error: failure,
      run: async () => {
        const stillAwaited = () => current() && awaitedLayout()?.layoutRetry === retry
        if (busy() || !stillAwaited())
          return
        setBusy(true)
        setFailure(undefined)
        try {
          const { workspace } = await send(request)
          if (!stillAwaited())
            return
          if (workspace.id !== workspaceId)
            throw new Error('The Hub returned a different workspace.')
          refresh()
        }
        catch (err) {
          if (stillAwaited())
            setFailure(formatErrorMessage(err, 'Could not load this workspace.'))
        }
        finally {
          setBusy(false)
        }
      },
    }
    return retry
  }

  const firstTileOf = (workspaceId: string): string | undefined => opts.layout.hasProjectedTreeFor(workspaceId)
    ? opts.layout.firstLeafIdFor(workspaceId) || undefined
    : undefined

  // The Hub sent the layout, so nothing waits for it any more, and a late click on Retry sends nothing.
  createEffect(() => {
    const awaited = awaitedLayout()
    if (awaited && firstTileOf(awaited.workspaceId))
      setAwaitedLayout(undefined)
  })

  /** Wait until the layout holds the first tile of a workspace. It resolves undefined when `keepWaiting` ends. */
  function waitForFirstTile(workspaceId: string, keepWaiting: () => boolean = () => true): Promise<string | undefined> {
    const current = captureLifetime()
    let cancel = () => {}
    const firstTile = new Promise<string | undefined>((resolve) => {
      createRoot((dispose) => {
        let settled = false
        const finish = (tileId?: string) => {
          if (settled)
            return
          settled = true
          // The effect below can finish while the root is still set up.
          queueMicrotask(dispose)
          resolve(tileId)
        }
        cancel = () => finish()
        createEffect(() => {
          if (!current() || !keepWaiting()) {
            finish()
            return
          }
          const tileId = firstTileOf(workspaceId)
          if (tileId)
            finish(tileId)
        })
      })
    })
    tileWaiters.add(cancel)
    return firstTile.finally(() => tileWaiters.delete(cancel))
  }

  /**
   * Create the workspace of a draft that the user launches, and wait for its first tile. The
   * draft keeps the ID until then, so a retry and a reload continue the same attempt.
   */
  async function ensureWorkspaceForDraft(draftId: string): Promise<{ workspaceId: string, tileId: string } | undefined> {
    const { drafts } = opts
    const draft = drafts.get(draftId)
    if (!draft)
      return undefined
    const draftGeneration = drafts.generation()
    const stillThere = () => drafts.generation() === draftGeneration && drafts.get(draftId) !== undefined
    // The launch opens its workspace only while the launcher still shows its draft.
    // `startWorkspace` shows it again, also after the user opened another workspace.
    const intent = opts.selectionIntent()
    const shownAgain = () => startingWorkspace() && drafts.welcome().id === draftId
    const open = (id: string) => batch(() => {
      setStartingWorkspace(false)
      setWorkspaceToReveal(id)
      opts.select(id)
    })
    const workspaceId = draft.pendingWorkspaceId ?? generateId()
    drafts.update(draftId, { pendingWorkspaceId: workspaceId })
    let created: string
    try {
      created = await createWorkspace(
        {
          workspaceId,
          title: draftWorkspaceTitle(draft),
          workerId: draftWorkerId(draft),
          sectionId: draft.targetSectionId ?? opts.sectionStore.getInProgressSection()?.id ?? '',
        },
        (newId) => {
          if (stillThere())
            drafts.update(draftId, { pendingWorkspaceId: newId })
        },
      )
    }
    catch (err) {
      if (stillThere() && isDefinitiveWorkspaceCreationError(err))
        drafts.update(draftId, { pendingWorkspaceId: undefined })
      throw err
    }
    if (!stillThere())
      return undefined
    if (intent === opts.selectionIntent() || shownAgain())
      open(created)
    const tileId = await waitForFirstTile(created, stillThere)
    if (tileId === undefined)
      return undefined
    // The draft moves to its new workspace now, so the launcher without a workspace would be empty.
    if (shownAgain())
      open(created)
    return { workspaceId: created, tileId }
  }

  /**
   * Show the launcher without a workspace, also when other workspaces exist. The first tab
   * then creates the workspace. A prompt that the launcher holds stays, and every other
   * choice of an earlier call goes back to its default.
   */
  function startWorkspace(args: StartWorkspaceArgs = {}): void {
    const { drafts } = opts
    batch(() => {
      opts.clearSelection()
      setStartingWorkspace(true)
      const draft = drafts.welcome()
      if (draft.phase !== 'editing')
        return
      const setup = startPointDialogSetup(args.startPoint ?? { kind: 'directory' })
      const location = { workerId: setup.workerId ?? '', workingDir: setup.workingDir ?? '' }
      const seed = {
        workspaceId: '',
        tileId: NO_WORKSPACE_TILE_ID,
        ...location,
        ...(setup.stickyKey !== undefined
          ? { stickyKey: setup.stickyKey }
          : {}),
        ...(setup.pathInfoSeed !== undefined
          ? { pathInfoSeed: setup.pathInfoSeed }
          : {}),
        exact: args.startPoint?.kind === 'repo',
      }
      const saved = structuredClone(unwrap(draft))
      const { prompt, attachments, memoryTask } = saved.forms.agent
      // The prompt stays, so the task in it stays also. A task of another repository can then take its place, and the
      // browser storage gets no text of an entry.
      const task = memoryTask && holdsTask(prompt, memoryTask)
        ? memoryTask
        : undefined
      const fresh = newDraft(seed, drafts.generation()).forms
      // A new object, and not an update: a launcher on screen reads its draft object until it
      // mounts again, so it would launch with the fields from before this call. The ID stays,
      // so the attachments and the last text of the form that leaves the screen stay also.
      drafts.replaceDraft(draft.id, {
        ...saved,
        mode: args.mode ?? 'agent',
        targetSectionId: args.sectionId ?? undefined,
        scratch: args.scratch ?? false,
        origin: seed,
        forms: {
          agent: {
            ...fresh.agent,
            prompt,
            attachments,
            memoryTask: task,
            ...(args.incorporateMemoryOf !== undefined
              ? {
                  git: initialIntentForMode(GitMode.CreateWorktree),
                  initialGitMode: GitMode.CreateWorktree,
                  memoryTask: { ...newMemoryTask(args.incorporateMemoryOf), ...(task && { taskId: task.taskId, text: task.text }) },
                }
              : {}),
          },
          terminal: { ...fresh.terminal, initialCommand: saved.forms.terminal.initialCommand, git: initialIntentForMode(GitMode.Current) },
          browser: { ...fresh.browser, url: saved.forms.browser.url },
          computer: { ...fresh.computer, mode: saved.forms.computer.mode },
        },
      })
    })
  }

  // The link waits for the saved drafts, because a saved draft could replace its Worker otherwise.
  createEffect(() => {
    if (!opts.startLink.requested() || !opts.draftsLoaded())
      return
    const workerId = opts.startLink.workerId()
    untrack(() => startWorkspace({
      startPoint: {
        kind: 'directory',
        ...(workerId
          ? { workerId }
          : {}),
      },
    }))
    opts.startLink.clear()
  })

  return {
    createWorkspace,
    ensureWorkspaceForDraft,
    waitForFirstTile,
    startWorkspace,
    /** True from `startWorkspace` until the user opens a workspace or the launch creates one. */
    startingWorkspace,
    stopStarting: () => setStartingWorkspace(false),
    reset,
    refresh,
    awaitedLayout,
    workspaceToReveal,
    clearReveal: () => setWorkspaceToReveal(undefined),
  }
}
