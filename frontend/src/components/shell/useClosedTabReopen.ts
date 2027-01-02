import type { MessageInitShape } from '@bufbuild/protobuf'
import type { NewTabTarget } from './AppShellDialogs'
import type { OpenSubagentTabDeps } from './openSubagentTab'
import type { TabCreationCoordinator, TabCreationOrigin } from './useTabCreation'
import type { FileAttachment } from '~/components/chat/attachments'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { TabPresentationSchema } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import type { ClosedTabEntry, ClosedTabItem, ClosedTabStore } from '~/stores/closedTabs.store'
import type { AgentDraftForm, DraftTab, DraftTabStore, LaunchMode } from '~/stores/draftTabs.store'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { ArtifactTab, FileTab, ImageTab, Tab } from '~/stores/tab.types'
import type { TabMetadata, TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { create } from '@bufbuild/protobuf'
import { ConnectError } from '@connectrpc/connect'
import { batch, createEffect, on, onCleanup } from 'solid-js'
import { artifactGroupAddress } from '~/components/artifacts/artifactGroupData'
import { draftAttachmentKey, setAttachments } from '~/components/chat/attachments'
import { openAgentRequestOptions } from '~/components/chat/providers/registry'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { isRepositoryRole } from '~/components/memory/roleMenu'
import { RoleAgentSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { artifactGroupTabPayload, artifactLibraryTabPayload, artifactTabPayload, automationTabPayload, browserTabPayload, computerTabPayload, fileTabPayload, imageTabPayload, previousAttemptTabPayload, sideChatsTabPayload, usageTabPayload, utilityTabPayload } from '~/lib/tabPayload'
import { DEFAULT_TERMINAL_COLS, DEFAULT_TERMINAL_ROWS } from '~/lib/terminal'
import { draftTabLabel } from '~/stores/draftTabs.store'
import { canParentTab } from '~/stores/tab.types'
import { emitSetTabPresentation } from '~/stores/tabOps'
import { encodeArtifactViewMode, encodeDisplayMode, encodeFileDiffBase, encodeFileViewMode } from '~/stores/tabPresentation'
import { openSubagentTab } from './openSubagentTab'
import { focusTile } from './tileLifecycle'
import { normalizedFilePath, patchCommittedArtifactGroupMetadata, patchCommittedArtifactMetadata } from './usePayloadTabOpen'
import { isDefinitiveTabCreationError } from './useTabCreation'

const UNDO_TOAST_MS = 5000

/** The tabs that exist once in a workspace. */
const WORKSPACE_TABS = {
  artifacts: { type: TabType.ARTIFACTS, payload: artifactLibraryTabPayload },
  memory: { type: TabType.MEMORY, payload: () => utilityTabPayload('memory') },
  overview: { type: TabType.OVERVIEW, payload: () => utilityTabPayload('overview') },
  usage: { type: TabType.USAGE, payload: usageTabPayload },
  sideChats: { type: TabType.SIDE_CHATS, payload: sideChatsTabPayload },
} as const

function isWorkspaceTab<Item extends { kind: string }>(item: Item): item is Extract<Item, { kind: keyof typeof WORKSPACE_TABS }> {
  return item.kind in WORKSPACE_TABS
}

export interface ClosedTabReopenLauncher {
  open: (
    mode?: LaunchMode,
    target?: NewTabTarget,
    tile?: string,
    openOpts?: { select?: boolean },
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
  /** Whether a role does not exist any more. False while nobody knows it. */
  isRoleGone: (roleId: string) => boolean
  /** Check whether a repository role still exists in `.leapmux/conf/roles.yaml` of `workingDir` on `workerId`. */
  hasRepositoryRole?: ((workerId: string, workingDir: string, roleId: string) => Promise<boolean>) | undefined
  openSubagentDeps: OpenSubagentTabDeps
  onAccountEnd: (fn: () => void) => () => void
}

interface RecordClosedItemsOpts {
  label?: string | undefined
  showUndoToast: boolean
}

type CreatableClosedTabItem = Exclude<ClosedTabItem, { kind: 'draft' | 'subagent' }>
type DraftClosedTabItem = Extract<ClosedTabItem, { kind: 'draft' }>
type SubagentClosedTabItem = Extract<ClosedTabItem, { kind: 'subagent' }>
type AgentClosedTabItem = Extract<ClosedTabItem, { kind: 'agent' }>

function isRetryableCreationError(error: unknown): boolean {
  return !isDefinitiveTabCreationError(error)
    && (error instanceof ChannelError || error instanceof ConnectError)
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
  const reopeningKeys = new Set<string>()

  const dismissUndoToast = () => {
    const current = activeToast
    if (!current)
      return
    activeToast = null
    current.dismiss()
  }

  const resetLifecycle = () => {
    reopeningKeys.clear()
    dismissUndoToast()
  }

  const stopAccountEnd = opts.onAccountEnd(resetLifecycle)
  const stopAccountChange = onStorageAccountChange(resetLifecycle)
  createEffect(on(opts.activeWorkspaceId, () => {
    dismissUndoToast()
  }, { defer: true }))
  onCleanup(() => {
    stopAccountEnd()
    stopAccountChange()
    resetLifecycle()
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

  const findSubagentOwner = (workspaceId: string, item: SubagentClosedTabItem) => {
    const wsTabs = opts.view.forWorkspace(workspaceId)
    const root = item.rootAgentId
      ? wsTabs.find(t => t.id === item.rootAgentId && t.type === TabType.AGENT)
      : undefined
    const parent = item.parentAgentId
      ? wsTabs.find(t => t.id === item.parentAgentId && t.type === TabType.AGENT)
      : undefined
    return root ?? parent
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
    let hasViableItem = false
    let hasOrphanedSubagent = false
    for (const item of entry.items) {
      if (item.kind === 'draft') {
        hasViableItem = true
        continue
      }
      if (item.kind === 'subagent') {
        const owner = findSubagentOwner(workspaceId, item)
        if (!owner) {
          hasOrphanedSubagent = true
          continue
        }
        if (owner.workerId && opts.workerOnlineState(owner.workerId) === false)
          return 'offline'
        hasViableItem = true
        continue
      }
      if (opts.workerOnlineState(item.workerId) === false)
        return 'offline'
      hasViableItem = true
    }
    if (!hasViableItem && hasOrphanedSubagent)
      return 'drop-subagent'
    return 'ok'
  }

  const restoreDraft = (workspaceId: string, item: DraftClosedTabItem, select: boolean): boolean => {
    const snapshot = structuredClone(item.draft)
    if (!isLiveTile(workspaceId, snapshot.tileId)) {
      const fallback = fallbackTileId(workspaceId)
      if (!fallback)
        return false
      snapshot.tileId = fallback
      delete snapshot.leftId
      delete snapshot.rightId
    }
    if (item.attachments && item.attachments.length > 0)
      setAttachments(draftAttachmentKey(snapshot.id), item.attachments)
    opts.drafts.restoreDraft(snapshot, select)
    if (select)
      focusTile(opts.layoutStore, opts.floatingWindowStore, snapshot.tileId, workspaceId)
    return true
  }

  const restoreSubagent = async (
    workspaceId: string,
    item: SubagentClosedTabItem,
  ): Promise<'restored' | 'skip' | 'retry'> => {
    if (!findSubagentOwner(workspaceId, item)) {
      showWarnToast('Cannot reopen subagent tab because its parent agent is closed.')
      return 'skip'
    }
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
    if (result === 'error')
      return 'retry'
    return result === 'no-tile'
      ? 'skip'
      : 'restored'
  }

  const restoreSessionlessAgent = (
    workspaceId: string,
    item: AgentClosedTabItem,
    resolvedTileId: string | undefined,
    parentTabId: string | undefined,
    select: boolean,
  ): boolean => {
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
      { select },
    )
    if (!opened)
      return false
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
      // The launcher shows a deleted role as none.
      ...(item.roleId && { roleId: item.roleId }),
      ...(item.withoutWorkspaceMemory && { withoutWorkspaceMemory: true }),
    }
    if (item.scratch && item.workingDir) {
      patch.directoryChoice = 'retained'
      patch.additionalDirs = []
    }
    else if (item.scratch) {
      patch.workingDir = ''
      patch.directoryChoice = 'selected'
      patch.additionalDirs = []
    }
    else if (item.additionalDirs && item.additionalDirs.length > 0) {
      patch.additionalDirs = [...item.additionalDirs]
    }
    opts.drafts.editForm(opened.id, 'agent', patch, false)
    opts.drafts.update(opened.id, { scratch: Boolean(item.scratch && !item.workingDir) })
    return true
  }

  const tryFocusDuplicatePayload = (
    workspaceId: string,
    item: CreatableClosedTabItem,
    parentTabId: string | undefined,
    select: boolean,
  ): boolean => {
    if (item.kind === 'file') {
      const targetPath = normalizedFilePath(item.filePath)
      const existing = opts.view.forWorkspace(workspaceId).find(
        (tab): tab is FileTab => tab.type === TabType.FILE
          && tab.workerId === item.workerId
          && Boolean(tab.filePath)
          && normalizedFilePath(tab.filePath!) === targetPath
          && (tab.parentTabId ?? '') === (parentTabId ?? ''),
      )
      if (!existing)
        return false
      focusExistingTab(existing, select)
      return true
    }
    if (item.kind === 'image') {
      const targetSeq = BigInt(item.imageSeq)
      const existing = opts.view.forWorkspace(workspaceId).find(
        (tab): tab is ImageTab => tab.type === TabType.IMAGE
          && tab.workerId === item.workerId
          && tab.imageAgentId === item.imageAgentId
          && tab.imageSeq === targetSeq
          && tab.imageIndex === item.imageIndex
          && (tab.parentTabId ?? '') === (parentTabId ?? ''),
      )
      if (!existing)
        return false
      focusExistingTab(existing, select)
      return true
    }
    if (item.kind === 'artifact') {
      const existing = opts.view.forWorkspace(workspaceId).find(
        (tab): tab is ArtifactTab => tab.type === TabType.ARTIFACT
          && tab.workerId === item.workerId
          && tab.artifactAddress?.ref?.artifactId === item.artifactId
          && tab.artifactAddress?.ref?.revisionId === item.revisionId
          && (tab.parentTabId ?? '') === (parentTabId ?? ''),
      )
      if (!existing)
        return false
      const mutatable = opts.isWorkspaceMutatable(workspaceId)
      if (item.artifactViewMode !== undefined && mutatable)
        emitSetTabPresentation(TabType.ARTIFACT, existing.id, { artifactViewMode: item.artifactViewMode })
      focusExistingTab(
        existing,
        select,
        !mutatable && item.artifactViewMode !== undefined
          ? { artifactViewMode: item.artifactViewMode }
          : undefined,
      )
      return true
    }
    if (item.kind === 'artifactGroup') {
      const existing = opts.view.forWorkspace(workspaceId).find(
        tab => tab.type === TabType.ARTIFACT_GROUP
          && tab.workerId === item.workerId
          && tab.artifactGroupAddress?.ref?.groupId === item.groupId
          && (tab.parentTabId ?? '') === (parentTabId ?? ''),
      )
      if (!existing)
        return false
      focusExistingTab(existing, select)
      return true
    }
    if (item.kind === 'automation' || item.kind === 'previousAttempt') {
      const existing = opts.view.forWorkspace(workspaceId).find(tab => tab.workerId === item.workerId
        && (item.kind === 'automation'
          ? tab.type === TabType.AUTOMATION && tab.automationId === item.targetId
          : tab.type === TabType.PREVIOUS_ATTEMPT && tab.attemptAgentId === item.targetId))
      if (!existing)
        return false
      focusExistingTab(existing, select)
      return true
    }
    if (isWorkspaceTab(item)) {
      const { type } = WORKSPACE_TABS[item.kind]
      const existing = opts.view.forWorkspace(workspaceId).find(tab => tab.type === type)
      if (!existing)
        return false
      focusExistingTab(existing, select)
      return true
    }
    return false
  }

  const restoreCreatedItem = async (
    workspaceId: string,
    entryId: string,
    item: CreatableClosedTabItem,
    resolvedTileId: string | undefined,
    parentTabId: string | undefined,
    select: boolean,
    remappedIds: Map<string, string>,
  ): Promise<{ ok: boolean, error?: unknown }> => {
    let capturedError: unknown
    const baseOrigin: TabCreationOrigin = {
      workspaceId,
      workerId: item.workerId,
      retryKey: `reopen:${entryId}:${item.originalTabId}`,
      ...(resolvedTileId
        ? { tileId: resolvedTileId }
        : {}),
      ...(parentTabId
        ? { parentTabId }
        : {}),
      select,
      onObserved: (tab?: Tab) => {
        if (tab)
          remappedIds.set(item.originalTabId, tab.id)
      },
      onError: (error: unknown) => {
        capturedError = error
      },
    }

    let ok = false
    switch (item.kind) {
      case 'terminal': {
        ok = await opts.creation.openTerminal({
          ...baseOrigin,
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
        let keepRole = Boolean(item.roleId && !opts.isRoleGone(item.roleId))
        if (keepRole && item.roleId && isRepositoryRole(item.roleId)) {
          if (item.scratch || !item.workingDir) {
            keepRole = false
          }
          else if (opts.hasRepositoryRole) {
            try {
              keepRole = await opts.hasRepositoryRole(item.workerId, item.workingDir, item.roleId)
            }
            catch {
              keepRole = false
            }
          }
        }
        ok = await opts.creation.openAgent({
          ...baseOrigin,
          request: {
            title: item.title,
            launch: {
              agentProvider: item.agentProvider,
              workingDir: item.workingDir,
              ...(options
                ? { options }
                : {}),
              ...(additionalDirs
                ? { additionalDirs }
                : {}),
              // The Worker refuses a role that somebody deleted meanwhile, and the agent matters more than its role.
              ...(keepRole && item.roleId && { roleId: item.roleId }),
              ...(item.withoutWorkspaceMemory && { withoutWorkspaceMemory: true }),
            },
            // A reopened tab sends an empty `role_agent`, so the role gives only its instructions and memory.
            ...(keepRole && item.roleId && { roleAgent: create(RoleAgentSchema) }),
            sessionSource: { case: 'resumeSessionId', value: item.resumeSessionId! },
            // The Worker gives the new agent the place of the closed one in its Automation run.
            reopenedAgentId: item.originalTabId,
          },
        })
        break
      }
      case 'browser': {
        ok = await opts.creation.registerPayload({
          ...baseOrigin,
          request: {
            payload: browserTabPayload({
              url: item.url,
              workingDir: item.workingDir,
              boundAgentId: '',
              networkWorkerId: item.networkWorkerId,
              ...(item.profileId ? { profileId: item.profileId } : {}),
            }),
          },
        })
        break
      }
      case 'computer': {
        ok = await opts.creation.registerPayload({
          ...baseOrigin,
          request: {
            payload: computerTabPayload({
              workerId: item.workerId,
              mode: item.mode ?? ComputerSessionMode.PHYSICAL,
              displayId: item.displayId ?? '',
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
            ? {
                fileDiffBase: encodeFileDiffBase(item.fileDiffBase),
              }
            : {}),
          ...(item.displayMode !== undefined
            ? {
                displayMode: encodeDisplayMode(item.displayMode),
              }
            : {}),
        }
        ok = await opts.creation.registerPayload({
          ...baseOrigin,
          ...(item.fileOpenSource !== undefined
            ? { fileOpenSource: item.fileOpenSource }
            : {}),
          ...(Object.keys(presentation).length > 0
            ? { presentation }
            : {}),
          request: {
            payload: fileTabPayload(item.filePath, item.workingDir, item.fileBaseRef),
          },
        })
        break
      }
      case 'image': {
        ok = await opts.creation.registerPayload({
          ...baseOrigin,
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
          ...baseOrigin,
          ...(item.artifactViewMode !== undefined
            ? {
                presentation: {
                  artifactViewMode: encodeArtifactViewMode(item.artifactViewMode),
                },
              }
            : {}),
          onCommitted: (publication, isCurrent) => {
            const newTabId = publication.tab?.tabId
            if (!isCurrent() || !newTabId)
              return
            patchCommittedArtifactMetadata(
              opts.metadata,
              newTabId,
              item.artifactId,
              item.revisionId,
              !opts.isWorkspaceMutatable(workspaceId) && item.artifactViewMode !== undefined
                ? { artifactViewMode: item.artifactViewMode }
                : undefined,
            )
          },
          request: {
            payload: artifactTabPayload(libraryAddress),
          },
        })
        break
      }
      case 'artifactGroup': {
        ok = await opts.creation.registerPayload({
          ...baseOrigin,
          onCommitted: (publication, isCurrent) => {
            const newTabId = publication.tab?.tabId
            if (isCurrent() && newTabId)
              patchCommittedArtifactGroupMetadata(opts.metadata, newTabId, item.groupId)
          },
          request: {
            payload: artifactGroupTabPayload(artifactGroupAddress(item.groupId, { case: 'library', value: true })),
          },
        })
        break
      }
      case 'search':
      case 'automation':
      case 'previousAttempt': {
        const payload = 'targetId' in item
          ? item.kind === 'automation'
            ? automationTabPayload(item.targetId)
            : previousAttemptTabPayload(item.targetId)
          : utilityTabPayload('search')
        ok = await opts.creation.registerPayload({ ...baseOrigin, request: { payload } })
        break
      }
      case 'memory':
      case 'overview':
      case 'artifacts':
      case 'usage':
      case 'sideChats': {
        ok = await opts.creation.registerPayload({
          ...baseOrigin,
          request: {
            payload: WORKSPACE_TABS[item.kind].payload(item.workingDir),
          },
        })
        break
      }
    }

    return capturedError !== undefined
      ? { ok, error: capturedError }
      : { ok }
  }

  const executeReopen = async (workspaceId: string, entryId?: string): Promise<boolean> => {
    const startGeneration = opts.closedTabs.generation()
    const reopenKey = `${startGeneration}:${workspaceId}`
    if (reopeningKeys.has(reopenKey))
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

    const entry = opts.closedTabs.removeById(workspaceId, peeked.id)
    if (!entry)
      return false
    if (activeToast?.entryId === entry.id)
      dismissUndoToast()

    const remappedIds = new Map<string, string>()
    let selectedAny = false

    reopeningKeys.add(reopenKey)
    try {
      for (let index = 0; index < entry.items.length; index++) {
        if (opts.closedTabs.generation() !== startGeneration)
          return selectedAny

        const item = entry.items[index]!
        const select = !selectedAny

        if (item.kind === 'draft') {
          if (restoreDraft(workspaceId, item, select))
            selectedAny = true
          continue
        }

        if (item.kind === 'subagent') {
          const outcome = await restoreSubagent(workspaceId, item)
          if (opts.closedTabs.generation() !== startGeneration)
            return selectedAny
          if (outcome === 'retry') {
            const remaining = remapRemainingItems(entry.items.slice(index), remappedIds)
            opts.closedTabs.pushBack({ ...entry, items: remaining })
            return selectedAny
          }
          if (outcome === 'restored')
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
          if (restoreSessionlessAgent(workspaceId, item, resolvedTileId, parentTabId, select))
            selectedAny = true
          continue
        }

        if (tryFocusDuplicatePayload(workspaceId, item, parentTabId, select)) {
          selectedAny = true
          continue
        }

        const { ok, error: capturedError } = await restoreCreatedItem(
          workspaceId,
          entry.id,
          item,
          resolvedTileId,
          parentTabId,
          select,
          remappedIds,
        )

        if (opts.closedTabs.generation() !== startGeneration)
          return selectedAny

        if (ok) {
          selectedAny = true
          continue
        }

        if (capturedError !== undefined && isRetryableCreationError(capturedError)) {
          showWarnToast('Cannot reopen tab', capturedError)
          const remaining = remapRemainingItems(entry.items.slice(index), remappedIds)
          opts.closedTabs.pushBack({ ...entry, items: remaining })
          return selectedAny
        }

        if (capturedError !== undefined)
          showWarnToast('Cannot reopen tab', capturedError)
      }
      return selectedAny
    }
    finally {
      reopeningKeys.delete(reopenKey)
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

  const showCloseUndoToast = (
    workspaceId: string,
    entry: ClosedTabEntry,
    toastOpts?: { message?: string | undefined, actionLabel?: string | undefined },
  ) => {
    dismissUndoToast()
    const slot = {
      entryId: entry.id,
      dismiss: () => {},
    }
    activeToast = slot
    slot.dismiss = showInfoToast(
      toastOpts?.message ?? `Closed ${entry.label}`,
      {
        label: toastOpts?.actionLabel ?? 'Undo',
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

  const dismissUndoToastForEntry = (entryId: string) => {
    if (activeToast?.entryId === entryId)
      dismissUndoToast()
  }

  const recordClosedDraft = (
    draft: DraftTab,
    attachments: readonly FileAttachment[],
    options?: {
      showUndoToast?: boolean
      toastMessage?: string
      toastActionLabel?: string
    },
  ) => {
    if (!draft.workspaceId)
      return
    const label = draftTabLabel(draft)
    const entry = opts.closedTabs.push({
      workspaceId: draft.workspaceId,
      label,
      items: [
        {
          kind: 'draft',
          label,
          draft,
          ...(attachments.length > 0
            ? {
                attachments: [...attachments],
              }
            : {}),
        },
      ],
    })
    if (entry && (options?.showUndoToast ?? true)) {
      showCloseUndoToast(draft.workspaceId, entry, {
        message: options?.toastMessage,
        actionLabel: options?.toastActionLabel,
      })
    }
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
    reopenLast,
    reopenEntry,
    dismissUndoToast,
    dismissUndoToastForEntry,
  }
}

export type ClosedTabReopener = ReturnType<typeof useClosedTabReopen>
