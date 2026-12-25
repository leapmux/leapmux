import type { WorkspaceStartPoint } from '~/components/workspace/workspaceStartPoint'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { WorkspaceTitles } from '~/stores/accountKeyring.store'
import type { DraftTab, DraftTabStore } from '~/stores/draftTabs.store'
import type { createSectionStore } from '~/stores/section.store'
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

/** What starts in the new workspace. Every absent field takes its default. */
export interface StartWorkspaceArgs {
  sectionId?: string | null | undefined
  startPoint?: WorkspaceStartPoint | undefined
  mode?: 'agent' | 'terminal' | undefined
  scratch?: boolean | undefined
}

/** One new workspace. The client generates the ID, because the seal of the title binds it. */
export interface WorkspaceCreationRequest {
  workspaceId: string
  title: string
  sectionId: string
}

interface WorkspaceCreationOptions {
  sectionStore: ReturnType<typeof createSectionStore>
  titles: WorkspaceTitles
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

/**
 * The Hub refused the request, so no workspace exists. After any other failure, one can exist.
 * That includes a title that this browser could not seal: this attempt sent nothing, but an
 * earlier attempt with the same ID can have reached the Hub.
 */
export function isDefinitiveWorkspaceCreationError(err: unknown): boolean {
  return err instanceof ConnectError && [
    Code.InvalidArgument,
    Code.NotFound,
    Code.FailedPrecondition,
    Code.AlreadyExists,
    Code.PermissionDenied,
  ].includes(err.code)
}

function sameBytes(a: Uint8Array, b: Uint8Array): boolean {
  return a.length === b.length && a.every((byte, i) => byte === b[i])
}

/** The title that the launch of `draft` gives its workspace. */
export function draftWorkspaceTitle(draft: DraftTab): string {
  if (draft.mode === 'browser' || draft.mode === 'file')
    return titleFromLaunch({ workingDir: draft.forms.browser.workingDir })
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

  async function send(request: WorkspaceCreationRequest, sealedMeta: Uint8Array): Promise<Workspace> {
    const controller = new AbortController()
    controllers.add(controller)
    try {
      const reply = await workspaceClient.createWorkspace({
        workspaceId: request.workspaceId,
        sealedMeta,
        sectionId: request.sectionId,
        clientId: laneClientId('workspaces'),
        clientSeq: nextLaneClientSeq('workspaces'),
      }, { signal: controller.signal })
      if (!reply.workspace)
        throw new Error('The Hub returned no workspace.')
      return reply.workspace
    }
    finally {
      controllers.delete(controller)
    }
  }

  /**
   * Whether nobody used the workspace of an earlier attempt. The user can have found it in
   * the sidebar while the answer was lost, and a late retry must not take it from them.
   * Another revision is a rename, unless `sameTitle` shows that an earlier attempt wrote it.
   */
  async function isUntouched(workspace: Workspace, sameTitle: boolean): Promise<boolean> {
    if ((workspace.revision !== 1n && !sameTitle) || workspace.archiveState === WorkspaceArchiveState.ARCHIVED)
      return false
    const { tabs } = await workspaceClient.listTabs({ workspaceIds: [workspace.id] })
    return tabs.length === 0
  }

  /**
   * Give the workspace of an earlier attempt the section and the title of this one. The title
   * comes last, because its revision tells a later attempt that this correction is complete.
   */
  async function correct(workspace: Workspace, request: WorkspaceCreationRequest, sealedMeta: Uint8Array, sameTitle: boolean): Promise<void> {
    // The items of this browser can be older than the workspace.
    const { items } = await sectionClient.listSections({})
    const placed = items.find(item => item.workspaceId === workspace.id)?.sectionId ?? ''
    if (request.sectionId && placed !== request.sectionId) {
      await workspaceClient.moveWorkspace({
        workspaceId: workspace.id,
        sectionId: request.sectionId,
        expectedArchiveState: WorkspaceArchiveState.ACTIVE,
        clientId: laneClientId('workspaces'),
        clientSeq: nextLaneClientSeq('workspaces'),
      })
    }
    if (!sameTitle) {
      await workspaceClient.updateWorkspaceMeta({
        workspaceId: workspace.id,
        sealedMeta,
        expectedRevision: workspace.revision,
        clientId: laneClientId('workspaces'),
        clientSeq: nextLaneClientSeq('workspaces'),
      })
    }
  }

  /**
   * Create a workspace, and resolve its ID. A repeated request with the same ID continues
   * the earlier attempt. `onNewId` reports another ID, which the caller must keep in place
   * of its own, before the request with it leaves.
   */
  async function createWorkspace(request: WorkspaceCreationRequest, onNewId: (workspaceId: string) => void = () => {}): Promise<string> {
    const current = captureLifetime()
    const requireCurrent = () => {
      if (!current())
        throw new Error('The account changed.')
    }
    let attempt = request
    let sealedMeta = await opts.titles.sealTitle(attempt.workspaceId, attempt.title)
    requireCurrent()
    let workspace = await send(attempt, sealedMeta)
    requireCurrent()
    // Each seal has its own nonce, so another envelope comes from an earlier attempt, also
    // when it holds the same title.
    if (!sameBytes(workspace.sealedMeta, sealedMeta)) {
      const sameTitle = await opts.titles.openTitle(workspace) === attempt.title
      requireCurrent()
      if (await isUntouched(workspace, sameTitle)) {
        requireCurrent()
        await correct(workspace, attempt, sealedMeta, sameTitle)
      }
      else {
        requireCurrent()
        attempt = { ...attempt, workspaceId: generateId() }
        onNewId(attempt.workspaceId)
        sealedMeta = await opts.titles.sealTitle(attempt.workspaceId, attempt.title)
        requireCurrent()
        workspace = await send(attempt, sealedMeta)
      }
      requireCurrent()
    }
    opts.titles.rememberTitle(workspace.id, sealedMeta, attempt.title)
    batch(() => {
      refresh()
      setAwaitedLayout({ workspaceId: workspace.id, layoutRetry: createLayoutRetry(workspace.id, attempt, sealedMeta, current) })
    })
    return workspace.id
  }

  // A successful creation can precede the delivery of its first tile. The same request again
  // asks the Hub to send it, and creates nothing.
  function createLayoutRetry(workspaceId: string, request: WorkspaceCreationRequest, sealedMeta: Uint8Array, current: () => boolean): LayoutRetry {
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
          const reply = await send(request, sealedMeta)
          if (!stillAwaited())
            return
          if (reply.id !== workspaceId)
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
          const tileId = opts.layout.hasProjectedTreeFor(workspaceId)
            ? opts.layout.firstLeafIdFor(workspaceId)
            : undefined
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
          agent: { ...fresh.agent, prompt: saved.forms.agent.prompt, attachments: saved.forms.agent.attachments },
          terminal: { ...fresh.terminal, initialCommand: saved.forms.terminal.initialCommand, git: initialIntentForMode(GitMode.Current) },
          browser: { ...fresh.browser, url: saved.forms.browser.url },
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
    clearAwaitedLayout: () => setAwaitedLayout(undefined),
    workspaceToReveal,
    clearReveal: () => setWorkspaceToReveal(undefined),
  }
}
