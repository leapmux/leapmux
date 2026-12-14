import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ArchivedPreviewState } from './ArchivedPreviewDialog'
import type { PayloadOpenObserver } from './ChildTabDialogs'
import type { TabContext } from './tabContext'
import type { PayloadOpenOrigin, PayloadTabCreation, TabCreationCoordinator } from './useTabCreation'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { TabPresentationSchema } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import type { FileNavigationRequest, FileNavigationTarget } from '~/lib/linkFragments'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { ArtifactTab, ArtifactViewMode, FileOpenSource, FileTab, Tab } from '~/stores/tab.types'
import type { TabMetadata, TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { create } from '@bufbuild/protobuf'
import { batch } from 'solid-js'
import { workerArtifact } from '~/api/workerRpc'
import { showWarnToast } from '~/components/common/Toast'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { getCRDTBridge } from '~/lib/crdt/bridge'
import { cleanPath, detectFlavor, isAbsolute } from '~/lib/paths'
import { artifactLibraryTabPayload, artifactTabPayload, fileTabPayload, imageTabPayload } from '~/lib/tabPayload'
import { encodeFileViewMode, initialFileModes } from '~/stores/tabPresentation'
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
  isWorkspaceArchived?: ((workspaceId: string) => boolean) | undefined
  onArchivedPreview?: ((preview: ArchivedPreviewState) => void) | undefined
  onFocusExistingTab?: (() => void) | undefined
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
    isWorkspaceArchived,
    onArchivedPreview,
    onFocusExistingTab,
  } = deps

  interface PendingPayloadAttempt {
    committedTabId?: string | undefined
    committedIsCurrent?: (() => boolean) | undefined
    initialViewMode?: FileTab['fileViewMode'] | undefined
  }

  let fileNavNonce = 0
  const revisionSwitchSeq = new Map<string, number>()
  const pendingArtifactCreates = new Map<string, { revisionId: string, completion: Promise<boolean> }>()
  const payloadOpenPatches = new Map<string, Partial<TabMetadata>>()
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

  const fileTargetMetadataPatch = (
    target: FileNavigationTarget,
    currentViewMode?: FileTab['fileViewMode'],
  ): Partial<TabMetadata> => ({
    fileTarget: target,
    ...(currentViewMode && currentViewMode !== 'working'
      ? { fileViewMode: 'working' }
      : {}),
  })

  const applyPayloadPatch = (tabId: string, patch: Partial<TabMetadata> | undefined) => {
    if (patch && Object.keys(patch).length > 0)
      metadata.patch(tabId, patch)
  }

  // Repeated pending clicks share one attempt. Unknown results remain retryable
  // in the AppShell coordinator with the original request and placement, while
  // `payloadOpenPatches` keeps the newest client-local metadata across retries and
  // post-`onCommitted` / pre-`completion` duplicates without mutating
  // `PreparedTabCreation`. A brand-new open when nothing is pending replaces any
  // retained entry so a stale target never leaks into a later targetless open.
  const persistPayloadTab = (open: {
    key: string
    workerId: string
    draftOrigin?: PayloadTabCreation['draftOrigin']
    checkoutPinId?: string | undefined
    parentTabId?: string | undefined
    workspaceId?: string | undefined
    payload: ReturnType<typeof fileTabPayload>
    label: string
    metadataPatch?: Partial<TabMetadata> | undefined
    initialViewMode?: FileTab['fileViewMode'] | undefined
    fileOpenSource?: FileOpenSource
    explicitFile?: PayloadTabCreation['explicitFile']
    observer?: PayloadOpenObserver | undefined
    onTabObserved?: ((tab?: Tab) => void) | undefined
    presentation?: MessageInitShape<typeof TabPresentationSchema>
    origin?: { workspaceId: string, tileId: string } | PayloadOpenOrigin | undefined
  }) => {
    const workspaceId = open.origin?.workspaceId ?? open.workspaceId ?? getActiveWorkspaceId() ?? ''
    const tileId = open.origin && 'tileId' in open.origin
      ? open.origin.tileId
      : undefined
    if (open.explicitFile) {
      return creation.registerPayload({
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
        parentTabId: open.parentTabId,
      })
    }

    const key = JSON.stringify([
      workspaceId,
      open.payload.kind?.case === 'artifactLibrary'
        ? ''
        : open.workerId,
      open.parentTabId,
      open.payload.kind?.case,
      open.key,
      open.draftOrigin?.id,
    ])
    const pending = pendingPayloadOpens.get(key)
    if (pending) {
      if (open.observer)
        pending.observers.push(open.observer)
      if (open.metadataPatch && Object.keys(open.metadataPatch).length > 0) {
        const merged: Partial<TabMetadata> = {
          ...payloadOpenPatches.get(key),
          ...open.metadataPatch,
        }
        if (open.metadataPatch.fileTarget !== undefined && pending.attempt.initialViewMode && pending.attempt.initialViewMode !== 'working')
          merged.fileViewMode = 'working'
        payloadOpenPatches.set(key, merged)
        if (pending.attempt.committedTabId && pending.attempt.committedIsCurrent?.())
          applyPayloadPatch(pending.attempt.committedTabId, merged)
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
        open.onTabObserved?.(tab)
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
          attempt.committedTabId = publication.tab.tabId
          attempt.committedIsCurrent = isCurrent
          applyPayloadPatch(publication.tab.tabId, payloadOpenPatches.get(key))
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

  const findArtifactViewer = (
    address: ArtifactAddress,
    workerId: string,
    workspaceId: string,
    parentTabId?: string,
  ) => {
    const ref = address.ref
    if (!ref?.artifactId || !ref.revisionId)
      return undefined
    return view.forWorkspace(workspaceId).find((tab): tab is ArtifactTab =>
      tab.type === TabType.ARTIFACT
      && tab.workerId === workerId
      && tab.artifactAddress?.ref?.artifactId === ref.artifactId
      && tab.artifactAddress.ref.revisionId === ref.revisionId
      && (parentTabId === undefined || (tab.parentTabId ?? '') === parentTabId))
  }

  const findArtifactTab = (
    artifactId: string,
    workerId: string,
    workspaceId: string,
    parentTabId?: string,
  ): ArtifactTab | undefined => {
    if (!artifactId || !workerId || !workspaceId)
      return undefined
    const candidates = view.forWorkspace(workspaceId).filter((tab): tab is ArtifactTab =>
      tab.type === TabType.ARTIFACT
      && tab.workerId === workerId
      && tab.artifactAddress?.ref?.artifactId === artifactId
      && (parentTabId === undefined || (tab.parentTabId ?? '') === parentTabId))
    if (candidates.length <= 1)
      return candidates[0]
    const activeId = selection.activeTabForWorkspace(workspaceId)?.id
    return candidates.find(tab => tab.id === activeId)
      ?? candidates.find(tab => !tab.parentTabId)
      ?? candidates[0]
  }

  const activateExistingArtifactTab = (tab: ArtifactTab, mode?: ArtifactViewMode) => {
    batch(() => {
      if (mode !== undefined)
        metadata.patch(tab.id, { artifactViewMode: mode })
      selection.setActive(tab)
      if (tab.tileId)
        focusTile(layoutStore, floatingWindowStore, tab.tileId, tab.workspaceId)
    })
    onFocusExistingTab?.()
  }

  const switchArtifactTabRevision = async (
    tab: ArtifactTab,
    address: ArtifactAddress,
    opts?: { mode?: ArtifactViewMode | undefined, activate?: boolean | undefined, observer?: PayloadOpenObserver | undefined },
  ): Promise<boolean> => {
    const artifactId = address.ref?.artifactId
    const revisionId = address.ref?.revisionId
    const currentArtifactId = tab.artifactAddress?.ref?.artifactId
    if (!tab.workerId || !artifactId || !revisionId || !currentArtifactId || currentArtifactId !== artifactId)
      return false
    if (opts?.activate)
      activateExistingArtifactTab(tab, opts.mode)
    else if (opts?.mode !== undefined)
      metadata.patch(tab.id, { artifactViewMode: opts.mode })
    if (tab.artifactAddress?.ref?.revisionId === revisionId) {
      opts?.observer?.onObserved?.(tab)
      return true
    }
    const canonicalAddress = create(ArtifactAddressSchema, {
      ref: { artifactId, revisionId },
      source: {
        reference: { case: 'tabId', value: tab.id },
      },
    })
    if (tab.workspaceId && isWorkspaceArchived?.(tab.workspaceId)) {
      metadata.patch(tab.id, { artifactAddress: canonicalAddress })
      opts?.observer?.onObserved?.(tab)
      return true
    }
    const seq = (revisionSwitchSeq.get(tab.id) ?? 0) + 1
    revisionSwitchSeq.set(tab.id, seq)
    try {
      const response = await workerArtifact.updateArtifactTabRevision(tab.workerId, {
        tabId: tab.id,
        address,
      })
      if (revisionSwitchSeq.get(tab.id) !== seq || !view.getArtifactTab(tab.id))
        return false
      metadata.patch(tab.id, { artifactAddress: response.address ?? canonicalAddress })
      opts?.observer?.onObserved?.(tab)
      return true
    }
    catch (error) {
      if (revisionSwitchSeq.get(tab.id) === seq) {
        if (opts?.observer?.onError)
          opts.observer.onError(error)
        else
          showWarnToast('Cannot switch artifact revision', error)
      }
      return false
    }
  }

  const handleArtifactOpen = (
    address: ArtifactAddress,
    at: { workerId: string, tileId?: string | undefined, workspaceId: string, parentTabId?: string | undefined, title?: string | undefined },
    mode?: ArtifactViewMode,
    observer?: PayloadOpenObserver,
  ): Promise<boolean> => {
    const artifactId = address.ref?.artifactId
    const revisionId = address.ref?.revisionId
    if (!artifactId || !revisionId || !at.workerId || !at.workspaceId)
      return Promise.resolve(false)
    const matching = findArtifactViewer(address, at.workerId, at.workspaceId, at.parentTabId)
    if (matching !== undefined) {
      activateExistingArtifactTab(matching, mode)
      observer?.onObserved?.(matching)
      return Promise.resolve(true)
    }
    const sameArtifact = findArtifactTab(artifactId, at.workerId, at.workspaceId, at.parentTabId)
    if (sameArtifact !== undefined) {
      return switchArtifactTabRevision(sameArtifact, address, { mode, activate: true, observer })
    }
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

    const familyKey = JSON.stringify([
      at.workspaceId,
      at.workerId,
      at.parentTabId ?? '',
      artifactId,
    ])
    const pendingCreate = pendingArtifactCreates.get(familyKey)
    if (pendingCreate && pendingCreate.revisionId !== revisionId) {
      return pendingCreate.completion.catch(() => false).then(() => {
        const created = findArtifactTab(artifactId, at.workerId, at.workspaceId, at.parentTabId)
        if (created)
          return switchArtifactTabRevision(created, address, { mode, activate: true, observer })
        return handleArtifactOpen(address, at, mode, observer)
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
            metadataPatch: { artifactViewMode: mode },
          }),
      observer,
      onTabObserved: (tab) => {
        if (tab?.type === TabType.ARTIFACT && !metadata.get(tab.id)?.artifactAddress) {
          metadata.patch(tab.id, {
            artifactAddress: create(ArtifactAddressSchema, {
              ref: { artifactId, revisionId },
              source: {
                reference: { case: 'tabId', value: tab.id },
              },
            }),
          })
        }
      },
      origin: { workspaceId: at.workspaceId, tileId: at.tileId },
    })
    if (!pendingCreate) {
      const tracked = { revisionId, completion }
      pendingArtifactCreates.set(familyKey, tracked)
      void completion.finally(() => {
        if (pendingArtifactCreates.get(familyKey) === tracked)
          pendingArtifactCreates.delete(familyKey)
      })
    }
    return completion
  }

  const handleOpenArtifactsLibrary = (
    workerId: string,
    at?: { workspaceId?: string | undefined, tileId?: string | undefined },
    workingDir = '',
  ): Promise<boolean> => {
    if (!workerId)
      return Promise.resolve(false)
    const targetWorkspaceId = at?.workspaceId ?? getActiveWorkspaceId() ?? ''
    // Deduplicate to at most one Artifacts Library tab per workspace; the library
    // fans out across all online Workers in that workspace.
    const existing = view.forWorkspace(targetWorkspaceId).find(
      t => t.type === TabType.ARTIFACTS,
    )
    if (existing) {
      selection.setActive(existing)
      if (existing.tileId)
        focusTile(layoutStore, floatingWindowStore, existing.tileId, existing.workspaceId)
      onFocusExistingTab?.()
      return Promise.resolve(true)
    }
    if (targetWorkspaceId && isWorkspaceArchived?.(targetWorkspaceId))
      return Promise.resolve(false)
    const targetTileId = at?.tileId ?? layoutStore.focusedTileId() ?? ''
    return persistPayloadTab({
      key: 'artifacts-library',
      workerId,
      payload: artifactLibraryTabPayload(workingDir),
      label: 'Cannot open the Artifacts Library',
      ...(targetWorkspaceId && targetTileId
        ? {
            origin: { workspaceId: targetWorkspaceId, tileId: targetTileId },
          }
        : {}),
    })
  }

  const normalizedFilePath = (path: string) => {
    const flavor = detectFlavor(path)
    const cleaned = cleanPath(path, flavor)
    return flavor === 'win32'
      ? cleaned.toLowerCase()
      : cleaned
  }

  function selectOpenFile(tab: FileTab, nextTarget?: FileNavigationTarget, observer?: PayloadOpenObserver) {
    batch(() => {
      selection.setActive(tab)
      // Focus its tile as well as selecting the tab so file navigation follows
      // the same route as a new File publication.
      if (tab.tileId)
        focusTile(layoutStore, floatingWindowStore, tab.tileId, tab.workspaceId)
      if (nextTarget !== undefined)
        metadata.patch(tab.id, fileTargetMetadataPatch(nextTarget, tab.fileViewMode))
    })
    onFocusExistingTab?.()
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
    at?: { workerId: string, workingDir: string, parentTabId?: string | undefined, workspaceId?: string | undefined },
    target?: FileNavigationRequest,
    observer?: PayloadOpenObserver,
  ) => {
    const ctx = at ?? getCurrentTabContext()
    if (!ctx.workerId)
      return Promise.resolve(false)

    const nextTarget: FileNavigationTarget | undefined = target
      ? { ...target, nonce: ++fileNavNonce }
      : undefined

    // Determine initial view mode based on open source.
    const { fileViewMode, fileDiffBase } = initialFileModes(openSource)

    const workspaceId = at?.workspaceId ?? getActiveWorkspaceId() ?? ''
    const parentTabId = at?.parentTabId
    const open = {
      key: path,
      workerId: ctx.workerId,
      parentTabId,
      workspaceId,
      payload: fileTabPayload(path, ctx.workingDir),
      label: 'Cannot open the file',
      ...(nextTarget === undefined
        ? {}
        : {
            metadataPatch: fileTargetMetadataPatch(nextTarget, fileViewMode),
          }),
      initialViewMode: fileViewMode,
      ...(openSource === undefined
        ? {}
        : { fileOpenSource: openSource }),
      presentation: {
        fileViewMode: encodeFileViewMode(fileViewMode),
        ...(fileDiffBase === undefined
          ? {}
          : { fileDiffBase }),
      },
      observer,
    }

    if (parentTabId === undefined || (workspaceId && isWorkspaceArchived?.(workspaceId))) {
      const existingTab = view.forWorkspace(workspaceId).find(
        (tab): tab is FileTab => tab.type === TabType.FILE && tab.filePath === path && tab.workerId === ctx.workerId,
      )
      if (existingTab)
        return Promise.resolve(selectOpenFile(existingTab, nextTarget, observer))
      if (tryOpenArchivedPreview(workspaceId, {
        kind: 'file',
        workerId: ctx.workerId,
        workspaceId,
        filePath: path,
        workingDir: ctx.workingDir,
        openSource,
        navigationTarget: nextTarget,
      }, observer)) {
        return Promise.resolve(true)
      }
      if (parentTabId === undefined)
        return persistPayloadTab(open)
    }

    const initialView = observer?.viewIdentity?.()
    const account = getCRDTBridge()?.speculativeState()?.userId
    const isCurrent = () => account === getCRDTBridge()?.speculativeState()?.userId
      && observer?.viewIdentity?.() === initialView
    const filePath = normalizedFilePath(path)
    const workingDir = normalizedFilePath(ctx.workingDir)
    const matchesFile = (tab: Tab): tab is FileTab => tab.type === TabType.FILE
      && tab.workerId === ctx.workerId && (tab.parentTabId ?? '') === (parentTabId ?? '')
      && (tab.initialFileViewMode ?? 'working') === fileViewMode
      && tab.initialFileDiffBase === fileDiffBase
      && Boolean(tab.filePath) && normalizedFilePath(tab.filePath ?? '') === filePath

    const openExplicitFile = async () => {
      try {
        const checkoutRoot = await readFileCheckoutRoot(ctx.workerId, ctx.workingDir)
        if (!isCurrent())
          return false
        const checkoutKey = normalizedFilePath(checkoutRoot || ctx.workingDir)
        const roots = new Map<string, string | undefined>([
          [workingDir, checkoutRoot],
        ])
        const checkCandidates = async () => {
          const pending = new Map<string, Promise<string | undefined>>()
          for (const tab of view.forWorkspace(workspaceId)) {
            if (!matchesFile(tab) || !tab.workingDir)
              continue
            const directory = normalizedFilePath(tab.workingDir)
            if (!roots.has(directory) && !pending.has(directory)) {
              // A failed lookup only disqualifies this existing File from reuse.
              pending.set(directory, readFileCheckoutRoot(ctx.workerId, tab.workingDir).catch(() => undefined))
            }
          }
          await Promise.all(Array.from(pending, async ([directory, result]) => {
            roots.set(directory, await result)
          }))
        }
        await checkCandidates()
        if (!isCurrent())
          return false
        // A concurrent publication can add another candidate while discovery waits.
        await checkCandidates()
        if (!isCurrent())
          return false
        return persistPayloadTab({
          ...open,
          explicitFile: {
            checkoutRoot,
            requestKey: JSON.stringify([checkoutKey, filePath]),
            reuseExisting: () => {
              const existingTab = view.forWorkspace(workspaceId).find((tab): tab is FileTab => {
                if (!matchesFile(tab) || !tab.workingDir)
                  return false
                const root = roots.get(normalizedFilePath(tab.workingDir))
                if (root === undefined)
                  return false
                return normalizedFilePath(root || tab.workingDir) === checkoutKey
              })
              return existingTab
                ? selectOpenFile(existingTab, nextTarget, observer)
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
   * An image whose provider named a file goes through `handleFileOpen`
   * instead (see `ImageResultView`'s click handler): the file on disk is the
   * same picture at full resolution, and it costs no new tab.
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
      selection.setActive(existingTab)
      if (existingTab.tileId)
        focusTile(layoutStore, floatingWindowStore, existingTab.tileId, existingTab.workspaceId)
      onFocusExistingTab?.()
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
   * Open an image a chat row was clicked on, in whichever tab kind can show it
   * best.
   *
   * The whole decision is whether the provider named a file. When it did --
   * Claude's `Read`, Pi's `read`, an ACP block with a `file://` uri, Codex's
   * saved generation -- that file on disk is the SAME picture at full
   * resolution, so it opens as an ordinary FILE tab and no image tab is created
   * at all. The transcript's copy is a downsample the agent sent to its model.
   * Only an image that exists nowhere but in the transcript (an MCP screenshot,
   * a `Bash` data URI) becomes an IMAGE tab.
   *
   * It lives here rather than at the click site because both destinations do,
   * and a caller that had to choose between them could route half the images to
   * a tab kind that shows a smaller picture than the one on disk.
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
    findArtifactViewer,
    handleArtifactOpen,
    switchArtifactTabRevision,
    handleOpenArtifactsLibrary,
    handleFileOpen,
    handleChatImageOpen,
  }
}
