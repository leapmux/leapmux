import type { MessageInitShape } from '@bufbuild/protobuf'
import type { NewTabTarget } from './AppShellDialogs'
import type { OpenSubagentTabDeps } from './openSubagentTab'
import type { TabCreationCoordinator } from './useTabCreation'
import type { FileAttachment } from '~/components/chat/attachments'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { TabPresentationSchema } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import type { ClosedTabAttachmentMap, ClosedTabEntry, ClosedTabItem, ClosedTabStore } from '~/stores/closedTabs.store'
import type { AgentDraftForm, DraftTab, DraftTabStore, LaunchMode } from '~/stores/draftTabs.store'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { ArtifactTab, FileTab, Tab } from '~/stores/tab.types'
import type { TabMetadata, TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { batch, createEffect, on, onCleanup } from 'solid-js'
import { draftAttachmentKey, setAttachments } from '~/components/chat/attachments'
import { openAgentRequestOptions } from '~/components/chat/providers/registry'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { artifactLibraryTabPayload, artifactTabPayload, browserTabPayload, fileTabPayload, imageTabPayload } from '~/lib/tabPayload'
import { DEFAULT_TERMINAL_COLS, DEFAULT_TERMINAL_ROWS } from '~/lib/terminal'
import { draftTabLabel } from '~/stores/draftTabs.store'
import { canParentTab } from '~/stores/tab.types'
import { encodeDisplayMode, encodeFileViewMode } from '~/stores/tabPresentation'
import { openSubagentTab } from './openSubagentTab'
import { focusTile } from './tileLifecycle'
import { isDefinitiveTabCreationError } from './useTabCreation'

const UNDO_TOAST_MS = 5000

export interface ClosedTabReopenLauncher {
  open: (
    mode?: LaunchMode,
    target?: NewTabTarget,
    tile?: string,
  ) => DraftTab | undefined
}

export interface UseClosedTabReopenOpts {
  closedTabs: ClosedTabStore
  drafts: DraftTabStore
  launcher: ClosedTabReopenLauncher
  creation: Pick<TabCreationCoordinator, 'openAgent' | 'openTerminal' | 'registerPayload'>
  view: TabView
  metadata: TabMetadataStore
  selection: TabSelectionStore
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore?: ReturnType<typeof createFloatingWindowStore> | undefined
  activeWorkspaceId: () => string | null | undefined
  isWorkspaceMutatable: (workspaceId: string) => boolean
  workerOnlineState: (workerId: string) => boolean | undefined
  supportsAdditionalDirsOnResume: (workerId: string, provider: AgentProvider) => boolean
  openSubagentDeps: OpenSubagentTabDeps
  onAccountEnd: (fn: () => void) => () => void
}

export interface RecordClosedItemsOpts {
  label?: string | undefined
  showUndoToast: boolean
}

function isRetryableCreationError(error: unknown): boolean {
  if (isDefinitiveTabCreationError(error))
    return false
  if (error instanceof ChannelError) {
    if (error.source === 'transport' || error.source === 'client')
      return true
    if (error.source === 'rpc') {
      return error.code === Code.Unavailable
        || error.code === Code.DeadlineExceeded
        || error.code === Code.FailedPrecondition
        || error.code === Code.Internal
    }
    return false
  }
  if (error instanceof ConnectError) {
    return error.code === Code.Unavailable
      || error.code === Code.DeadlineExceeded
      || error.code === Code.Unknown
  }
  return false
}

function remapRemainingItems(items: readonly ClosedTabItem[], remappedIds: ReadonlyMap<string, string>): ClosedTabItem[] {
  if (remappedIds.size === 0)
    return [...items]
  return items.map((item) => {
    if ('parentTabId' in item && item.parentTabId && remappedIds.has(item.parentTabId)) {
      return {
        ...item,
        parentTabId: remappedIds.get(item.parentTabId),
      }
    }
    return item
  })
}

export function useClosedTabReopen(opts: UseClosedTabReopenOpts) {
  let activeToast: { entryId: string, dismiss: () => void } | null = null
  let reopening = false

  const dismissUndoToast = () => {
    const current = activeToast
    if (!current)
      return
    activeToast = null
    current.dismiss()
  }

  const stopAccountEnd = opts.onAccountEnd(() => {
    dismissUndoToast()
  })
  const stopAccountChange = onStorageAccountChange(() => {
    dismissUndoToast()
  })
  createEffect(on(opts.activeWorkspaceId, () => {
    dismissUndoToast()
  }, { defer: true }))
  onCleanup(() => {
    stopAccountEnd()
    stopAccountChange()
    dismissUndoToast()
  })

  const resolveWorkspaceId = (workspaceId?: string | null): string | undefined => {
    const target = workspaceId ?? opts.activeWorkspaceId()
    return target || undefined
  }

  const canReopen = (workspaceId?: string | null): boolean => {
    const wsId = resolveWorkspaceId(workspaceId)
    return Boolean(
      wsId
      && opts.isWorkspaceMutatable(wsId)
      && opts.layoutStore.hasProjectedTreeFor(wsId)
      && opts.closedTabs.hasClosedTabs(wsId),
    )
  }

  const lastClosedLabel = (workspaceId?: string | null): string | undefined => {
    const wsId = resolveWorkspaceId(workspaceId)
    return wsId
      ? opts.closedTabs.peek(wsId)?.label
      : undefined
  }

  const isLiveTile = (workspaceId: string, tileId: string | undefined): tileId is string => {
    if (!tileId)
      return false
    return opts.layoutStore.tileOrderFor(workspaceId).includes(tileId)
      || (opts.floatingWindowStore?.getAllTileIdsFor(workspaceId).includes(tileId) ?? false)
  }

  const fallbackTileId = (workspaceId: string): string | undefined => {
    const focused = workspaceId === opts.activeWorkspaceId()
      ? opts.layoutStore.focusedTileId()
      : opts.layoutStore.focusedLeafIdFor(workspaceId)
    if (focused && isLiveTile(workspaceId, focused))
      return focused
    return opts.layoutStore.firstLeafIdFor(workspaceId) ?? undefined
  }

  const resolveParentTabId = (
    workspaceId: string,
    parentTabId: string | undefined,
    remappedIds: ReadonlyMap<string, string>,
  ): string | undefined => {
    if (!parentTabId)
      return undefined
    const remapped = remappedIds.get(parentTabId)
    if (remapped)
      return remapped
    const live = opts.view.forWorkspace(workspaceId).some(
      tab => tab.id === parentTabId && canParentTab(tab),
    )
    return live
      ? parentTabId
      : undefined
  }

  const focusExistingTab = (tab: Tab, select: boolean, patch?: Partial<TabMetadata>) => {
    batch(() => {
      if (patch && Object.keys(patch).length > 0)
        opts.metadata.patch(tab.id, patch)
      if (select) {
        opts.selection.setActive(tab)
        if (tab.tileId)
          focusTile(opts.layoutStore, opts.floatingWindowStore, tab.tileId, tab.workspaceId)
      }
    })
  }

  const checkPreconditionsBeforePop = (
    workspaceId: string,
    entry: ClosedTabEntry,
  ): 'ok' | 'offline' | 'drop-subagent' => {
    const wsTabs = opts.view.forWorkspace(workspaceId)
    for (const item of entry.items) {
      if (item.kind === 'draft')
        continue
      if (item.kind === 'subagent') {
        const root = item.rootAgentId
          ? wsTabs.find(t => t.id === item.rootAgentId && t.type === TabType.AGENT)
          : undefined
        const parent = item.parentAgentId
          ? wsTabs.find(t => t.id === item.parentAgentId && t.type === TabType.AGENT)
          : undefined
        const owner = root ?? parent
        if (!owner)
          return 'drop-subagent'
        if (owner.workerId && opts.workerOnlineState(owner.workerId) === false)
          return 'offline'
        continue
      }
      if (opts.workerOnlineState(item.workerId) === false)
        return 'offline'
    }
    return 'ok'
  }

  const executeReopen = async (workspaceId: string, entryId?: string): Promise<boolean> => {
    if (reopening)
      return false
    if (!opts.isWorkspaceMutatable(workspaceId) || !opts.layoutStore.hasProjectedTreeFor(workspaceId))
      return false

    const peeked = entryId === undefined
      ? opts.closedTabs.peek(workspaceId)
      : opts.closedTabs.forWorkspace(workspaceId).find(e => e.id === entryId)
    if (!peeked)
      return false

    const precondition = checkPreconditionsBeforePop(workspaceId, peeked)
    if (precondition === 'offline') {
      showWarnToast('Cannot reopen tab while its Worker is offline.')
      return false
    }
    if (precondition === 'drop-subagent') {
      if (activeToast?.entryId === peeked.id)
        dismissUndoToast()
      opts.closedTabs.removeById(workspaceId, peeked.id)
      showWarnToast('Cannot reopen subagent tab because its parent agent is closed.')
      return false
    }

    const popped = opts.closedTabs.removeById(workspaceId, peeked.id)
    if (!popped)
      return false
    if (activeToast?.entryId === popped.entry.id)
      dismissUndoToast()

    const { entry, attachments } = popped
    const startGeneration = opts.closedTabs.generation()
    const remappedIds = new Map<string, string>()
    let selectedAny = false

    reopening = true
    try {
      for (let index = 0; index < entry.items.length; index++) {
        if (opts.closedTabs.generation() !== startGeneration)
          return selectedAny

        const item = entry.items[index]!
        const select = !selectedAny

        if (item.kind === 'draft') {
          const snapshot = structuredClone(item.draft)
          const draftFiles = attachments.get(snapshot.id)
          if (draftFiles && draftFiles.length > 0)
            setAttachments(draftAttachmentKey(snapshot.id), draftFiles)
          if (!isLiveTile(workspaceId, snapshot.tileId)) {
            const fallback = fallbackTileId(workspaceId)
            if (!fallback)
              continue
            snapshot.tileId = fallback
            delete snapshot.leftId
            delete snapshot.rightId
          }
          opts.drafts.restoreDraft(snapshot, true)
          focusTile(opts.layoutStore, opts.floatingWindowStore, snapshot.tileId, workspaceId)
          selectedAny = true
          continue
        }

        if (item.kind === 'subagent') {
          const result = await openSubagentTab(opts.openSubagentDeps, {
            childAgentId: item.childAgentId,
            ...(item.parentAgentId
              ? { parentAgentId: item.parentAgentId }
              : {}),
            ...(item.rootAgentId
              ? { rootAgentId: item.rootAgentId }
              : {}),
            ...(item.title
              ? { title: item.title }
              : {}),
          })
          if (result !== 'no-tile')
            selectedAny = true
          continue
        }

        const resolvedTileId = isLiveTile(workspaceId, item.tileId)
          ? item.tileId
          : undefined
        const parentTabId = 'parentTabId' in item
          ? resolveParentTabId(workspaceId, item.parentTabId, remappedIds)
          : undefined

        if (item.kind === 'agent' && !item.resumeSessionId) {
          const openWorkingDir = item.scratch && !item.workingDir
            ? ''
            : item.workingDir
          const opened = opts.launcher.open(
            'agent',
            {
              workspaceId,
              workerId: item.workerId,
              workingDir: openWorkingDir,
              provider: item.agentProvider,
              ...(parentTabId
                ? { parentTabId }
                : {}),
            },
            resolvedTileId,
          )
          if (opened) {
            const patch: Partial<AgentDraftForm> = {
              lastProvider: item.agentProvider,
              ...(item.options && Object.keys(item.options).length > 0
                ? {
                    options: { ...item.options },
                  }
                : {}),
              ...(item.title
                ? { title: item.title, generatedTitle: false }
                : {}),
            }
            if (item.scratch && item.workingDir) {
              patch.scratch = false
              patch.directoryChoice = 'retained'
              patch.additionalDirs = []
            }
            else if (item.scratch) {
              patch.workingDir = ''
              patch.directoryChoice = 'selected'
              patch.scratch = true
              patch.additionalDirs = []
            }
            else if (item.additionalDirs && item.additionalDirs.length > 0) {
              patch.additionalDirs = [...item.additionalDirs]
            }
            opts.drafts.editForm(opened.id, 'agent', patch, false)
            selectedAny = true
          }
          continue
        }

        // Deduplicate File, Artifact, and Artifacts Library against open tabs before creating.
        if (item.kind === 'file') {
          const existing = opts.view.forWorkspace(workspaceId).find(
            (tab): tab is FileTab => tab.type === TabType.FILE
              && tab.workerId === item.workerId
              && tab.filePath === item.filePath
              && (tab.parentTabId ?? '') === (parentTabId ?? ''),
          )
          if (existing) {
            focusExistingTab(existing, select)
            selectedAny = true
            continue
          }
        }
        else if (item.kind === 'artifact') {
          const existing = opts.view.forWorkspace(workspaceId).find(
            (tab): tab is ArtifactTab => tab.type === TabType.ARTIFACT
              && tab.workerId === item.workerId
              && tab.artifactAddress?.ref?.artifactId === item.artifactId
              && tab.artifactAddress?.ref?.revisionId === item.revisionId
              && (tab.parentTabId ?? '') === (parentTabId ?? ''),
          )
          if (existing) {
            focusExistingTab(
              existing,
              select,
              item.artifactViewMode !== undefined
                ? { artifactViewMode: item.artifactViewMode }
                : undefined,
            )
            selectedAny = true
            continue
          }
        }
        else if (item.kind === 'artifacts') {
          const existing = opts.view.forWorkspace(workspaceId).find(
            tab => tab.type === TabType.ARTIFACTS,
          )
          if (existing) {
            focusExistingTab(existing, select)
            selectedAny = true
            continue
          }
        }

        const retryKey = `reopen:${entry.id}:${item.originalTabId}`
        let capturedError: unknown
        const onError = (error: unknown) => {
          capturedError = error
        }
        const onObserved = (tab?: Tab) => {
          if (tab)
            remappedIds.set(item.originalTabId, tab.id)
        }

        let ok = false
        switch (item.kind) {
          case 'terminal': {
            ok = await opts.creation.openTerminal({
              workspaceId,
              workerId: item.workerId,
              retryKey,
              ...(resolvedTileId
                ? { tileId: resolvedTileId }
                : {}),
              ...(parentTabId
                ? { parentTabId }
                : {}),
              select,
              onObserved,
              onError,
              request: {
                workingDir: item.workingDir,
                shell: item.shell,
                shellStartDir: item.shellStartDir,
                title: item.title,
                cols: DEFAULT_TERMINAL_COLS,
                rows: DEFAULT_TERMINAL_ROWS,
              },
            })
            break
          }
          case 'agent': {
            const options = item.options && Object.keys(item.options).length > 0
              ? { ...item.options }
              : openAgentRequestOptions(item.agentProvider).options
            const additionalDirs = item.additionalDirs?.length && opts.supportsAdditionalDirsOnResume(item.workerId, item.agentProvider)
              ? [...item.additionalDirs]
              : undefined
            ok = await opts.creation.openAgent({
              workspaceId,
              workerId: item.workerId,
              retryKey,
              ...(resolvedTileId
                ? { tileId: resolvedTileId }
                : {}),
              ...(parentTabId
                ? { parentTabId }
                : {}),
              select,
              onObserved,
              onError,
              request: {
                agentProvider: item.agentProvider,
                workingDir: item.workingDir,
                title: item.title,
                ...(options
                  ? { options }
                  : {}),
                ...(additionalDirs
                  ? { additionalDirs }
                  : {}),
                sessionSource: { case: 'resumeSessionId', value: item.resumeSessionId! },
              },
            })
            break
          }
          case 'browser': {
            ok = await opts.creation.registerPayload({
              workspaceId,
              workerId: item.workerId,
              retryKey,
              ...(resolvedTileId
                ? { tileId: resolvedTileId }
                : {}),
              ...(parentTabId
                ? { parentTabId }
                : {}),
              select,
              onObserved,
              onError,
              request: {
                payload: browserTabPayload({
                  url: item.url,
                  workingDir: item.workingDir,
                  boundAgentId: '',
                  networkWorkerId: item.networkWorkerId,
                }),
              },
            })
            break
          }
          case 'file': {
            const presentation: MessageInitShape<typeof TabPresentationSchema> = {
              ...(item.fileViewMode !== undefined
                ? {
                    fileViewMode: encodeFileViewMode(item.fileViewMode),
                  }
                : {}),
              ...(item.fileDiffBase !== undefined
                ? { fileDiffBase: item.fileDiffBase }
                : {}),
              ...(item.displayMode !== undefined
                ? {
                    displayMode: encodeDisplayMode(item.displayMode),
                  }
                : {}),
            }
            ok = await opts.creation.registerPayload({
              workspaceId,
              workerId: item.workerId,
              retryKey,
              ...(resolvedTileId
                ? { tileId: resolvedTileId }
                : {}),
              ...(parentTabId
                ? { parentTabId }
                : {}),
              ...(item.fileOpenSource !== undefined
                ? { fileOpenSource: item.fileOpenSource }
                : {}),
              ...(Object.keys(presentation).length > 0
                ? { presentation }
                : {}),
              select,
              onObserved,
              onError,
              request: {
                payload: fileTabPayload(item.filePath, item.workingDir),
              },
            })
            break
          }
          case 'image': {
            ok = await opts.creation.registerPayload({
              workspaceId,
              workerId: item.workerId,
              retryKey,
              ...(resolvedTileId
                ? { tileId: resolvedTileId }
                : {}),
              ...(parentTabId
                ? { parentTabId }
                : {}),
              select,
              onObserved,
              onError,
              request: {
                payload: imageTabPayload({
                  agentId: item.imageAgentId,
                  seq: BigInt(item.imageSeq),
                  imageIndex: item.imageIndex,
                  title: item.title,
                }),
              },
            })
            break
          }
          case 'artifact': {
            const libraryAddress = create(ArtifactAddressSchema, {
              ref: { artifactId: item.artifactId, revisionId: item.revisionId },
              source: {
                reference: { case: 'library', value: true },
              },
            })
            ok = await opts.creation.registerPayload({
              workspaceId,
              workerId: item.workerId,
              retryKey,
              ...(resolvedTileId
                ? { tileId: resolvedTileId }
                : {}),
              ...(parentTabId
                ? { parentTabId }
                : {}),
              select,
              onObserved,
              onError,
              onCommitted: (publication, isCurrent) => {
                const newTabId = publication.tab?.tabId
                if (!isCurrent() || !newTabId)
                  return
                const modePatch = item.artifactViewMode !== undefined
                  ? { artifactViewMode: item.artifactViewMode }
                  : undefined
                if (!opts.metadata.get(newTabId)?.artifactAddress) {
                  opts.metadata.patch(newTabId, {
                    ...modePatch,
                    hydrated: true,
                    artifactAddress: create(ArtifactAddressSchema, {
                      ref: { artifactId: item.artifactId, revisionId: item.revisionId },
                      source: {
                        reference: { case: 'tabId', value: newTabId },
                      },
                    }),
                  })
                  return
                }
                if (modePatch)
                  opts.metadata.patch(newTabId, modePatch)
              },
              request: {
                payload: artifactTabPayload(libraryAddress),
              },
            })
            break
          }
          case 'artifacts': {
            ok = await opts.creation.registerPayload({
              workspaceId,
              workerId: item.workerId,
              retryKey,
              ...(resolvedTileId
                ? { tileId: resolvedTileId }
                : {}),
              select,
              onObserved,
              onError,
              request: {
                payload: artifactLibraryTabPayload(item.workingDir),
              },
            })
            break
          }
        }

        if (opts.closedTabs.generation() !== startGeneration)
          return selectedAny

        if (ok) {
          selectedAny = true
          continue
        }

        if (capturedError !== undefined && isRetryableCreationError(capturedError)) {
          showWarnToast('Cannot reopen tab', capturedError)
          const remaining = remapRemainingItems(entry.items.slice(index), remappedIds)
          opts.closedTabs.pushBack({ ...entry, items: remaining }, attachments)
          return selectedAny
        }

        if (capturedError !== undefined)
          showWarnToast('Cannot reopen tab', capturedError)
      }
      return selectedAny
    }
    finally {
      reopening = false
    }
  }

  const reopenLast = (workspaceId?: string | null): Promise<boolean> => {
    const wsId = resolveWorkspaceId(workspaceId)
    if (!wsId)
      return Promise.resolve(false)
    return executeReopen(wsId)
  }

  const reopenEntry = (workspaceId: string, entryId: string): Promise<boolean> => {
    if (!workspaceId || !entryId)
      return Promise.resolve(false)
    return executeReopen(workspaceId, entryId)
  }

  const showCloseUndoToast = (workspaceId: string, entry: ClosedTabEntry) => {
    dismissUndoToast()
    const slot = {
      entryId: entry.id,
      dismiss: () => {},
    }
    activeToast = slot
    slot.dismiss = showInfoToast(
      `Closed ${entry.label}`,
      {
        label: 'Undo',
        run: () => {
          void reopenEntry(workspaceId, entry.id)
        },
      },
      {
        durationMs: UNDO_TOAST_MS,
        onDismiss: () => {
          if (activeToast === slot)
            activeToast = null
        },
      },
    )
  }

  const recordClosedDraft = (draft: DraftTab, attachments: readonly FileAttachment[]) => {
    if (!draft.workspaceId)
      return
    const label = draftTabLabel(draft)
    const attachmentMap: ClosedTabAttachmentMap | undefined = attachments.length > 0
      ? new Map([
          [
            draft.id,
            [...attachments],
          ],
        ])
      : undefined
    const entry = opts.closedTabs.push({
      workspaceId: draft.workspaceId,
      label,
      items: [
        { kind: 'draft', label, draft },
      ],
      attachments: attachmentMap,
    })
    if (entry)
      showCloseUndoToast(draft.workspaceId, entry)
  }

  const recordClosedItems = (workspaceId: string, items: readonly ClosedTabItem[], options: RecordClosedItemsOpts) => {
    if (!workspaceId || items.length === 0)
      return
    const label = options.label ?? (items.length === 1
      ? items[0]!.label
      : `${items.length} tabs`)
    const entry = opts.closedTabs.push({
      workspaceId,
      label,
      items: [...items],
    })
    if (entry && options.showUndoToast)
      showCloseUndoToast(workspaceId, entry)
  }

  return {
    recordClosedDraft,
    recordClosedItems,
    canReopen,
    lastClosedLabel,
    reopenLast,
    reopenEntry,
    dismissUndoToast,
  }
}

export type ClosedTabReopener = ReturnType<typeof useClosedTabReopen>
