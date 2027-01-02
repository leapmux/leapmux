import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Accessor } from 'solid-js'
import type { AgentInfo, OpenAgentRequest } from '~/generated/proto/leapmux/v1/agent_pb'
import type { GitSetup } from '~/generated/proto/leapmux/v1/git_pb'
import type { PublishedTab, TabCreation, TabPlacement, TabPresentation } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import type { LayoutState } from '~/lib/layout'
import type { DraftOrigin } from '~/stores/draftTabs.store'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { OptimisticRepoGitSource } from '~/stores/tab.helpers'
import type { FileOpenSource, Tab } from '~/stores/tab.types'
import type { TabMetadata, TabMetadataStore, TabWritesLanded } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { clone, create, toJsonString } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { batch, createComputed, createEffect, createSignal, on, onCleanup, untrack } from 'solid-js'
import { layoutClient } from '~/api/clients'
import { workerAgent, workerPrivate, workerTerminal } from '~/api/workerRpc'
import { effectiveTabDirectory, isKnownViewer } from '~/components/workspace/workspaceTabTree.model'
import { OpenAgentRequestSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { RpcErrorReason } from '~/generated/proto/leapmux/v1/channel_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabCreationSchema, TabInsertion, TabPlacementSchema, TabPresentationSchema } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { OpenTerminalRequestSchema } from '~/generated/proto/leapmux/v1/terminal_pb'
import { RegisterTabPayloadRequestSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { resolveSettingsTabFields } from '~/hooks/agentEvents'
import { requestFrame } from '~/lib/animationFrame'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import {
  canParentTab,
  cmpStr,
  getLayoutBridge,
  layoutStateFromSnapshot,
  tabWorkspaces,
} from '~/lib/layout'
import { basename } from '~/lib/paths'
import { primeSoftKeyboardForFocusTransfer } from '~/lib/softKeyboard'
import { generateId } from '~/lib/sync/id'
import { tabPayloadTypeForView, tabPayloadView } from '~/lib/tabPayload'
import { parseTabKey, planOptimisticRepoGit, protoToAgentTabFields, tabKey, withoutLiveStatusFields } from '~/stores/tab.helpers'
import { tabPayloadMetadata, watchTabWrites } from '~/stores/tabMetadata.store'
import { LaunchFolderGoneError } from './launchFolder'
import { focusTile } from './tileLifecycle'

export interface TabCreationOrigin {
  expectedLeafRev?: bigint
  draftOrigin?: DraftOrigin | undefined
  parentTabId?: string | undefined
  tileId?: string | undefined
  /** Insert beside this tab even when a different tab is active. */
  afterTabId?: string
  onParentInvalid?: ((parentTabId: string) => void) | undefined
  workspaceId: string
  workerId: string
  /** Distinguishes independent UI actions with the same resource configuration. */
  retryKey: string
  /** The current instance of the initiating dialog, when a dialog owns the action. */
  viewIdentity?: Accessor<unknown>
  /** Account-scoped bookkeeping after the Worker confirms publication. */
  onCommitted?: (publication: PublishedTab, isCurrent: () => boolean, primaryDirectory?: string) => void
  /** Local UI completion after the canonical tab arrives, with that tab. */
  onObserved?: (tab?: Tab) => void
  onError: (error: unknown) => void
  /**
   * Runs after the placement is captured and before the request goes to the
   * Worker. A `LaunchFolderGoneError` from it ends the creation.
   */
  beforeSend?: (() => Promise<void>) | undefined
  /**
   * Whether the arrival selects the new tab, as a new tab normally does: it
   * becomes the active tab of its tile, its tile takes the focus, and so does
   * its editor. False adds the tab beside the tab that its tile shows, and that
   * tab stays on screen. Default true.
   */
  select?: boolean | undefined
}

export interface AgentTabCreation extends TabCreationOrigin {
  request: Omit<MessageInitShape<typeof OpenAgentRequestSchema>, 'creation' | '$typeName'>
  seedGitFromActiveTab?: boolean
}

export interface TerminalTabCreation extends TabCreationOrigin {
  /** A launcher that had to wait for a tile captured the tap before waiting. */
  cancelKeyboardTransfer?: () => void
  request: Omit<MessageInitShape<typeof OpenTerminalRequestSchema>, 'target' | '$typeName'>
  seedGitFromActiveTab?: boolean
}

export interface PayloadTabCreation extends TabCreationOrigin {
  /** A layout event can mount the tab before the Worker replies. Install its local state before sending. */
  initialView?: Pick<TabMetadata, 'searchSeed' | 'overviewTarget' | 'memoryTarget' | 'automationTarget' | 'attemptTarget'> | undefined
  request: Omit<MessageInitShape<typeof RegisterTabPayloadRequestSchema>, 'creation' | '$typeName'>
  fileOpenSource?: FileOpenSource
  presentation?: MessageInitShape<typeof TabPresentationSchema>
  explicitFile?: {
    requestKey: string
    checkoutRoot: string
    reuseExisting: () => boolean
  } | undefined
}

/** Placement and account captured before a payload open does asynchronous work. */
export interface PayloadOpenOrigin {
  workspaceId: string
  registerPayload: (input: Omit<PayloadTabCreation, 'workspaceId'>) => Promise<boolean>
}

export type AgentCreationSubmission = Omit<AgentTabCreation, 'workspaceId' | 'retryKey' | 'viewIdentity' | 'onObserved'>
export type TerminalCreationSubmission = Omit<TerminalTabCreation, 'workspaceId' | 'retryKey' | 'viewIdentity' | 'onObserved'>

export interface UseTabCreationOptions {
  userId: Accessor<string | undefined>
  state: Accessor<LayoutState | null>
  activeWorkspaceId: Accessor<string | null | undefined>
  interactionRevision?: () => number
  view: TabView
  metadata: TabMetadataStore
  selection: TabSelectionStore
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore?: ReturnType<typeof createFloatingWindowStore> | undefined
  repoGitStore: ReturnType<typeof createRepoGitStore>
  settingsPendingAxes: (id: string) => ReadonlySet<string>
  selectWorkspace: (id: string) => void
  focusEditor: (isCurrent?: () => boolean) => void
  /** Called after a newly created tab is observed and activated in the shell. */
  onTabActivated?: (tab: Tab, expectedWorktreeBranch: string | undefined) => void
}

interface AccountLifetime {
  readonly account: string
  readonly generation: number
}

interface TabSelectionSnapshot {
  storedKey: string | null | undefined
  effectiveKey: string | null
}

interface CreationFrame extends AccountLifetime {
  activeWorkspace: string | null | undefined
  navigationRevision: number
  interactionRevision: number | undefined
  focusedTile: string | null
  sourceTab: OptimisticRepoGitSource | undefined
  selectedWorkspaceTab: TabSelectionSnapshot | undefined
  selectedFocusedTab: TabSelectionSnapshot | undefined
  view: Accessor<unknown> | undefined
  viewIdentity: unknown
}

interface CreationObserver {
  workspaceId: string
  onObserved: TabCreationOrigin['onObserved']
  onError: TabCreationOrigin['onError']
  onParentInvalid: TabCreationOrigin['onParentInvalid']
  /** See `TabCreationOrigin.select`. */
  select: boolean
  frame: CreationFrame
  destinationFocus: string | null
  selectedDestinationTab: TabSelectionSnapshot
  selectedPlacementTab: TabSelectionSnapshot | undefined
  resolve: (observed: boolean) => void
}

function newWorktreeBranch(gitSetup: GitSetup | undefined): string | undefined {
  const mode = gitSetup?.mode
  return mode?.case === 'createWorktree' ? mode.value.branch : undefined
}

function launchDirectory(directory: string, git?: GitSetup, scratch?: boolean) {
  if (scratch || git?.mode.case === 'createWorktree')
    return ''
  if (git?.mode.case === 'useWorktree') {
    const { selector } = git.mode.value
    return selector.case === 'path' ? selector.value : ''
  }
  return directory
}

interface PreparedTabCreation {
  draftOrigin: DraftOrigin | undefined
  completion?: Promise<boolean> | undefined
  operation: CreationOperation
  frame: CreationFrame
  creation: TabCreation & { placement: TabPlacement }
  signal: AbortSignal
  sending: boolean
  seenLive: boolean
  publication: PublishedTab | undefined
  primaryDirectory?: string
  expectedWorktreeBranch: string | undefined
  send: () => Promise<PublishedTab>
  onCommitted: TabCreationOrigin['onCommitted']
  observers: Set<CreationObserver>
  fileViews: Map<Accessor<unknown>, unknown>
}

type CreationContext = Omit<PreparedTabCreation, 'send'>

type CreationStage
  = { kind: 'ready' }
    | { kind: 'placing', result: Promise<boolean>, workspaceId: string, draftId: string | undefined }
    | { kind: 'tab_pending', prepared: PreparedTabCreation }

interface CreationOperation {
  readonly key: string
  readonly retryKey: string
  readonly lifetime: AccountLifetime
  readonly type: TabType
  readonly workerId: string
  readonly controller: AbortController
  stage: CreationStage
}

interface AttemptPreparation {
  operation: CreationOperation
  origin: TabCreationOrigin
  frame: CreationFrame
  presentation?: TabPresentation | undefined
  placement: () => TabPlacement
  prepare: (attempt: CreationContext) => PreparedTabCreation['send']
}

function hashBytesFnv1aPair(data: Uint8Array): string {
  // Two independent 32-bit FNV-1a lanes (different seeds) keep the digest fast
  // and synchronous without base64-encoding up to 10 MiB into the Map key.
  let h1 = 0x811C9DC5
  let h2 = 0x050C5D1F
  for (let i = 0; i < data.length; i++) {
    const b = data[i]!
    h1 ^= b
    h1 = Math.imul(h1, 0x01000193)
    h2 ^= b ^ (i & 0xFF)
    h2 = Math.imul(h2, 0x01000193)
  }
  return `${(h1 >>> 0).toString(16).padStart(8, '0')}${(h2 >>> 0).toString(16).padStart(8, '0')}`
}

export function agentRequestKey(request: OpenAgentRequest): string {
  if (request.initialAttachments.length === 0)
    return toJsonString(OpenAgentRequestSchema, request)
  const attachments = request.initialAttachments
  const attachmentDigest = attachments.map(att => ({
    filename: att.filename,
    mimeType: att.mimeType,
    size: att.data.byteLength,
    hash: hashBytesFnv1aPair(att.data),
  }))
  request.initialAttachments = []
  let base: string
  try {
    base = toJsonString(OpenAgentRequestSchema, request)
  }
  finally {
    request.initialAttachments = attachments
  }
  return `${base}|att:${JSON.stringify(attachmentDigest)}`
}

function captureAgentRequest(input: AgentTabCreation['request']): OpenAgentRequest {
  const { initialAttachments, ...rest } = input
  const request = clone(OpenAgentRequestSchema, create(OpenAgentRequestSchema, rest))
  if (initialAttachments?.length) {
    // Copy attachment metadata without duplicating up to 10 MiB Uint8Array buffers.
    request.initialAttachments = create(OpenAgentRequestSchema, { initialAttachments }).initialAttachments
  }
  request.creation = undefined
  // A copy of the settings has no launch, because its source gives every setting.
  if (request.launch)
    request.launch.options = Object.fromEntries(Object.entries(request.launch.options).sort(([left], [right]) => cmpStr(left, right)))
  return request
}

export function isDefinitiveTabCreationError(error: unknown): boolean {
  if (error instanceof LaunchFolderGoneError)
    return true
  if (error instanceof ChannelError && error.source === 'rpc') {
    return error.code === Code.Aborted
      || error.code === Code.InvalidArgument
      || error.code === Code.NotFound
      || error.code === Code.PermissionDenied
      || error.code === Code.Unimplemented
      || (error.code === Code.FailedPrecondition && error.reason === RpcErrorReason.TAB_CREATION_REFUSED)
  }
  if (error instanceof ConnectError) {
    return error.code === Code.InvalidArgument
      || error.code === Code.NotFound
      || error.code === Code.PermissionDenied
      || error.code === Code.Unimplemented
  }
  return false
}

function isParentTabCreationError(error: unknown): error is ChannelError {
  return error instanceof ChannelError && error.source === 'rpc' && error.code === Code.Aborted
}

function runLocalCallback(callback: () => void) {
  try {
    callback()
  }
  catch (error) {
    console.warn('Tab creation callback failed', error)
  }
}

/** Owns immutable attempts and local completion while canonical state owns tabs. */
export function useTabCreation(options: UseTabCreationOptions) {
  const operations = new Map<string, CreationOperation>()
  const [revision, setRevision] = createSignal(0)
  let account = untrack(options.userId)
  let generation = 0
  let disposed = false
  const changed = () => setRevision(value => value + 1)

  function accountIsCurrent(lifetime: AccountLifetime) {
    return !disposed && lifetime.account === options.userId() && lifetime.generation === generation
  }

  function viewIsCurrent(frame: CreationFrame) {
    return !frame.view || frame.view() === frame.viewIdentity
  }

  function reportCreationError(origin: Pick<TabCreationOrigin, 'onError'>, frame: CreationFrame, error: unknown): false {
    if (accountIsCurrent(frame) && viewIsCurrent(frame))
      runLocalCallback(() => origin.onError(error))
    return false
  }

  function forgetAttempts() {
    generation++
    for (const operation of operations.values()) {
      operation.controller.abort()
      if (operation.stage.kind === 'tab_pending') {
        for (const observer of operation.stage.prepared.observers)
          observer.resolve(false)
      }
    }
    operations.clear()
  }

  function syncAccount() {
    const current = options.userId()
    if (current !== account) {
      account = current
      forgetAttempts()
    }
  }

  function workspaceSelection(workspaceId: string): TabSelectionSnapshot {
    return {
      storedKey: options.selection.state.activeByWorkspace[workspaceId],
      effectiveKey: options.selection.activeKeyForWorkspace(workspaceId),
    }
  }

  function tileSelection(tileId: string): TabSelectionSnapshot {
    return {
      storedKey: options.selection.state.activeByTile[tileId],
      effectiveKey: options.selection.activeKeyForTile(tileId),
    }
  }

  function selectionUnchanged(before: TabSelectionSnapshot | undefined, current: TabSelectionSnapshot, createdKey?: string): boolean {
    // Recording a visible fallback fills the stored pointer without changing the visible selection.
    // An empty destination tile can also record the tab this attempt just published before the Worker replies.
    return before !== undefined && (
      before.storedKey === current.storedKey
      || (current.storedKey === before.effectiveKey && current.effectiveKey === before.effectiveKey)
      || (createdKey !== undefined && !before.storedKey && before.effectiveKey === null && current.storedKey === createdKey && current.effectiveKey === createdKey)
    )
  }

  function effectiveFocusedTile(workspaceId: string): string | null {
    // Recording focus on the visible default tile must not cancel an open
    // that started before the browser stored that tile's focus.
    return options.layoutStore.focusedTileIdFor(workspaceId) ?? options.layoutStore.firstLeafIdFor(workspaceId)
  }

  let navigationRevision = 0
  createComputed(on(
    [options.activeWorkspaceId, options.layoutStore.focusedTileId],
    () => { navigationRevision++ },
    { defer: true },
  ))

  function captureFrame(origin: Pick<TabCreationOrigin, 'viewIdentity' | 'draftOrigin' | 'afterTabId'> & { workspaceId?: string }): CreationFrame | undefined {
    syncAccount()
    if (disposed || !account)
      return undefined
    const activeWorkspace = options.activeWorkspaceId()
    const focusedTile = activeWorkspace
      ? effectiveFocusedTile(activeWorkspace)
      : null
    const source = origin.afterTabId && origin.workspaceId
      ? options.view.forWorkspace(origin.workspaceId).find(tab => tab.id === origin.afterTabId)
      : focusedTile
        ? options.selection.activeTabForTile(focusedTile)
        : activeWorkspace
          ? options.selection.activeTabForWorkspace(activeWorkspace)
          : undefined
    return {
      account,
      generation,
      activeWorkspace,
      navigationRevision,
      interactionRevision: origin.draftOrigin
        ? options.interactionRevision?.()
        : undefined,
      focusedTile,
      // Retain Git facts without retaining a terminal screen or agent catalogs.
      sourceTab: source
        ? {
            workerId: source.workerId,
            workingDir: source.workingDir,
            gitToplevel: source.gitToplevel,
            ...(source.type === TabType.TERMINAL
              ? { shellStartDir: source.shellStartDir }
              : {}),
          }
        : undefined,
      selectedWorkspaceTab: activeWorkspace
        ? workspaceSelection(activeWorkspace)
        : undefined,
      selectedFocusedTab: focusedTile
        ? tileSelection(focusedTile)
        : undefined,
      view: origin.viewIdentity,
      viewIdentity: origin.viewIdentity?.(),
    }
  }

  // Capture the producer before beforeSend or an asynchronous payload picker
  // can observe a different leaf with the same ID.
  const placementProofs = new WeakMap<TabPlacement, Promise<bigint>>()
  function captureDependency(placement: TabPlacement) {
    if (placement.destination.case !== 'tileId' || placement.expectedLeafRev !== undefined || placementProofs.has(placement))
      return
    const proof = getLayoutBridge()?.awaitPlacement(placement.workspaceId, placement.destination.value)
    if (proof) {
      placementProofs.set(placement, proof)
      // A picker may close without ever submitting this placement.
      void proof.catch(() => {})
    }
  }

  function capturePlacement(origin: Pick<TabCreationOrigin, 'workspaceId' | 'parentTabId' | 'tileId' | 'afterTabId' | 'draftOrigin'>): TabPlacement {
    const { workspaceId, parentTabId, tileId: sourceTileId, draftOrigin: draft } = origin
    const currentAccount = options.userId()
    if (!currentAccount || options.state()?.userId !== currentAccount)
      throw new Error('The workspace is not ready for a new tab yet.')
    const tileId = draft?.tileId ?? sourceTileId ?? (workspaceId === options.activeWorkspaceId()
      ? options.layoutStore.placementTileId()
      : options.layoutStore.focusedLeafIdFor(workspaceId) ?? options.layoutStore.firstLeafIdFor(workspaceId))
    if (!tileId)
      throw new Error('The workspace is not ready for a new tab yet.')
    const selected = options.selection.activeKeyForTile(tileId)
    const anchor = origin.afterTabId ?? (selected ? parseTabKey(selected)?.id : undefined)
    return create(TabPlacementSchema, {
      workspaceId,
      destination: { case: 'tileId', value: tileId },
      insertion: TabInsertion.LAST,
      relativeTabId: anchor ?? '',
      parentTabId: parentTabId ?? '',
    })
  }

  function siblingPlacement(
    origin: TabCreationOrigin,
    directory: string | undefined,
    captured = capturePlacement(origin),
    viewer = false,
  ) {
    const placement = clone(TabPlacementSchema, captured)
    const proof = placementProofs.get(captured)
    if (proof)
      placementProofs.set(placement, proof)
    const draft = origin.draftOrigin
    const parent = origin.parentTabId ?? ''
    const candidates = draft ? [draft.leftId, draft.rightId] : [placement.relativeTabId]
    placement.parentTabId = parent
    placement.relativeTabId = ''
    for (const [index, id] of candidates.entries()) {
      if (!id)
        continue
      const tab = options.view.forWorkspace(origin.workspaceId).find(t => t.id === id)
      if (!tab || tab.pinned || (tab.parentTabId ?? '') !== parent || tab.nativeRootAgentId)
        continue
      if (!parent) {
        if (tab.workerId !== origin.workerId)
          continue
        const sameSettings = origin.afterTabId === id && directory === undefined
        if (!sameSettings) {
          const matches = viewer
            ? isKnownViewer(tab)
            : directory && (effectiveTabDirectory(tab) === directory || tab.gitToplevel === directory)
          if (!matches)
            continue
        }
      }
      placement.relativeTabId = id
      placement.insertion = index === 0 ? TabInsertion.AFTER : TabInsertion.BEFORE
      placement.preferRelativeTab = true
      break
    }
    return placement
  }

  function attemptEnded(attempt: CreationContext) {
    const state = options.state()
    if (state?.userId !== attempt.frame.account)
      return false
    const record = state.tabs[attempt.creation.tabId]
    if (!record)
      return attempt.seenLive
    if (record.tabType !== attempt.operation.type)
      return true
    if (record.workerId && record.workerId !== attempt.operation.workerId)
      return true
    attempt.seenLive = true
    return false
  }

  function validatePublication(attempt: CreationContext, publication: PublishedTab | undefined): PublishedTab {
    if (!publication || publication.tab?.tabId !== attempt.creation.tabId
      || publication.tab.tabType !== attempt.operation.type
      || publication.workspaceId !== attempt.creation.placement?.workspaceId
      || publication.parentTabId !== attempt.creation.placement.parentTabId
      || !publication.tileId || !publication.position) {
      throw new Error('The Worker returned an invalid tab publication.')
    }
    return publication
  }

  function selectionIsCurrent(observer: CreationObserver, attempt: PreparedTabCreation) {
    const frame = observer.frame
    const workspaceId = observer.workspaceId
    const tileId = attempt.creation.placement?.destination.case === 'tileId'
      ? attempt.creation.placement.destination.value
      : undefined
    const createdKey = tabKey({ type: attempt.operation.type, id: attempt.creation.tabId })
    return navigationRevision === frame.navigationRevision
      && (frame.interactionRevision === undefined || options.interactionRevision?.() === frame.interactionRevision)
      && options.activeWorkspaceId() === frame.activeWorkspace
      && (!frame.activeWorkspace || effectiveFocusedTile(frame.activeWorkspace) === frame.focusedTile)
      && (!frame.activeWorkspace || selectionUnchanged(frame.selectedWorkspaceTab, workspaceSelection(frame.activeWorkspace)))
      && (!frame.focusedTile || selectionUnchanged(frame.selectedFocusedTab, tileSelection(frame.focusedTile)))
      && effectiveFocusedTile(workspaceId) === observer.destinationFocus
      && selectionUnchanged(observer.selectedDestinationTab, workspaceSelection(workspaceId))
      && (!tileId || selectionUnchanged(observer.selectedPlacementTab, tileSelection(tileId), createdKey))
  }

  function focusAfterCompletion(observer: CreationObserver, tab: Tab) {
    const completedNavigation = navigationRevision
    const completedInteraction = observer.frame.interactionRevision === undefined
      ? undefined
      : options.interactionRevision?.()
    queueMicrotask(() => {
      if (!accountIsCurrent(observer.frame))
        return
      const completedView = observer.frame.view?.()
      if (observer.frame.view && completedView !== observer.frame.viewIdentity && completedView !== null)
        return
      const isCurrent = () => navigationRevision === completedNavigation
        && (completedInteraction === undefined || options.interactionRevision?.() === completedInteraction)
        && accountIsCurrent(observer.frame)
        && observer.frame.view?.() === completedView
        && options.activeWorkspaceId() === tab.workspaceId
        && options.selection.state.activeByWorkspace[tab.workspaceId] === tabKey(tab)
        && options.layoutStore.focusedTileIdFor(tab.workspaceId) === tab.tileId
      requestAnimationFrame(() => {
        if (isCurrent())
          options.focusEditor(isCurrent)
      })
    })
  }

  function operationIsCurrent(operation: CreationOperation) {
    return accountIsCurrent(operation.lifetime) && operations.get(operation.key) === operation
  }

  function preparedIsCurrent(attempt: CreationContext) {
    return operationIsCurrent(attempt.operation)
      && attempt.operation.stage.kind === 'tab_pending'
      && attempt.operation.stage.prepared === attempt
  }

  function retireOperation(operation: CreationOperation) {
    if (operations.get(operation.key) !== operation)
      return
    operations.delete(operation.key)
    operation.controller.abort()
  }

  function retireAttempt(attempt: PreparedTabCreation) {
    if (preparedIsCurrent(attempt))
      retireOperation(attempt.operation)
  }

  const stopStorageObservation = onStorageAccountChange(() => {
    forgetAttempts()
    changed()
  })

  createEffect(() => {
    options.userId()
    untrack(syncAccount)
    revision()
    options.state()
    for (const operation of operations.values()) {
      if (operation.stage.kind !== 'tab_pending')
        continue
      const attempt = operation.stage.prepared
      const ended = attemptEnded(attempt)
      if (ended)
        attempt.draftOrigin?.onEnded?.()
      for (const [currentView, identity] of attempt.fileViews) {
        if (currentView() !== identity)
          attempt.fileViews.delete(currentView)
      }
      const publishedTab = attempt.publication && options.state()?.userId === attempt.frame.account
        ? options.view.getById(operation.type, attempt.creation.tabId)
        : undefined
      const completionReady = publishedTab?.workerId === operation.workerId
      const detached = ended || completionReady
      const observers = detached
        ? [...attempt.observers]
        : attempt.observers
      if (detached) {
        attempt.observers.clear()
        retireAttempt(attempt)
      }
      for (const observer of observers) {
        if (!accountIsCurrent(observer.frame) || !viewIsCurrent(observer.frame) || ended) {
          attempt.observers.delete(observer)
          observer.resolve(false)
          continue
        }
        if (!completionReady)
          continue
        const tab = options.state()?.userId === observer.frame.account && !attemptEnded(attempt)
          ? options.view.getById(operation.type, attempt.creation.tabId)
          : undefined
        if (!tab || tab.workerId !== operation.workerId) {
          observer.resolve(false)
          continue
        }
        const activate = observer.select && (attempt.draftOrigin?.isCurrent() ?? true) && selectionIsCurrent(observer, attempt)
        batch(() => {
          if (activate) {
            if (options.activeWorkspaceId() !== tab.workspaceId)
              options.selectWorkspace(tab.workspaceId)
            options.selection.setActive(tab)
            if (tab.tileId)
              focusTile(options.layoutStore, options.floatingWindowStore, tab.tileId, tab.workspaceId)
            runLocalCallback(() => options.onTabActivated?.(tab, attempt.expectedWorktreeBranch))
          }
          runLocalCallback(() => observer.onObserved?.(tab))
          observer.resolve(true)
        })
        if (activate)
          focusAfterCompletion(observer, tab)
      }
    }
  })

  onCleanup(() => {
    disposed = true
    stopStorageObservation()
    forgetAttempts()
  })

  function sendAttempt(attempt: PreparedTabCreation) {
    if (attempt.sending || attempt.publication)
      return
    attempt.sending = true
    void Promise.resolve().then(attempt.send).then((publication) => {
      attempt.sending = false
      if (!preparedIsCurrent(attempt) || attemptEnded(attempt))
        return
      attempt.publication = publication
      runLocalCallback(() => attempt.onCommitted?.(publication, () => accountIsCurrent(attempt.frame), attempt.primaryDirectory))
      changed()
    }, async (error: unknown) => {
      attempt.sending = false
      if (!preparedIsCurrent(attempt))
        return
      const observers = [...attempt.observers]
      attempt.observers.clear()
      const definitive = isDefinitiveTabCreationError(error)
      if (definitive) {
        retireOperation(attempt.operation)
        if (!options.state()?.tabs[attempt.creation.tabId])
          options.metadata.remove(attempt.creation.tabId)
      }
      const parentId = attempt.creation.placement.parentTabId
      if (parentId && isParentTabCreationError(error)) {
        try {
          const { snapshot } = await layoutClient.getLayoutSnapshot({
            workspaceIds: [attempt.creation.placement.workspaceId],
          })
          if (!snapshot)
            throw new Error('The Hub did not return the workspace.')
          const state = layoutStateFromSnapshot(snapshot)
          const parent = state.tabs[parentId]
          if (!canParentTab(parent) || tabWorkspaces(state)(parent.tileId) !== attempt.creation.placement.workspaceId) {
            for (const observer of observers) {
              if (accountIsCurrent(observer.frame) && viewIsCurrent(observer.frame))
                observer.onParentInvalid?.(parentId)
            }
          }
        }
        catch {
          error = new Error(`${error.message} The current parent could not be checked.`)
        }
      }
      for (const observer of observers) {
        const givenError = observer.frame.view && error instanceof ChannelError && error.source === 'transport'
          ? new Error('The Worker could not confirm the launch. Submit again to check the original request.')
          : error
        observer.resolve(reportCreationError(observer, observer.frame, givenError))
      }
      changed()
    })
  }

  function observe(attempt: PreparedTabCreation, origin: TabCreationOrigin, frame: CreationFrame): Promise<boolean> {
    const tileId = attempt.creation.placement?.destination.case === 'tileId'
      ? attempt.creation.placement.destination.value
      : undefined
    if (attempt.operation.type === TabType.FILE && frame.view)
      attempt.fileViews.set(frame.view, frame.viewIdentity)
    if (origin.draftOrigin && attempt.completion)
      return attempt.completion
    const completion = new Promise<boolean>((resolve) => {
      attempt.observers.add({
        workspaceId: origin.workspaceId,
        onObserved: origin.onObserved,
        onError: origin.onError,
        onParentInvalid: origin.onParentInvalid,
        select: origin.select !== false,
        frame,
        resolve,
        destinationFocus: effectiveFocusedTile(origin.workspaceId),
        selectedDestinationTab: workspaceSelection(origin.workspaceId),
        selectedPlacementTab: tileId
          ? tileSelection(tileId)
          : undefined,
      })
      changed()
      sendAttempt(attempt)
    })
    if (origin.draftOrigin) {
      attempt.completion = completion
      void completion.then(() => {
        attempt.completion = undefined
      })
    }
    return completion
  }

  function unresolvedViewAttempt(type: TabType, retryKey: string, viewIdentity: unknown) {
    revision()
    if (viewIdentity === undefined || viewIdentity === null)
      return undefined
    for (const operation of operations.values()) {
      if (operation.retryKey === retryKey && operation.type === type && accountIsCurrent(operation.lifetime)
        && operation.stage.kind === 'tab_pending') {
        const { prepared } = operation.stage
        const viewed = type === TabType.FILE
          ? Array.from(prepared.fileViews.values()).includes(viewIdentity)
          : prepared.frame.viewIdentity === viewIdentity
        if (viewed)
          return prepared
      }
    }
    return undefined
  }

  function retryPayloadOpen(
    type: TabType,
    input: Pick<TabCreationOrigin, 'viewIdentity' | 'onError' | 'onObserved' | 'onParentInvalid'>,
  ): Promise<boolean> {
    const frame = captureFrame(input)
    const attempt = frame && unresolvedViewAttempt(type, 'payload-open', frame.viewIdentity)
    return attempt && frame
      ? observe(attempt, {
          ...input,
          workspaceId: attempt.creation.placement.workspaceId,
          workerId: attempt.operation.workerId,
          retryKey: 'payload-open',
        }, frame)
      : Promise.resolve(false)
  }

  function retryFileOpen(input: Pick<TabCreationOrigin, 'viewIdentity' | 'onError' | 'onObserved' | 'onParentInvalid'>): Promise<boolean> {
    return retryPayloadOpen(TabType.FILE, input)
  }

  function retryArtifactOpen(input: Pick<TabCreationOrigin, 'viewIdentity' | 'onError' | 'onObserved' | 'onParentInvalid'>): Promise<boolean> {
    return retryPayloadOpen(TabType.ARTIFACT, input)
  }

  function retryArtifactGroupOpen(input: Pick<TabCreationOrigin, 'viewIdentity' | 'onError' | 'onObserved' | 'onParentInvalid'>): Promise<boolean> {
    return retryPayloadOpen(TabType.ARTIFACT_GROUP, input)
  }

  function getOperation(input: {
    origin: TabCreationOrigin
    frame: CreationFrame
    type: TabType
    requestKey: string
    presentation?: TabPresentation | undefined
  }): CreationOperation {
    const { origin, frame, type, requestKey, presentation } = input
    if (!origin.workerId)
      throw new Error('Choose a Worker for the new tab.')
    const key = JSON.stringify([
      frame.account,
      origin.retryKey,
      origin.draftOrigin?.id,
      origin.workerId,
      origin.parentTabId ?? '',
      origin.afterTabId,
      type,
      origin.workspaceId,
      requestKey,
      presentation
        ? toJsonString(TabPresentationSchema, presentation)
        : '',
    ])
    const unresolved = frame.view && unresolvedViewAttempt(type, origin.retryKey, frame.viewIdentity)
    if (unresolved)
      return unresolved.operation
    const previous = operations.get(key)
    if (previous)
      return previous
    const controller = new AbortController()
    const operation: CreationOperation = {
      key,
      retryKey: origin.retryKey,
      lifetime: { account: frame.account, generation: frame.generation },
      type,
      workerId: origin.workerId,
      controller,
      stage: { kind: 'ready' },
    }
    operations.set(key, operation)
    return operation
  }

  function beginAttempt(input: AttemptPreparation): Promise<boolean> {
    const { operation, origin, frame } = input
    if (operation.stage.kind === 'tab_pending')
      return observe(operation.stage.prepared, origin, frame)
    if (operation.stage.kind === 'placing')
      return operation.stage.result

    let target: TabPlacement
    try {
      target = input.placement()
      if (origin.expectedLeafRev !== undefined)
        target.expectedLeafRev = origin.expectedLeafRev
      captureDependency(target)
    }
    catch (error) {
      retireOperation(operation)
      throw error
    }
    const proof = placementProofs.get(target)
    // Background launches need onPrepared before the launch call returns.
    if (!proof)
      return prepareAttempt(input, target)

    const result = proof.then((rev) => {
      if (!operationIsCurrent(operation) || !viewIsCurrent(frame) || (origin.draftOrigin && !origin.draftOrigin.isCurrent())) {
        retireOperation(operation)
        return false
      }
      target.expectedLeafRev = rev
      try {
        return prepareAttempt(input, target)
      }
      catch (error) {
        return reportCreationError(origin, frame, error)
      }
    }, (error: unknown) => {
      if (!operationIsCurrent(operation))
        return false
      retireOperation(operation)
      return reportCreationError(origin, frame, error)
    })
    operation.stage = { kind: 'placing', result, workspaceId: origin.workspaceId, draftId: origin.draftOrigin?.id }
    return result
  }

  function prepareAttempt({ operation, origin, frame, presentation, prepare }: AttemptPreparation, target: TabPlacement): Promise<boolean> {
    // Browser and Worker creation use the same tab ID format.
    // https://github.com/leapmux/leapmux/issues/663
    const tabId = generateId()
    try {
      const context: CreationContext = {
        draftOrigin: origin.draftOrigin,
        operation,
        frame,
        creation: {
          ...create(TabCreationSchema, {
            tabId,
            ...(presentation
              ? { presentation }
              : {}),
          }),
          placement: target,
        },
        signal: operation.controller.signal,
        sending: false,
        seenLive: false,
        expectedWorktreeBranch: undefined,
        publication: undefined,
        onCommitted: origin.onCommitted,
        observers: new Set(),
        fileViews: new Map(),
      }
      const send = prepare(context)
      const { beforeSend } = origin
      const attempt: PreparedTabCreation = Object.assign(context, {
        send: async () => {
          if (beforeSend)
            await beforeSend()
          if (!accountIsCurrent(frame) || context.signal.aborted)
            throw new Error('The account changed.')
          return send()
        },
      })
      operation.stage = { kind: 'tab_pending', prepared: attempt }
      origin.draftOrigin?.onPrepared(tabId, operation.type, operation.workerId, () => {
        if (!preparedIsCurrent(attempt) || attemptEnded(attempt))
          return Promise.resolve(false)
        return observe(attempt, origin, frame)
      })
      return observe(attempt, origin, frame)
    }
    catch (error) {
      if (accountIsCurrent(frame))
        options.metadata.remove(tabId)
      retireOperation(operation)
      throw error
    }
  }

  function applyAgentReply(attempt: CreationContext, info: AgentInfo, landed: TabWritesLanded, seedFromActive: boolean) {
    if (!preparedIsCurrent(attempt) || attemptEnded(attempt))
      return
    const current = options.metadata.get(attempt.creation.tabId)
    if (current?.hydrated)
      return
    const statusChanged = landed.status(info.id)
    const catalogChanged = landed.catalog(info.id)
    const fresh = {
      ...info,
      ...((statusChanged || landed.git(info.id))
        ? { gitStatus: undefined }
        : {}),
      ...(catalogChanged
        ? { optionGroups: current?.optionGroups ?? [] }
        : {}),
    }
    if (!landed.git(info.id) && !fresh.gitStatus && current?.gitToplevel === undefined)
      seedGit(attempt, info.workingDir, seedFromActive)
    const mapped = protoToAgentTabFields(options.repoGitStore, attempt.operation.workerId, fresh)
    const fields = statusChanged
      ? withoutLiveStatusFields(mapped)
      : mapped
    delete fields.workerId
    if (current?.title !== undefined)
      delete fields.title
    options.metadata.patch(info.id, {
      ...fields,
      ...resolveSettingsTabFields(options.view.getAgentTab(info.id), fresh.optionGroups, options.settingsPendingAxes(info.id)),
      hydrated: true,
    })
  }

  function seedGit(attempt: CreationContext, workingDir: string, enabled: boolean, shellStartDir?: string) {
    if (!enabled)
      return
    const seed = planOptimisticRepoGit(options.repoGitStore, attempt.frame.sourceTab, {
      workerId: attempt.operation.workerId,
      workingDir,
      ...(shellStartDir === undefined
        ? {}
        : { shellStartDir }),
    })
    options.metadata.patch(attempt.creation.tabId, seed.fields)
    seed.commit()
  }

  function agentAttempt(input: AgentTabCreation, frame: CreationFrame, request: OpenAgentRequest, operation: CreationOperation): Promise<boolean> {
    const expectedWorktreeBranch = newWorktreeBranch(request.launch?.gitSetup)
    const seedFromActive = input.seedGitFromActiveTab !== false && !expectedWorktreeBranch
    return beginAttempt({
      origin: input,
      frame,
      operation,
      placement: () => siblingPlacement(input, request.launch && launchDirectory(request.launch.workingDir, request.launch.gitSetup, request.launch.scratch)),
      prepare: (prepared) => {
        if (request.initialMessage || request.initialAttachments.length > 0)
          request.initialMessageId = generateId()
        prepared.expectedWorktreeBranch = expectedWorktreeBranch
        request.creation = prepared.creation
        const landed = watchTabWrites(options.metadata, [prepared.creation.tabId])
        const { launch } = request
        options.metadata.patch(prepared.creation.tabId, {
          ...(launch?.agentProvider
            ? { agentProvider: launch.agentProvider }
            : {}),
          ...(launch && !launch.gitSetup && launch.workingDir
            ? { workingDir: launch.workingDir }
            : {}),
          ...(request.title
            ? { title: request.title }
            : {}),
        })
        seedGit(prepared, launch?.workingDir ?? '', seedFromActive)
        return async () => {
          const response = await workerAgent.openAgent(prepared.operation.workerId, request, { signal: prepared.signal })
          const publication = validatePublication(prepared, response.publication)
          if (!response.agent || response.agent.id !== prepared.creation.tabId || response.agent.workerId !== prepared.operation.workerId)
            throw new Error('The Worker returned a different agent identity.')
          if (!response.agent.scratchId)
            prepared.primaryDirectory = response.agent.workingDir
          applyAgentReply(prepared, response.agent, landed, seedFromActive)
          return publication
        }
      },
    })
  }

  function openAgent(input: AgentTabCreation): Promise<boolean> {
    const frame = captureFrame(input)
    if (!frame)
      return Promise.resolve(false)
    try {
      const request = captureAgentRequest(input.request)
      const operation = getOperation({
        origin: input,
        frame,
        type: TabType.AGENT,
        requestKey: agentRequestKey(request),
      })
      return agentAttempt(input, frame, request, operation)
    }
    catch (error) {
      return Promise.resolve(reportCreationError(input, frame, error))
    }
  }

  function openTerminal(input: TerminalTabCreation): Promise<boolean> {
    const frame = captureFrame(input)
    if (!frame)
      return Promise.resolve(false)
    // On coarse-pointer devices, capture this user gesture synchronously so
    // the soft keyboard opens while the Worker RPC is in flight and transfers
    // cleanly into xterm once the new terminal mounts.
    const cancelSoftKeyboard = input.select !== false
      ? input.cancelKeyboardTransfer ?? primeSoftKeyboardForFocusTransfer()
      : undefined
    try {
      const request = clone(OpenTerminalRequestSchema, create(OpenTerminalRequestSchema, input.request))
      const expectedWorktreeBranch = newWorktreeBranch(request.gitSetup)
      const seedFromActive = input.seedGitFromActiveTab !== false && !expectedWorktreeBranch
      request.target = { case: undefined }
      const operation = getOperation({
        origin: input,
        frame,
        type: TabType.TERMINAL,
        requestKey: toJsonString(OpenTerminalRequestSchema, request),
      })
      const result = beginAttempt({
        operation,
        origin: input,
        frame,
        placement: () => siblingPlacement(input, launchDirectory(request.shellStartDir || request.workingDir, request.gitSetup, request.scratch)),
        prepare: (prepared) => {
          prepared.expectedWorktreeBranch = expectedWorktreeBranch
          request.target = { case: 'creation', value: prepared.creation }
          options.metadata.patch(prepared.creation.tabId, {
            ...(!request.gitSetup && request.workingDir
              ? { workingDir: request.workingDir }
              : {}),
            ...(!request.gitSetup && request.shellStartDir
              ? { shellStartDir: request.shellStartDir }
              : {}),
            ...(request.shell
              ? { shell: request.shell }
              : {}),
            ...(request.title
              ? { title: request.title }
              : {}),
          })
          seedGit(prepared, request.workingDir, seedFromActive, request.shellStartDir || undefined)
          return async () => {
            const response = await workerTerminal.openTerminal(prepared.operation.workerId, request, { signal: prepared.signal })
            const publication = validatePublication(prepared, response.publication)
            if (response.terminalId !== prepared.creation.tabId)
              throw new Error('The Worker returned a different terminal identity.')
            if (preparedIsCurrent(prepared) && !attemptEnded(prepared)) {
              options.metadata.patch(prepared.creation.tabId, {
                scratchId: response.scratchId,
                ...(options.metadata.get(prepared.creation.tabId)?.title === undefined
                  ? { title: response.title }
                  : {}),
              })
            }
            return publication
          }
        },
      })
      if (cancelSoftKeyboard) {
        void result.then((observed) => {
          if (!observed) {
            cancelSoftKeyboard()
            return
          }
          // TerminalContainer claims the bridge synchronously (or right after a
          // closing modal dialog). Release it on the next frame if activation
          // was skipped (for example, the user switched away or renamed a tab).
          requestFrame(() => cancelSoftKeyboard())
        })
      }
      return result
    }
    catch (error) {
      cancelSoftKeyboard?.()
      return Promise.resolve(reportCreationError(input, frame, error))
    }
  }

  function capturePayloadOpenOrigin(workspaceId: string): PayloadOpenOrigin | undefined {
    const frame = captureFrame({})
    if (!frame)
      return undefined
    const placement = capturePlacement({ workspaceId })
    captureDependency(placement)
    const isCurrent = () => accountIsCurrent(frame)
    return {
      workspaceId,
      registerPayload: input => isCurrent()
        ? registerPayloadAt({ ...input, workspaceId }, frame, placement)
        : Promise.resolve(false),
    }
  }

  function registerPayload(input: PayloadTabCreation): Promise<boolean> {
    const frame = captureFrame(input)
    return frame
      ? registerPayloadAt(input, frame)
      : Promise.resolve(false)
  }

  function registerPayloadAt(input: PayloadTabCreation, frame: CreationFrame, placement?: TabPlacement): Promise<boolean> {
    try {
      const request = clone(RegisterTabPayloadRequestSchema, create(RegisterTabPayloadRequestSchema, input.request))
      request.creation = undefined
      const payload = tabPayloadView(request.payload)
      if (!payload)
        throw new Error('The content of the tab is not valid.')
      const type = tabPayloadTypeForView(payload)
      const fileOpenSource = input.fileOpenSource
      const explicitFile = payload.kind === 'file'
        ? input.explicitFile
        : undefined
      const presentation = input.presentation
        ? create(TabPresentationSchema, input.presentation)
        : undefined
      const operation = getOperation({
        origin: input,
        frame,
        type,
        presentation,
        requestKey: explicitFile?.requestKey ?? toJsonString(RegisterTabPayloadRequestSchema, request),
      })
      // An outstanding attempt can already be visible in the layout. Wait for
      // its receipt before accepting an existing tab as the result.
      if (operation.stage.kind === 'ready' && explicitFile?.reuseExisting()) {
        retireOperation(operation)
        return Promise.resolve(true)
      }
      return beginAttempt({
        operation,
        origin: input,
        frame,
        presentation,
        placement: () => siblingPlacement(input, explicitFile?.checkoutRoot || payload.workingDir, placement, payload.kind !== 'file' && (payload.kind !== 'browser' || !payload.workingDir)),
        prepare: (prepared) => {
          request.creation = prepared.creation
          if (input.initialView)
            options.metadata.patch(prepared.creation.tabId, input.initialView)
          // Artifact requests carry the caller's source. The Worker's payload
          // supplies the saved tab's own source for reading the revision.
          if (payload.kind !== 'artifact' && payload.kind !== 'artifactGroup') {
            options.metadata.patchPayload(prepared.creation.tabId, {
              ...tabPayloadMetadata(payload),
              ...(payload.kind === 'file'
                ? { title: basename(payload.filePath) || payload.filePath }
                : {}),
              ...(fileOpenSource === undefined
                ? {}
                : { fileOpenSource }),
            })
            if ((payload.kind === 'file' || payload.kind === 'browser') && (!explicitFile || explicitFile.checkoutRoot === prepared.frame.sourceTab?.gitToplevel))
              seedGit(prepared, payload.workingDir, true)
            if (explicitFile)
              options.metadata.patch(prepared.creation.tabId, { checkoutRoot: explicitFile.checkoutRoot })
          }
          return async () => {
            const response = await workerPrivate.registerTabPayload(prepared.operation.workerId, request, { signal: prepared.signal })
            return validatePublication(prepared, response.publication)
          }
        },
      })
    }
    catch (error) {
      return Promise.resolve(reportCreationError(input, frame, error))
    }
  }

  function retireDraft(draftId: string): void {
    for (const operation of [
      ...operations.values(),
    ]) {
      if (operation.stage.kind === 'placing' && operation.stage.draftId === draftId)
        retireOperation(operation)
      if (operation.stage.kind !== 'tab_pending')
        continue
      const prepared = operation.stage.prepared
      if (!prepared.sending && prepared.draftOrigin?.id === draftId)
        retireOperation(operation)
    }
  }

  function retireWorkspace(workspaceId: string): void {
    for (const operation of [
      ...operations.values(),
    ]) {
      if (operation.stage.kind === 'placing' && operation.stage.workspaceId === workspaceId)
        retireOperation(operation)
      if (operation.stage.kind !== 'tab_pending')
        continue
      const prepared = operation.stage.prepared
      if (!prepared.sending && prepared.creation.placement.workspaceId === workspaceId)
        retireOperation(operation)
    }
  }

  return {
    capturePayloadOpenOrigin,
    openAgent,
    openTerminal,
    registerPayload,
    retireDraft,
    retireWorkspace,
    retryFileOpen,
    hasUnresolvedFileOpen: (identity: unknown) => Boolean(unresolvedViewAttempt(TabType.FILE, 'payload-open', identity)),
    retryArtifactOpen,
    hasUnresolvedArtifactOpen: (identity: unknown) => Boolean(unresolvedViewAttempt(TabType.ARTIFACT, 'payload-open', identity)),
    retryArtifactGroupOpen,
    hasUnresolvedArtifactGroupOpen: (identity: unknown) => Boolean(unresolvedViewAttempt(TabType.ARTIFACT_GROUP, 'payload-open', identity)),
  }
}

export type TabCreationCoordinator = ReturnType<typeof useTabCreation>
