import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ArchivedPreviewState } from './ArchivedPreviewDialog'
import type { PayloadOpenObserver } from './ChildTabDialogs'
import type { SearchPreviousAttemptTarget } from './createSearchController'
import type { OverviewSelection } from './OverviewOverlay'
import type { TabContext } from './tabContext'
import type { PayloadOpenOrigin, PayloadTabCreation, TabCreationCoordinator } from './useTabCreation'
import type { ArtifactGroupLeafSelection } from '~/components/artifacts/artifactGroupData'
import type { AutomationRef, AutomationView } from '~/components/automation/automationShell'
import type { MemoryTarget } from '~/components/memory/memoryShell'
import type { DiffViewPreference } from '~/context/PreferencesContext'
import type { ArtifactAddress, ArtifactGroupAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { TabPresentationSchema } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import type { FileNavigationRequest, FileNavigationTarget } from '~/lib/linkFragments'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { SearchSeed } from '~/stores/search.store'
import type { ArtifactGroupTab, ArtifactTab, ArtifactViewMode, FileOpenSource, FileTab, Tab, UsageViewMode } from '~/stores/tab.types'
import type { SideChatRef, TabMetadata, TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { create } from '@bufbuild/protobuf'
import { batch, onCleanup } from 'solid-js'
import { workerArtifact } from '~/api/workerRpc'
import { artifactGroupAddress } from '~/components/artifacts/artifactGroupData'
import { showWarnToast } from '~/components/common/Toast'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { readCheckoutRoots } from '~/lib/checkoutDiscovery'
import { getLayoutBridge } from '~/lib/layout'
import { cleanPath, detectFlavor, isAbsolute } from '~/lib/paths'
import { artifactGroupTabPayload, artifactLibraryTabPayload, artifactTabPayload, automationTabPayload, fileTabPayload, imageTabPayload, previousAttemptTabPayload, sideChatsTabPayload, usageTabPayload, utilityTabPayload } from '~/lib/tabPayload'
import { isUtilityTabType } from '~/stores/tab.types'
import { emitSetTabPresentation } from '~/stores/tabOps'
import { encodeArtifactViewMode, encodeFileDiffBase, encodeFileViewMode, initialFileModes, showsSameFileContent } from '~/stores/tabPresentation'
import { readFileCheckoutRoot } from './fileTabCheckout'
import { focusTile } from './tileLifecycle'
import { isDefinitiveTabCreationError } from './useTabCreation'

interface UsePayloadTabOpenDeps {
  creation: TabCreationCoordinator
  view: TabView
  metadata: TabMetadataStore
  selection: TabSelectionStore
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore?: ReturnType<typeof createFloatingWindowStore> | undefined
  getCurrentTabContext: () => TabContext
  getActiveWorkspaceId: () => string | undefined
  /** The preferred layout of a diff, which a new file tab starts with. */
  diffView: () => DiffViewPreference
  /** The base branch that the user chose for the checkout of a folder, or `''` for the default base. */
  reviewBaseRef?: ((folder: { workerId: string, workingDir: string }) => string) | undefined
  isWorkspaceArchived?: ((workspaceId: string) => boolean) | undefined
  workerOnlineState?: ((workerId: string) => boolean | undefined) | undefined
  onlineWorkerIds?: (() => ReadonlySet<string>) | undefined
  onArchivedPreview?: ((preview: ArchivedPreviewState) => void) | undefined
  onFocusExistingTab?: (() => void) | undefined
  /** Called when a file open or jump carries a semantic target (`lineRange` / `fragment`). When `runReveal` is provided, the callback executes it inside its arrival scope. */
  onFileNavigationTarget?: ((tab: FileTab, target: FileNavigationRequest, runReveal?: () => void) => void) | undefined
}

export function tabArtifactAddress(artifactId: string, revisionId: string, tabId: string) {
  return create(ArtifactAddressSchema, {
    ref: { artifactId, revisionId },
    source: {
      reference: { case: 'tabId', value: tabId },
    },
  })
}

export function patchCommittedArtifactMetadata(
  metadata: Pick<TabMetadataStore, 'get' | 'patch'>,
  tabId: string,
  artifactId: string,
  revisionId: string,
  extraPatch?: Partial<TabMetadata>,
): void {
  if (!metadata.get(tabId)?.artifactAddress) {
    metadata.patch(tabId, {
      ...extraPatch,
      hydrated: true,
      artifactAddress: tabArtifactAddress(artifactId, revisionId, tabId),
    })
    return
  }
  if (extraPatch && Object.keys(extraPatch).length > 0)
    metadata.patch(tabId, extraPatch)
}

/** Give a new group tab the address that reads through its own pin, unless the Worker already sent it. */
export function patchCommittedArtifactGroupMetadata(
  metadata: Pick<TabMetadataStore, 'get' | 'patch'>,
  tabId: string,
  groupId: string,
): void {
  if (!metadata.get(tabId)?.artifactGroupAddress) {
    metadata.patch(tabId, {
      hydrated: true,
      artifactGroupAddress: artifactGroupAddress(groupId, { case: 'tabId', value: tabId }),
    })
  }
}

export function normalizedFilePath(path: string): string {
  const flavor = detectFlavor(path)
  const cleaned = cleanPath(path, flavor)
  return flavor === 'win32'
    ? cleaned.toLowerCase()
    : cleaned
}

export function usePayloadTabOpen(deps: UsePayloadTabOpenDeps) {
  const {
    creation,
    view,
    metadata,
    selection,
    layoutStore,
    floatingWindowStore,
    getCurrentTabContext,
    getActiveWorkspaceId,
    diffView,
    reviewBaseRef,
    isWorkspaceArchived,
    onArchivedPreview,
    onFocusExistingTab,
    onFileNavigationTarget,
  } = deps

  type FileModes = ReturnType<typeof initialFileModes>

  interface PendingPayloadAttempt {
    committedTabId?: string | undefined
    committedIsCurrent?: (() => boolean) | undefined
    initialViewMode?: FileTab['fileViewMode'] | undefined
    pendingPresentation?: FileModes | undefined
  }

  interface QueuedRevisionSwitch {
    address: ArtifactAddress
    mode?: ArtifactViewMode | undefined
    activate?: boolean | undefined
    observer?: PayloadOpenObserver | undefined
    viewIdentity?: unknown
    resolve: (ok: boolean) => void
  }

  interface PendingRevisionSwitch {
    queued?: QueuedRevisionSwitch | undefined
  }

  interface PendingArtifactCreate {
    workspaceId: string
    workerId: string
    parentTabId: string
    artifactId: string
    revisionId: string
    completion: Promise<boolean>
    queued?: {
      address: ArtifactAddress
      mode?: ArtifactViewMode | undefined
      observer?: PayloadOpenObserver | undefined
      viewIdentity?: unknown
      resolve: (ok: boolean) => void
    } | undefined
  }

  let fileNavNonce = 0
  let usageModeNonce = 0
  let sideChatNonce = 0
  let groupLeafNonce = 0
  const pendingRevisionSwitches = new Map<string, PendingRevisionSwitch>()
  const pendingArtifactCreates = new Set<PendingArtifactCreate>()
  const payloadOpenPatches = new Map<string, Partial<TabMetadata>>()
  let fileReads = new AbortController()
  onCleanup(() => fileReads.abort())
  onCleanup(onStorageAccountChange(() => {
    fileReads.abort()
    fileReads = new AbortController()
    payloadOpenPatches.clear()
  }))
  const pendingPayloadOpens = new Map<string, {
    attempt: PendingPayloadAttempt
    observers: PayloadOpenObserver[]
    completion: Promise<boolean>
  }>()

  const tryOpenArchivedPreview = (
    workspaceId: string,
    preview: ArchivedPreviewState,
    observer?: PayloadOpenObserver,
  ): boolean => {
    if (!workspaceId || !isWorkspaceArchived?.(workspaceId) || !onArchivedPreview)
      return false
    onArchivedPreview(preview)
    observer?.onObserved?.()
    return true
  }

  const resolveFileModes = (
    currentViewMode: FileTab['fileViewMode'] | undefined,
    nextTarget: FileNavigationTarget | undefined,
    modes: FileModes | undefined,
    force: boolean,
  ): FileModes | undefined => {
    if (force && modes)
      return modes
    if (nextTarget !== undefined && currentViewMode && currentViewMode !== 'working')
      return { fileViewMode: 'working' }
    return nextTarget === undefined ? modes : undefined
  }

  const flushPendingPresentation = (attempt: PendingPayloadAttempt, tabId: string, archived: boolean): void => {
    const next = attempt.pendingPresentation
    if (!next || archived)
      return
    attempt.pendingPresentation = undefined
    attempt.initialViewMode = next.fileViewMode
    emitSetTabPresentation(TabType.FILE, tabId, next)
  }

  const fileTargetMetadataPatch = (
    target: FileNavigationTarget,
    currentViewMode?: FileTab['fileViewMode'],
    archived = false,
    forceModes?: FileModes,
  ): Partial<TabMetadata> => {
    const nextModes = archived
      ? resolveFileModes(currentViewMode, target, forceModes, forceModes !== undefined)
      : undefined
    return {
      fileTarget: target,
      ...nextModes,
    }
  }

  const applyPayloadPatch = (tabId: string, patch: Partial<TabMetadata> | undefined) => {
    if (patch && Object.keys(patch).length > 0)
      metadata.patch(tabId, patch)
  }

  const groupLeafTargetPatch = (selection: ArtifactGroupLeafSelection | undefined): Partial<TabMetadata> => ({
    artifactGroupLeafTarget: selection
      ? { selection, nonce: ++groupLeafNonce }
      : null,
  })

  // Repeated pending clicks share one attempt. Unknown results remain retryable
  // in the AppShell coordinator with the original request and placement, while
  // `payloadOpenPatches` keeps the newest client-local metadata across retries and
  // post-`onCommitted` / pre-`completion` duplicates without mutating
  // `PreparedTabCreation`. A brand-new open when nothing is pending replaces any
  // retained entry so a stale target never leaks into a later targetless open.
  const persistPayloadTab = (open: {
    key: string
    workerId: string
    /** A workspace-wide view can choose a different host while the request is pending. */
    workspaceWide?: boolean
    initialView?: PayloadTabCreation['initialView']
    draftOrigin?: PayloadTabCreation['draftOrigin']
    checkoutPinId?: string | undefined
    parentTabId?: string | undefined
    workspaceId?: string | undefined
    payload: ReturnType<typeof fileTabPayload>
    label: string
    metadataPatch?: Partial<TabMetadata> | undefined
    initialViewMode?: FileTab['fileViewMode'] | undefined
    forceModes?: ReturnType<typeof initialFileModes> | undefined
    fileOpenSource?: FileOpenSource
    explicitFile?: PayloadTabCreation['explicitFile']
    observer?: PayloadOpenObserver | undefined
    presentation?: MessageInitShape<typeof TabPresentationSchema>
    origin?: { workspaceId: string, tileId: string, expectedLeafRev?: bigint | undefined } | PayloadOpenOrigin | undefined
  }) => {
    const workspaceId = open.origin?.workspaceId ?? open.workspaceId ?? getActiveWorkspaceId() ?? ''
    const tileId = open.origin && 'tileId' in open.origin
      ? open.origin.tileId
      : undefined
    if (open.explicitFile) {
      const expectedLeafRev = open.origin && 'expectedLeafRev' in open.origin ? open.origin.expectedLeafRev : undefined
      return creation.registerPayload({
        ...(expectedLeafRev !== undefined && { expectedLeafRev }),
        workspaceId,
        workerId: open.workerId,
        retryKey: 'payload-open',
        request: { payload: open.payload },
        ...(tileId
          ? { tileId }
          : {}),
        ...(open.fileOpenSource === undefined
          ? {}
          : { fileOpenSource: open.fileOpenSource }),
        ...(open.presentation === undefined
          ? {}
          : { presentation: open.presentation }),
        explicitFile: open.explicitFile,
        onError: error => showWarnToast(open.label, error),
        onCommitted: (publication, isCurrent) => {
          if (isCurrent() && publication.tab?.tabId)
            applyPayloadPatch(publication.tab.tabId, open.metadataPatch)
        },
        ...open.observer,
        onObserved: (tab) => {
          if (tab?.type === TabType.FILE && open.metadataPatch?.fileTarget)
            onFileNavigationTarget?.(tab, open.metadataPatch.fileTarget)
          open.observer?.onObserved?.(tab)
        },
        parentTabId: open.parentTabId,
      })
    }

    const key = JSON.stringify([
      workspaceId,
      open.workspaceWide ? '' : open.workerId,
      open.parentTabId,
      open.payload.kind?.case,
      open.key,
      open.draftOrigin?.id,
    ])
    const pending = pendingPayloadOpens.get(key)
    if (pending) {
      if (open.observer)
        pending.observers.push(open.observer)
      const archived = Boolean(workspaceId && isWorkspaceArchived?.(workspaceId))
      const hasMetadataPatch = Boolean(open.metadataPatch && Object.keys(open.metadataPatch).length > 0)
      if (hasMetadataPatch || open.forceModes) {
        const merged: Partial<TabMetadata> = {
          ...payloadOpenPatches.get(key),
          ...(hasMetadataPatch ? open.metadataPatch : {}),
        }
        const currentMode = pending.attempt.pendingPresentation?.fileViewMode ?? pending.attempt.initialViewMode
        const nextPresentation = open.forceModes
          ?? (open.metadataPatch?.fileTarget !== undefined && currentMode && currentMode !== 'working'
            ? { fileViewMode: 'working' as const }
            : undefined)
        if (nextPresentation) {
          pending.attempt.pendingPresentation = archived && !open.forceModes
            ? undefined
            : nextPresentation
          if (archived) {
            merged.fileViewMode = nextPresentation.fileViewMode
            if (nextPresentation.fileDiffBase !== undefined)
              merged.fileDiffBase = nextPresentation.fileDiffBase
          }
        }
        if (Object.keys(merged).length > 0)
          payloadOpenPatches.set(key, merged)
        if (pending.attempt.committedTabId && pending.attempt.committedIsCurrent?.()) {
          flushPendingPresentation(pending.attempt, pending.attempt.committedTabId, archived)
          applyPayloadPatch(pending.attempt.committedTabId, merged)
        }
      }
      return pending.completion
    }

    if (open.metadataPatch && Object.keys(open.metadataPatch).length > 0)
      payloadOpenPatches.set(key, { ...open.metadataPatch })
    else
      payloadOpenPatches.delete(key)

    const attempt: PendingPayloadAttempt = { initialViewMode: open.initialViewMode }
    const observers: PayloadOpenObserver[] = open.observer
      ? [open.observer]
      : []
    const request: Omit<PayloadTabCreation, 'workspaceId'> = {
      workerId: open.workerId,
      retryKey: 'payload-open',
      initialView: open.initialView,
      draftOrigin: open.draftOrigin,
      request: { payload: open.payload, checkoutPinId: open.checkoutPinId ?? '' },
      ...(tileId
        ? { tileId }
        : {}),
      ...(open.fileOpenSource === undefined
        ? {}
        : { fileOpenSource: open.fileOpenSource }),
      ...(open.presentation === undefined
        ? {}
        : { presentation: open.presentation }),
      ...(open.observer?.viewIdentity
        ? { viewIdentity: open.observer.viewIdentity }
        : {}),
      parentTabId: open.parentTabId,
      onObserved: (tab) => {
        const fileTarget = payloadOpenPatches.get(key)?.fileTarget ?? open.metadataPatch?.fileTarget
        if (tab?.type === TabType.FILE && fileTarget)
          onFileNavigationTarget?.(tab, fileTarget)
        for (const observer of observers)
          observer.onObserved?.(tab)
      },
      onParentInvalid: (parentTabId) => {
        for (const observer of observers)
          observer.onParentInvalid?.(parentTabId)
      },
      onError: (error) => {
        if (isDefinitiveTabCreationError(error))
          payloadOpenPatches.delete(key)
        let handled = false
        for (const observer of observers) {
          if (observer.onError) {
            handled = true
            observer.onError(error)
          }
        }
        if (!handled)
          showWarnToast(open.label, error)
      },
      onCommitted: (publication, isCurrent) => {
        if (isCurrent() && publication.tab?.tabId) {
          // A retry reuses the callbacks of the first attempt, while later clicks read
          // the attempt that is pending now.
          const live = pendingPayloadOpens.get(key)?.attempt ?? attempt
          live.committedTabId = publication.tab.tabId
          live.committedIsCurrent = isCurrent
          const archived = Boolean(workspaceId && isWorkspaceArchived?.(workspaceId))
          flushPendingPresentation(live, publication.tab.tabId, archived)
          const patch = payloadOpenPatches.get(key)
          if (open.payload.kind?.case === 'artifact') {
            const ref = open.payload.kind.value.ref
            if (ref?.artifactId && ref.revisionId) {
              patchCommittedArtifactMetadata(metadata, publication.tab.tabId, ref.artifactId, ref.revisionId, patch)
              return
            }
          }
          if (open.payload.kind?.case === 'artifactGroup') {
            const groupId = open.payload.kind.value.ref?.groupId
            if (groupId)
              patchCommittedArtifactGroupMetadata(metadata, publication.tab.tabId, groupId)
          }
          applyPayloadPatch(publication.tab.tabId, patch)
        }
      },
    }
    const entry = {
      attempt,
      observers,
      completion: (open.origin && 'registerPayload' in open.origin
        ? open.origin.registerPayload(request)
        : creation.registerPayload({ ...request, workspaceId }))
        .then((ok) => {
          if (ok)
            payloadOpenPatches.delete(key)
          return ok
        })
        .finally(() => {
          if (pendingPayloadOpens.get(key) === entry)
            pendingPayloadOpens.delete(key)
        }),
    }
    pendingPayloadOpens.set(key, entry)
    return entry.completion
  }

  const isObserverCurrent = (observer: PayloadOpenObserver | undefined, capturedIdentity: unknown): boolean =>
    !observer?.viewIdentity || observer.viewIdentity() === capturedIdentity

  const matchesArtifactFamily = (
    tab: Tab,
    artifactId: string,
    workerId: string,
    parentTabId?: string,
  ): tab is ArtifactTab =>
    tab.type === TabType.ARTIFACT
    && tab.workerId === workerId
    && tab.artifactAddress?.ref?.artifactId === artifactId
    && (parentTabId === undefined || (tab.parentTabId ?? '') === parentTabId)

  const findArtifactTab = (
    artifactId: string,
    workerId: string,
    workspaceId: string,
    parentTabId?: string,
    preferredRevisionId?: string,
  ): ArtifactTab | undefined => {
    if (!artifactId || !workerId || !workspaceId)
      return undefined
    const candidates = view.forWorkspace(workspaceId).filter((tab): tab is ArtifactTab =>
      matchesArtifactFamily(tab, artifactId, workerId, parentTabId))
    if (candidates.length <= 1)
      return candidates[0]
    if (preferredRevisionId) {
      const exact = candidates.find(tab => tab.artifactAddress?.ref?.revisionId === preferredRevisionId)
      if (exact)
        return exact
    }
    const activeId = selection.activeTabForWorkspace(workspaceId)?.id
    return candidates.find(tab => tab.id === activeId)
      ?? candidates.find(tab => !tab.parentTabId)
      ?? candidates[0]
  }

  const focusExistingTab = (tab: Tab, patch?: Partial<TabMetadata>) => {
    batch(() => {
      if (patch && Object.keys(patch).length > 0)
        metadata.patch(tab.id, patch)
      selection.setActive(tab)
      if (tab.tileId)
        focusTile(layoutStore, floatingWindowStore, tab.tileId, tab.workspaceId)
    })
    onFocusExistingTab?.()
  }

  const runRevisionSwitchQueue = async (tabId: string, initial: QueuedRevisionSwitch) => {
    const entry: PendingRevisionSwitch = {}
    pendingRevisionSwitches.set(tabId, entry)
    let current: QueuedRevisionSwitch | undefined = initial
    try {
      while (current) {
        const req = current
        current = undefined
        const liveTab = view.getArtifactTab(tabId)
        const artifactId = req.address.ref?.artifactId
        const revisionId = req.address.ref?.revisionId
        if (!liveTab?.workerId || !artifactId || !revisionId || liveTab.artifactAddress?.ref?.artifactId !== artifactId) {
          req.resolve(false)
          current = entry.queued
          entry.queued = undefined
          continue
        }
        const canonicalAddress = tabArtifactAddress(artifactId, revisionId, tabId)
        try {
          const response = await workerArtifact.updateArtifactTabRevision(liveTab.workerId, {
            tabId,
            address: req.address,
          })
          if (entry.queued) {
            req.resolve(false)
            current = entry.queued
            entry.queued = undefined
            continue
          }
          const latestTab = view.getArtifactTab(tabId)
          if (!latestTab) {
            req.resolve(false)
            break
          }
          const archived = Boolean(latestTab.workspaceId && isWorkspaceArchived?.(latestTab.workspaceId))
          if (req.mode !== undefined && !archived)
            emitSetTabPresentation(TabType.ARTIFACT, tabId, { artifactViewMode: req.mode })
          const patch: Partial<TabMetadata> = {
            hydrated: true,
            artifactAddress: response.address ?? canonicalAddress,
            ...(archived && req.mode !== undefined
              ? { artifactViewMode: req.mode }
              : {}),
          }
          if (req.activate)
            focusExistingTab(latestTab, patch)
          else
            metadata.patch(tabId, patch)
          if (isObserverCurrent(req.observer, req.viewIdentity))
            req.observer?.onObserved?.(view.getArtifactTab(tabId))
          req.resolve(true)
        }
        catch (error) {
          if (entry.queued) {
            req.resolve(false)
            current = entry.queued
            entry.queued = undefined
            continue
          }
          if (isObserverCurrent(req.observer, req.viewIdentity)) {
            if (req.observer?.onError)
              req.observer.onError(error)
            else
              showWarnToast('Cannot switch the version of the artifact', error)
          }
          req.resolve(false)
        }
      }
    }
    finally {
      if (pendingRevisionSwitches.get(tabId) === entry)
        pendingRevisionSwitches.delete(tabId)
    }
  }

  const switchArtifactTabRevision = (
    tab: ArtifactTab,
    address: ArtifactAddress,
    opts?: { mode?: ArtifactViewMode | undefined, activate?: boolean | undefined, observer?: PayloadOpenObserver | undefined },
  ): Promise<boolean> => {
    const artifactId = address.ref?.artifactId
    const revisionId = address.ref?.revisionId
    const currentArtifactId = tab.artifactAddress?.ref?.artifactId
    if (!tab.workerId || !artifactId || !revisionId || !currentArtifactId || currentArtifactId !== artifactId)
      return Promise.resolve(false)
    const viewIdentity = opts?.observer?.viewIdentity?.()
    const inFlight = pendingRevisionSwitches.get(tab.id)
    if (inFlight) {
      return new Promise<boolean>((resolve) => {
        inFlight.queued?.resolve(false)
        inFlight.queued = {
          address,
          mode: opts?.mode,
          activate: opts?.activate,
          observer: opts?.observer,
          viewIdentity,
          resolve,
        }
      })
    }
    const archived = Boolean(tab.workspaceId && isWorkspaceArchived?.(tab.workspaceId))
    const modePatch: Partial<TabMetadata> | undefined = archived && opts?.mode !== undefined
      ? { artifactViewMode: opts.mode }
      : undefined
    if (tab.artifactAddress?.ref?.revisionId === revisionId) {
      if (opts?.mode !== undefined && !archived)
        emitSetTabPresentation(TabType.ARTIFACT, tab.id, { artifactViewMode: opts.mode })
      if (opts?.activate)
        focusExistingTab(tab, modePatch)
      else if (modePatch)
        metadata.patch(tab.id, modePatch)
      if (isObserverCurrent(opts?.observer, viewIdentity))
        opts?.observer?.onObserved?.(view.getArtifactTab(tab.id))
      return Promise.resolve(true)
    }
    const canonicalAddress = tabArtifactAddress(artifactId, revisionId, tab.id)
    if (archived) {
      const patch: Partial<TabMetadata> = {
        hydrated: true,
        artifactAddress: canonicalAddress,
        ...modePatch,
      }
      if (opts?.activate)
        focusExistingTab(tab, patch)
      else
        metadata.patch(tab.id, patch)
      if (isObserverCurrent(opts?.observer, viewIdentity))
        opts?.observer?.onObserved?.(view.getArtifactTab(tab.id))
      return Promise.resolve(true)
    }
    return new Promise<boolean>((resolve) => {
      void runRevisionSwitchQueue(tab.id, {
        address,
        mode: opts?.mode,
        activate: opts?.activate,
        observer: opts?.observer,
        viewIdentity,
        resolve,
      })
    })
  }

  const findPendingArtifactCreate = (
    workspaceId: string,
    workerId: string,
    artifactId: string,
    parentTabId?: string,
  ): PendingArtifactCreate | undefined => {
    for (const entry of pendingArtifactCreates) {
      if (entry.workspaceId === workspaceId
        && entry.workerId === workerId
        && entry.artifactId === artifactId
        && (parentTabId === undefined || entry.parentTabId === parentTabId)) {
        return entry
      }
    }
    return undefined
  }

  const handleArtifactOpen = (
    address: ArtifactAddress,
    at: {
      workerId: string
      tileId?: string | undefined
      workspaceId: string
      parentTabId?: string | undefined
      title?: string | undefined
      targetTabId?: string | undefined
      activate?: boolean | undefined
    },
    mode?: ArtifactViewMode,
    observer?: PayloadOpenObserver,
  ): Promise<boolean> => {
    const artifactId = address.ref?.artifactId
    const revisionId = address.ref?.revisionId
    if (!artifactId || !revisionId || !at.workerId || !at.workspaceId)
      return Promise.resolve(false)
    if (at.targetTabId) {
      const target = view.getArtifactTab(at.targetTabId)
      if (target && target.workerId === at.workerId && target.artifactAddress?.ref?.artifactId === artifactId)
        return switchArtifactTabRevision(target, address, { mode, activate: at.activate ?? false, observer })
    }
    const existing = findArtifactTab(artifactId, at.workerId, at.workspaceId, at.parentTabId, revisionId)
    if (existing !== undefined)
      return switchArtifactTabRevision(existing, address, { mode, activate: true, observer })
    if (tryOpenArchivedPreview(at.workspaceId, {
      kind: 'artifact',
      workerId: at.workerId,
      workspaceId: at.workspaceId,
      address,
      mode,
      title: at.title,
    }, observer)) {
      return Promise.resolve(true)
    }
    if (!at.tileId)
      return Promise.resolve(false)

    const pendingCreate = findPendingArtifactCreate(at.workspaceId, at.workerId, artifactId, at.parentTabId)
    if (pendingCreate && pendingCreate.revisionId !== revisionId) {
      const viewIdentity = observer?.viewIdentity?.()
      return new Promise<boolean>((resolve) => {
        pendingCreate.queued?.resolve(false)
        pendingCreate.queued = {
          address,
          mode,
          observer,
          viewIdentity,
          resolve,
        }
      })
    }

    const completion = persistPayloadTab({
      key: revisionId,
      workerId: at.workerId,
      parentTabId: at.parentTabId,
      payload: artifactTabPayload(address),
      label: 'Cannot open the artifact',
      ...(mode === undefined
        ? {}
        : {
            presentation: {
              artifactViewMode: encodeArtifactViewMode(mode),
            },
          }),
      observer,
      origin: { workspaceId: at.workspaceId, tileId: at.tileId },
    })
    if (!pendingCreate) {
      const tracked: PendingArtifactCreate = {
        workspaceId: at.workspaceId,
        workerId: at.workerId,
        parentTabId: at.parentTabId ?? '',
        artifactId,
        revisionId,
        completion,
      }
      pendingArtifactCreates.add(tracked)
      void completion.then(() => {
        pendingArtifactCreates.delete(tracked)
        const queued = tracked.queued
        if (!queued)
          return
        if (!isObserverCurrent(queued.observer, queued.viewIdentity)) {
          queued.resolve(false)
          return
        }
        const created = findArtifactTab(artifactId, at.workerId, at.workspaceId, at.parentTabId)
        const next = created
          ? switchArtifactTabRevision(created, queued.address, { mode: queued.mode, activate: true, observer: queued.observer })
          : handleArtifactOpen(queued.address, at, queued.mode, queued.observer)
        void next.then(queued.resolve, () => queued.resolve(false))
      }, () => {
        pendingArtifactCreates.delete(tracked)
        const queued = tracked.queued
        if (!queued)
          return
        if (!isObserverCurrent(queued.observer, queued.viewIdentity)) {
          queued.resolve(false)
          return
        }
        void handleArtifactOpen(queued.address, at, queued.mode, queued.observer)
          .then(queued.resolve, () => queued.resolve(false))
      })
    }
    return completion
  }

  const findArtifactGroupTab = (
    groupId: string,
    workerId: string,
    workspaceId: string,
    parentTabId?: string,
  ): ArtifactGroupTab | undefined => {
    if (!groupId || !workerId || !workspaceId)
      return undefined
    const candidates = view.forWorkspace(workspaceId).filter((tab): tab is ArtifactGroupTab =>
      tab.type === TabType.ARTIFACT_GROUP
      && tab.workerId === workerId
      && tab.artifactGroupAddress?.ref?.groupId === groupId
      && (parentTabId === undefined || (tab.parentTabId ?? '') === parentTabId))
    const activeId = selection.activeTabForWorkspace(workspaceId)?.id
    return candidates.find(tab => tab.id === activeId)
      ?? candidates.find(tab => !tab.parentTabId)
      ?? candidates[0]
  }

  /**
   * Open a group in a tab, or focus the tab that shows it already. With
   * `initialSelection`, the tab shows that artifact instead of the overview.
   */
  const handleArtifactGroupOpen = (
    address: ArtifactGroupAddress,
    at: {
      workerId: string
      tileId?: string | undefined
      workspaceId: string
      parentTabId?: string | undefined
      title?: string | undefined
    },
    initialSelection?: ArtifactGroupLeafSelection,
    observer?: PayloadOpenObserver,
  ): Promise<boolean> => {
    const groupId = address.ref?.groupId
    if (!groupId || !at.workerId || !at.workspaceId)
      return Promise.resolve(false)
    const existing = findArtifactGroupTab(groupId, at.workerId, at.workspaceId, at.parentTabId)
    if (existing) {
      focusExistingTab(existing, groupLeafTargetPatch(initialSelection))
      observer?.onObserved?.(existing)
      return Promise.resolve(true)
    }
    if (tryOpenArchivedPreview(at.workspaceId, {
      kind: 'artifactGroup',
      workerId: at.workerId,
      workspaceId: at.workspaceId,
      address,
      title: at.title,
      initialSelection,
    }, observer)) {
      return Promise.resolve(true)
    }
    if (!at.tileId)
      return Promise.resolve(false)
    return persistPayloadTab({
      key: groupId,
      workerId: at.workerId,
      parentTabId: at.parentTabId,
      payload: artifactGroupTabPayload(address),
      label: 'Cannot open the artifact group',
      metadataPatch: groupLeafTargetPatch(initialSelection),
      observer,
      origin: { workspaceId: at.workspaceId, tileId: at.tileId },
    })
  }

  /** Focuses the one tab of a type in a workspace, or opens it. Resolves to false for an archived workspace, and without a host. */
  const openWorkspaceTab = (workspaceId: string, tab: {
    type: TabType
    key: string
    payload: ReturnType<typeof fileTabPayload>
    label: string
    /** The Worker that stores a new tab. Undefined when no Worker can. */
    hostWorkerId: () => string | undefined
    tileId: string
    metadataPatch?: Partial<TabMetadata> | undefined
  }): Promise<boolean> => {
    const existing = view.forWorkspace(workspaceId).find(t => t.type === tab.type)
    if (existing) {
      focusExistingTab(existing, tab.metadataPatch)
      return Promise.resolve(true)
    }
    if (workspaceId && isWorkspaceArchived?.(workspaceId))
      return Promise.resolve(false)
    const workerId = tab.hostWorkerId()
    if (!workerId)
      return Promise.resolve(false)
    return persistPayloadTab({
      key: tab.key,
      workerId,
      workspaceId: workspaceId || undefined,
      payload: tab.payload,
      label: tab.label,
      workspaceWide: true,
      initialView: isUtilityTabType(tab.type) ? tab.metadataPatch : undefined,
      metadataPatch: tab.metadataPatch,
      ...(workspaceId && tab.tileId ? { origin: { workspaceId, tileId: tab.tileId } } : {}),
    })
  }

  const handleOpenArtifactsLibrary = (
    workerId: string,
    at?: { workspaceId?: string | undefined, tileId?: string | undefined },
    workingDir = '',
  ): Promise<boolean> => {
    if (!workerId)
      return Promise.resolve(false)
    // The library fans out across all online Workers in the workspace, so one tab is enough.
    return openWorkspaceTab(at?.workspaceId ?? getActiveWorkspaceId() ?? '', {
      type: TabType.ARTIFACTS,
      key: 'artifacts-library',
      payload: artifactLibraryTabPayload(workingDir),
      label: 'Cannot open the Artifacts Library',
      hostWorkerId: () => workerId,
      tileId: at?.tileId ?? layoutStore.focusedTileId() ?? '',
    })
  }

  const selectHostWorker = (workspaceId: string): string | undefined => {
    const onlineIds = deps.onlineWorkerIds?.()
    const isWorkerOnline = (workerId: string | undefined): workerId is string => {
      if (!workerId)
        return false
      if (onlineIds !== undefined)
        return onlineIds.has(workerId)
      if (deps.workerOnlineState)
        return deps.workerOnlineState(workerId) === true
      return false
    }

    const activeTabWorkerId = workspaceId === getActiveWorkspaceId()
      ? (getCurrentTabContext().workerId || selection.activeTabForWorkspace(workspaceId)?.workerId)
      : selection.activeTabForWorkspace(workspaceId)?.workerId
    if (isWorkerOnline(activeTabWorkerId))
      return activeTabWorkerId

    const workspaceWorkerId = view.forWorkspace(workspaceId).find(
      tab => isWorkerOnline(tab.workerId),
    )?.workerId
    if (workspaceWorkerId)
      return workspaceWorkerId

    if (onlineIds !== undefined) {
      const accountWorkers = [...onlineIds].filter(Boolean).sort()
      return accountWorkers[0]
    }

    const fallbackWorkers = [
      ...new Set(
        view.all()
          .map(tab => tab.workerId)
          .filter(isWorkerOnline),
      ),
    ].sort()
    return fallbackWorkers[0]
  }

  const handleOpenUsageTab = (
    targetWorkspaceId?: string,
    initialMode?: UsageViewMode,
  ): Promise<boolean> => {
    const workspaceId = targetWorkspaceId ?? getActiveWorkspaceId() ?? ''
    if (!workspaceId)
      return Promise.resolve(false)
    // An existing tab needs no online host, because Usage aggregates across all online Workers plus offline caches.
    return openWorkspaceTab(workspaceId, {
      type: TabType.USAGE,
      key: 'usage',
      payload: usageTabPayload(),
      label: 'Cannot open Usage',
      hostWorkerId: () => selectHostWorker(workspaceId),
      tileId: workspaceId === getActiveWorkspaceId()
        ? (layoutStore.focusedTileId() ?? '')
        : (layoutStore.focusedLeafIdFor(workspaceId) ?? layoutStore.firstLeafIdFor(workspaceId) ?? ''),
      metadataPatch: initialMode === undefined
        ? undefined
        : { usageModeTarget: { mode: initialMode, nonce: ++usageModeNonce } },
    })
  }

  /** Focuses the Side Chats tab of the active workspace, or opens one. `target` selects one chat in it. */
  const handleOpenSideChatsTab = (target?: SideChatRef): Promise<boolean> => {
    const workspaceId = getActiveWorkspaceId() ?? ''
    if (!workspaceId)
      return Promise.resolve(false)
    return openWorkspaceTab(workspaceId, {
      type: TabType.SIDE_CHATS,
      key: 'side-chats',
      payload: sideChatsTabPayload(),
      label: 'Cannot open Side Chats',
      // The tab lists the chats of every online Worker, so its host only stores the tab.
      hostWorkerId: () => selectHostWorker(workspaceId),
      tileId: layoutStore.focusedTileId() ?? '',
      metadataPatch: target && { sideChatTarget: { workerId: target.workerId, chatId: target.chatId, nonce: ++sideChatNonce } },
    })
  }

  let automationNonce = 0
  const openAutomationTab = (ref: AutomationRef, mode: AutomationView, showWorkspace?: (id: string) => void): Promise<boolean> => {
    const { workspaceId, workerId, automationId } = ref
    if (!workspaceId || !workerId || !automationId || isWorkspaceArchived?.(workspaceId))
      return Promise.resolve(false)
    const existing = view.forWorkspace(workspaceId).find(t =>
      t.type === TabType.AUTOMATION && t.workerId === workerId && t.automationId === automationId)
    const metadataPatch = { automationTarget: { view: mode, nonce: ++automationNonce } }
    if (existing) {
      if (workspaceId !== getActiveWorkspaceId())
        showWorkspace?.(workspaceId)
      focusExistingTab(existing, metadataPatch)
      return Promise.resolve(true)
    }
    if (deps.workerOnlineState?.(workerId) !== true)
      return Promise.resolve(false)
    return persistPayloadTab({
      key: automationId,
      workspaceId,
      workerId,
      initialView: metadataPatch,
      metadataPatch,
      payload: automationTabPayload(automationId),
      label: 'Cannot open the Automation',
    })
  }

  const openPreviousAttempt = (target: SearchPreviousAttemptTarget): Promise<boolean> => {
    const workspaceId = getActiveWorkspaceId()
    const { workerId, agentId } = target
    if (!workspaceId || !workerId || !agentId || isWorkspaceArchived?.(workspaceId))
      return Promise.resolve(false)
    const existing = view.forWorkspace(workspaceId).find(t =>
      t.type === TabType.PREVIOUS_ATTEMPT && t.workerId === workerId && t.attemptAgentId === agentId)
    const metadataPatch = { attemptTarget: target }
    if (existing) {
      focusExistingTab(existing, metadataPatch)
      return Promise.resolve(true)
    }
    return persistPayloadTab({
      key: agentId,
      workspaceId,
      workerId,
      initialView: metadataPatch,
      metadataPatch,
      payload: previousAttemptTabPayload(agentId),
      label: 'Cannot open the previous attempt',
    })
  }

  const openMemoryTab = (memoryTarget: MemoryTarget): Promise<boolean> => {
    const workspaceId = getActiveWorkspaceId()
    if (!workspaceId || isWorkspaceArchived?.(workspaceId))
      return Promise.resolve(false)
    return openWorkspaceTab(workspaceId, {
      type: TabType.MEMORY,
      key: 'memory',
      payload: utilityTabPayload('memory'),
      label: 'Cannot open Memory',
      hostWorkerId: () => selectHostWorker(workspaceId),
      tileId: layoutStore.focusedTileId() ?? '',
      metadataPatch: { memoryTarget },
    })
  }

  const openOverviewTab = (overviewTarget: OverviewSelection): Promise<boolean> => {
    const workspaceId = getActiveWorkspaceId()
    if (!workspaceId)
      return Promise.resolve(false)
    return openWorkspaceTab(workspaceId, {
      type: TabType.OVERVIEW,
      key: 'overview',
      payload: utilityTabPayload('overview'),
      label: 'Cannot open Overview',
      hostWorkerId: () => selectHostWorker(workspaceId),
      tileId: layoutStore.focusedTileId() ?? '',
      metadataPatch: { overviewTarget },
    })
  }

  const openSearchTab = (searchSeed: SearchSeed): Promise<boolean> => {
    const workspaceId = getActiveWorkspaceId()
    const workerId = workspaceId && selectHostWorker(workspaceId)
    if (!workspaceId || !workerId || isWorkspaceArchived?.(workspaceId))
      return Promise.resolve(false)
    return persistPayloadTab({
      key: 'search',
      workspaceId,
      workerId,
      initialView: { searchSeed },
      payload: utilityTabPayload('search'),
      label: 'Cannot open Search',
    })
  }

  function selectOpenFile(
    tab: FileTab,
    nextTarget?: FileNavigationTarget,
    observer?: PayloadOpenObserver,
    /** What the tab shows from now on. Absent keeps the present view. */
    modes?: FileModes,
    /** When true, `modes` takes precedence over switching to `'working'` for `nextTarget`. */
    force = false,
  ) {
    const archived = Boolean(tab.workspaceId && isWorkspaceArchived?.(tab.workspaceId))
    const nextModes = resolveFileModes(tab.fileViewMode, nextTarget, modes, force)
    if (nextModes && !archived && (tab.fileViewMode !== nextModes.fileViewMode || tab.fileDiffBase !== nextModes.fileDiffBase))
      emitSetTabPresentation(TabType.FILE, tab.id, nextModes)
    // Wrap `focusExistingTab` in `onFileNavigationTarget` so switching from another tab
    // attaches the semantic target directly to the arrival entry instead of pushing a
    // bare tab arrival followed by a duplicate sub-location entry.
    const runReveal = () => {
      focusExistingTab(
        tab,
        nextTarget !== undefined
          ? { fileTarget: nextTarget, ...(archived && nextModes ? nextModes : {}) }
          : archived
            ? nextModes
            : undefined,
      )
    }
    if (nextTarget !== undefined && onFileNavigationTarget)
      onFileNavigationTarget(tab, nextTarget, runReveal)
    else
      runReveal()
    observer?.onObserved?.(tab)
    return true
  }

  const handleFileOpen = (
    path: string,
    openSource?: FileOpenSource,
    /**
     * The Worker and checkout to open against. The file tree omits it and gets
     * the focused tile's context, which is what it means. A chat row supplies
     * the agent's own, because the file it names lives on that agent's machine.
     */
    at?: {
      workerId: string
      workingDir: string
      parentTabId?: string | undefined
      workspaceId?: string | undefined
      tileId?: string | undefined
      expectedLeafRev?: bigint | undefined
      forceModes?: ReturnType<typeof initialFileModes> | undefined
    },
    target?: FileNavigationRequest,
    observer?: PayloadOpenObserver & { signal?: AbortSignal },
  ) => {
    const ctx = at ?? getCurrentTabContext()
    if (!ctx.workerId)
      return Promise.resolve(false)

    const nextTarget: FileNavigationTarget | undefined = target
      ? { ...target, nonce: ++fileNavNonce }
      : undefined

    const forceModes = at?.forceModes
    // Determine initial view mode based on open source, unless caller forced explicit modes.
    const modes = forceModes ?? initialFileModes(openSource, diffView())
    const { fileViewMode, fileDiffBase } = modes
    // A review reads the diff of the branch, also in a tab that shows something else. The other
    // sources keep the view of an open tab.
    const reopenModes = forceModes
      ?? (openSource === 'branch'
        ? modes
        : undefined)

    const workspaceId = at?.workspaceId ?? getActiveWorkspaceId() ?? ''
    const parentTabId = at?.parentTabId
    const archived = Boolean(workspaceId && isWorkspaceArchived?.(workspaceId))
    const effectiveFileViewMode = !forceModes && nextTarget !== undefined && fileViewMode !== 'working'
      ? 'working'
      : fileViewMode
    const open = {
      key: path,
      workerId: ctx.workerId,
      parentTabId,
      workspaceId,
      payload: fileTabPayload(path, ctx.workingDir, openSource === 'branch'
        ? reviewBaseRef?.(ctx)
        : undefined),
      label: 'Cannot open the file',
      ...(nextTarget === undefined
        ? {}
        : {
            metadataPatch: fileTargetMetadataPatch(nextTarget, fileViewMode, archived, forceModes),
          }),
      initialViewMode: effectiveFileViewMode,
      ...(forceModes === undefined
        ? {}
        : { forceModes }),
      ...(openSource === undefined
        ? {}
        : { fileOpenSource: openSource }),
      presentation: {
        fileViewMode: encodeFileViewMode(effectiveFileViewMode),
        ...(fileDiffBase === undefined
          ? {}
          : {
              fileDiffBase: encodeFileDiffBase(fileDiffBase),
            }),
      },
      observer,
    }

    if (parentTabId === undefined || (workspaceId && isWorkspaceArchived?.(workspaceId))) {
      const existingTab = view.forWorkspace(workspaceId).find(
        (tab): tab is FileTab => tab.type === TabType.FILE && tab.filePath === path && tab.workerId === ctx.workerId,
      )
      if (existingTab)
        return Promise.resolve(selectOpenFile(existingTab, nextTarget, observer, reopenModes, forceModes !== undefined))
      if (tryOpenArchivedPreview(workspaceId, {
        kind: 'file',
        workerId: ctx.workerId,
        workspaceId,
        filePath: path,
        workingDir: ctx.workingDir,
        openSource,
        ...(forceModes === undefined
          ? {}
          : { forceModes }),
        navigationTarget: nextTarget,
      }, observer)) {
        return Promise.resolve(true)
      }
      if (parentTabId === undefined)
        return persistPayloadTab(open)
    }

    const signal = observer?.signal
      ? AbortSignal.any([fileReads.signal, observer.signal])
      : fileReads.signal
    const initialView = observer?.viewIdentity?.()
    const account = getLayoutBridge()?.speculativeState()?.userId
    const isCurrent = () => !signal.aborted && account === getLayoutBridge()?.speculativeState()?.userId
      && observer?.viewIdentity?.() === initialView
    const filePath = normalizedFilePath(path)
    const matchesFile = (tab: Tab): tab is FileTab => tab.type === TabType.FILE
      && tab.workerId === ctx.workerId && (tab.parentTabId ?? '') === (parentTabId ?? '')
      && showsSameFileContent(tab.initialFileViewMode ?? 'working', fileViewMode)
      && tab.initialFileDiffBase === fileDiffBase
      && Boolean(tab.filePath) && normalizedFilePath(tab.filePath ?? '') === filePath

    const openExplicitFile = async () => {
      try {
        const checkoutRoot = await readFileCheckoutRoot(ctx.workerId, ctx.workingDir, signal)
        if (!isCurrent())
          return false
        const checkoutKey = normalizedFilePath(checkoutRoot || ctx.workingDir)
        const roots = new Map<string, string | undefined>([
          [ctx.workingDir, checkoutRoot],
        ])
        const checkCandidates = async () => {
          const pending = new Set<string>()
          for (const tab of view.forWorkspace(workspaceId)) {
            if (!matchesFile(tab) || !tab.workingDir)
              continue
            if (!roots.has(tab.workingDir))
              pending.add(tab.workingDir)
          }
          const results = await readCheckoutRoots(ctx.workerId, pending, signal)
          for (const dir of pending)
            roots.set(dir, results.get(dir))
        }
        await checkCandidates()
        if (!isCurrent())
          return false
        // A concurrent publication can add another candidate while discovery waits.
        await checkCandidates()
        if (!isCurrent())
          return false
        return await persistPayloadTab({
          ...open,
          ...(at?.tileId && { origin: { workspaceId, tileId: at.tileId, expectedLeafRev: at.expectedLeafRev } }),
          explicitFile: {
            checkoutRoot,
            requestKey: JSON.stringify([checkoutKey, filePath]),
            reuseExisting: () => {
              const existingTab = view.forWorkspace(workspaceId).find((tab): tab is FileTab => {
                if (!matchesFile(tab) || !tab.workingDir)
                  return false
                const root = roots.get(tab.workingDir)
                if (root === undefined)
                  return false
                return normalizedFilePath(root || tab.workingDir) === checkoutKey
              })
              return existingTab
                ? selectOpenFile(existingTab, nextTarget, observer, reopenModes, forceModes !== undefined)
                : false
            },
          },
        })
      }
      catch (error) {
        if (isCurrent()) {
          if (observer)
            observer.onError(error)
          else
            showWarnToast(open.label, error)
        }
        return false
      }
    }
    return openExplicitFile()
  }

  /**
   * Open one image an agent returned inside a chat message in its own tab.
   *
   * The counterpart to `handleFileOpen`: deduplicate, persist the payload,
   * and let the Worker publish its canonical tab.
   * What differs is only what is registered:
   * a message reference instead of a path -- because the two are the same class
   * of secret and take the same route to the worker.
   *
   * When the tool supplies an absolute path, `handleChatImageOpen` routes
   * Open in Tab to `handleFileOpen` so the reader sees the original file.
   */
  const handleImageOpen = (
    image: { agentId: string, seq: bigint, imageIndex: number, title: string },
    /**
     * The Worker and checkout to open against. The caller supplies it because
     * the caller knows which transcript was clicked; falling back to the focused
     * tile would stamp the tab with a different tab's Worker (see
     * `handleChatImageOpen`).
     */
    at?: { workerId: string, workingDir: string },
  ) => {
    const ctx = at ?? getCurrentTabContext()
    if (!ctx.workerId)
      return

    const workspaceId = getActiveWorkspaceId() ?? ''
    const existingTab = view.forWorkspace(workspaceId).find(
      t => t.type === TabType.IMAGE
        && t.imageAgentId === image.agentId
        && t.imageSeq === image.seq
        && t.imageIndex === image.imageIndex
        && t.workerId === ctx.workerId,
    )
    if (existingTab) {
      focusExistingTab(existingTab)
      return
    }
    if (tryOpenArchivedPreview(workspaceId, {
      kind: 'image',
      workerId: ctx.workerId,
      workspaceId,
      agentId: image.agentId,
      seq: image.seq,
      imageIndex: image.imageIndex,
      title: image.title,
    })) {
      return
    }

    void persistPayloadTab({
      key: JSON.stringify([
        image.agentId,
        String(image.seq),
        image.imageIndex,
      ]),
      workerId: ctx.workerId,
      payload: imageTabPayload(image),
      label: 'Cannot open the image',
    })
  }

  /**
   * Open in Tab from the expanded chat viewer. An absolute path opens the file
   * at full resolution. The copy in the transcript can have a lower resolution.
   * Without an absolute path, an image tab displays the copy in the transcript.
   */
  const handleChatImageOpen = (image: {
    agentId: string
    seq: bigint
    index: number
    filePath?: string
    title: string
    /**
     * The agent's own Worker and checkout. Both destinations need it: the file
     * lives on the machine the agent runs on, and the image tab resolves its
     * reference through that same Worker.
     */
    workerId: string
    workingDir: string
  }) => {
    const at = { workerId: image.workerId, workingDir: image.workingDir }
    // Only an ABSOLUTE path reaches the file viewer. The worker refuses a
    // relative one, because `git -C` would resolve it against the worker
    // process's cwd and answer for the wrong repository. A provider states this
    // path from its own tool input (`rawInput.path`, `args.filePath`,
    // `savedPath`) and nothing upstream promises it is absolute, so a relative
    // one added the tab, failed the registration and rolled back -- a tab that
    // flashed and vanished with no message. The transcript's own copy is the
    // better answer there: a smaller picture beats no picture.
    if (image.filePath && isAbsolute(image.filePath)) {
      void handleFileOpen(image.filePath, undefined, at)
      return
    }
    handleImageOpen({
      agentId: image.agentId,
      seq: image.seq,
      imageIndex: image.index,
      title: image.title,
    }, at)
  }

  return {
    persistPayloadTab,
    findArtifactTab,
    handleArtifactOpen,
    findArtifactGroupTab,
    handleArtifactGroupOpen,
    handleOpenArtifactsLibrary,
    handleOpenUsageTab,
    handleOpenSideChatsTab,
    openAutomationTab,
    openMemoryTab,
    openOverviewTab,
    openPreviousAttempt,
    openSearchTab,
    handleFileOpen,
    handleChatImageOpen,
  }
}
