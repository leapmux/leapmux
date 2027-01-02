import type { DraftTab } from './draftTabs.store'
import type {
  ArtifactViewMode,
  FileDiffBase,
  FileDisplayMode,
  FileOpenSource,
  FileViewMode,
  Tab,
} from './tab.types'
import type { TabMetadata } from './tabMetadata.store'
import type { FileAttachment } from '~/components/chat/attachments'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'
import { createSignal } from 'solid-js'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { assertNever } from '~/lib/assertNever'
import { generateId } from '~/lib/sync/id'
import { isSubagentTab, tabDisplayLabel } from './tab.helpers'
import { isFileDisplayMode, isValidAgentProvider } from './tab.types'

/** Maximum number of closed-tab entries retained per workspace. */
export const MAX_CLOSED_TABS_PER_WORKSPACE = 20

/** Upper bound for signed 64-bit sequence numbers (matches proto int64). */
export const MAX_INT64 = 9223372036854775807n

export type ClosedTabItem
  = | {
    kind: 'draft'
    label: string
    draft: DraftTab
    /** Session-local binary attachments; excluded from IndexedDB serialization. */
    attachments?: FileAttachment[] | undefined
  }
  | {
    kind: 'agent'
    originalTabId: string
    label: string
    workerId: string
    workingDir: string
    agentProvider: AgentProvider
    title: string
    resumeSessionId?: string | undefined
    options?: Record<string, string> | undefined
    additionalDirs?: string[] | undefined
    scratch?: boolean | undefined
    roleId?: string | undefined
    withoutWorkspaceMemory?: boolean | undefined
    parentTabId?: string | undefined
    tileId?: string | undefined
  }
  | {
    kind: 'subagent'
    originalTabId: string
    label: string
    childAgentId: string
    parentAgentId?: string | undefined
    rootAgentId?: string | undefined
    title?: string | undefined
  }
  | {
    kind: 'terminal'
    originalTabId: string
    label: string
    workerId: string
    workingDir: string
    shell: string
    shellStartDir: string
    title: string
    parentTabId?: string | undefined
    tileId?: string | undefined
  }
  | {
    kind: 'browser'
    originalTabId: string
    label: string
    workerId: string
    workingDir: string
    url: string
    networkWorkerId: string
    profileId?: string
    parentTabId?: string | undefined
    tileId?: string | undefined
  }
  | {
    kind: 'computer'
    originalTabId: string
    label: string
    workerId: string
    mode?: ComputerSessionMode | undefined
    displayId?: string | undefined
    parentTabId?: string | undefined
    tileId?: string | undefined
  }
  | {
    kind: 'file'
    originalTabId: string
    label: string
    workerId: string
    workingDir: string
    filePath: string
    fileViewMode?: FileViewMode | undefined
    fileDiffBase?: FileDiffBase | undefined
    displayMode?: FileDisplayMode | undefined
    fileOpenSource?: FileOpenSource | undefined
    /** The base branch when the tab opened first. */
    fileBaseRef?: string | undefined
    parentTabId?: string | undefined
    tileId?: string | undefined
  }
  | {
    kind: 'image'
    originalTabId: string
    label: string
    workerId: string
    title: string
    imageAgentId: string
    imageSeq: string
    imageIndex: number
    parentTabId?: string | undefined
    tileId?: string | undefined
  }
  | {
    kind: 'artifact'
    originalTabId: string
    label: string
    workerId: string
    artifactId: string
    revisionId: string
    artifactViewMode?: ArtifactViewMode | undefined
    parentTabId?: string | undefined
    tileId?: string | undefined
  }
  | {
    kind: 'artifactGroup'
    originalTabId: string
    label: string
    workerId: string
    groupId: string
    parentTabId?: string | undefined
    tileId?: string | undefined
  }
  | {
    kind: 'artifacts'
    originalTabId: string
    label: string
    workerId: string
    workingDir: string
    tileId?: string | undefined
  }
  | {
    kind: 'automation' | 'previousAttempt'
    targetId: string
    originalTabId: string
    label: string
    workerId: string
    tileId?: string | undefined
  }
  | {
    kind: 'usage' | 'sideChats' | 'memory' | 'search' | 'overview'
    originalTabId: string
    label: string
    workerId: string
    workingDir: string
    tileId?: string | undefined
  }

export interface ClosedTabEntry {
  id: string
  workspaceId: string
  closedAt: number
  label: string
  items: ClosedTabItem[]
}

export interface PushClosedTabInput {
  workspaceId: string
  label: string
  items: ClosedTabItem[]
  closedAt?: number | undefined
  id?: string | undefined
}

function optionalNonEmpty(value: string | undefined): string | undefined {
  return value || undefined
}

/**
 * Order a set of closing tabs so parents appear before their children.
 * Preserves relative input order among peers and breaks any cycle safely.
 */
export function orderClosedTabsForRestore(tabs: readonly Tab[]): Tab[] {
  if (tabs.length <= 1)
    return [...tabs]
  const byId = new Map<string, Tab>()
  for (const tab of tabs)
    byId.set(tab.id, tab)

  const visited = new Set<string>()
  const visiting = new Set<string>()
  const ordered: Tab[] = []

  const visit = (tab: Tab) => {
    if (visited.has(tab.id) || visiting.has(tab.id))
      return
    visiting.add(tab.id)
    const parentId = tab.parentTabId
    if (parentId) {
      const parent = byId.get(parentId)
      if (parent && !visiting.has(parent.id))
        visit(parent)
    }
    visiting.delete(tab.id)
    visited.add(tab.id)
    ordered.push(tab)
  }

  for (const tab of tabs)
    visit(tab)
  return ordered
}

/**
 * Convert a live tab and its metadata snapshot into a reopenable `ClosedTabItem`.
 * Returns `undefined` for non-reconstructable tabs (offline browsers, tabs missing
 * required identifiers, or invalid image references).
 */
export function closedTabItemFromTab(tab: Tab, meta?: TabMetadata): ClosedTabItem | undefined {
  const label = tabDisplayLabel(tab)
  const parentTabId = optionalNonEmpty(tab.parentTabId)
  const tileId = optionalNonEmpty(tab.tileId)

  switch (tab.type) {
    case TabType.AGENT: {
      if (isSubagentTab(tab)) {
        const parentAgentId = optionalNonEmpty(tab.parentAgentId)
        const rootAgentId = optionalNonEmpty(tab.rootAgentId ?? tab.nativeRootAgentId)
        return {
          kind: 'subagent',
          originalTabId: tab.id,
          label,
          childAgentId: tab.id,
          ...(parentAgentId
            ? { parentAgentId }
            : {}),
          ...(rootAgentId
            ? { rootAgentId }
            : {}),
          ...(tab.title
            ? { title: tab.title }
            : {}),
        }
      }
      if (!tab.workerId || !isValidAgentProvider(tab.agentProvider))
        return undefined
      const resumeSessionId = optionalNonEmpty(tab.resumeHandle) ?? optionalNonEmpty(tab.agentSessionId)
      const options = tab.optionValues && Object.keys(tab.optionValues).length > 0
        ? { ...tab.optionValues }
        : undefined
      const additionalDirs = tab.additionalDirs && tab.additionalDirs.length > 0
        ? [...tab.additionalDirs]
        : undefined
      const scratch = tab.scratchId
        ? true
        : undefined
      return {
        kind: 'agent',
        originalTabId: tab.id,
        label,
        workerId: tab.workerId,
        workingDir: tab.workingDir ?? '',
        agentProvider: tab.agentProvider,
        title: tab.title ?? '',
        ...(resumeSessionId
          ? { resumeSessionId }
          : {}),
        ...(options
          ? { options }
          : {}),
        ...(additionalDirs
          ? { additionalDirs }
          : {}),
        ...(scratch
          ? { scratch }
          : {}),
        ...(tab.roleId && { roleId: tab.roleId }),
        ...(tab.withoutWorkspaceMemory && { withoutWorkspaceMemory: true }),
        ...(parentTabId
          ? { parentTabId }
          : {}),
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    case TabType.TERMINAL: {
      if (!tab.workerId)
        return undefined
      return {
        kind: 'terminal',
        originalTabId: tab.id,
        label,
        workerId: tab.workerId,
        workingDir: tab.workingDir ?? '',
        shell: tab.shell ?? '',
        shellStartDir: tab.shellStartDir ?? '',
        title: tab.title ?? '',
        ...(parentTabId
          ? { parentTabId }
          : {}),
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    case TabType.BROWSER: {
      if (tab.offline === true || !tab.workerId)
        return undefined
      const networkWorkerId = tab.networkWorkerId && tab.networkWorkerId !== tab.workerId
        ? tab.networkWorkerId
        : ''
      return {
        kind: 'browser',
        originalTabId: tab.id,
        label,
        workerId: tab.workerId,
        workingDir: tab.workingDir ?? '',
        url: tab.url || 'about:blank',
        networkWorkerId,
        ...(tab.profileId ? { profileId: tab.profileId } : {}),
        ...(parentTabId
          ? { parentTabId }
          : {}),
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    case TabType.COMPUTER: {
      if (!tab.workerId)
        return undefined
      return {
        kind: 'computer',
        originalTabId: tab.id,
        label,
        workerId: tab.workerId,
        ...(tab.mode !== undefined
          ? { mode: tab.mode }
          : {}),
        ...(tab.displayId
          ? { displayId: tab.displayId }
          : {}),
        ...(parentTabId
          ? { parentTabId }
          : {}),
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    case TabType.FILE: {
      if (!tab.workerId || !tab.filePath)
        return undefined
      const displayMode = isFileDisplayMode(tab.displayMode)
        ? tab.displayMode
        : undefined
      return {
        kind: 'file',
        originalTabId: tab.id,
        label,
        workerId: tab.workerId,
        workingDir: tab.workingDir ?? '',
        filePath: tab.filePath,
        ...(tab.fileViewMode
          ? { fileViewMode: tab.fileViewMode }
          : {}),
        ...(tab.fileDiffBase
          ? { fileDiffBase: tab.fileDiffBase }
          : {}),
        ...(displayMode
          ? { displayMode }
          : {}),
        ...(tab.fileOpenSource
          ? { fileOpenSource: tab.fileOpenSource }
          : {}),
        ...(tab.fileBaseRef
          ? { fileBaseRef: tab.fileBaseRef }
          : {}),
        ...(parentTabId
          ? { parentTabId }
          : {}),
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    case TabType.IMAGE: {
      if (
        !tab.workerId
        || !tab.imageAgentId
        || tab.imageSeq === undefined
        || tab.imageSeq <= 0n
        || tab.imageSeq > MAX_INT64
        || tab.imageIndex === undefined
        || !Number.isInteger(tab.imageIndex)
        || tab.imageIndex < 0
      ) {
        return undefined
      }
      return {
        kind: 'image',
        originalTabId: tab.id,
        label,
        workerId: tab.workerId,
        title: tab.title ?? '',
        imageAgentId: tab.imageAgentId,
        imageSeq: tab.imageSeq.toString(),
        imageIndex: tab.imageIndex,
        ...(parentTabId
          ? { parentTabId }
          : {}),
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    case TabType.ARTIFACT: {
      const artifactId = tab.artifactAddress?.ref?.artifactId
      const revisionId = tab.artifactAddress?.ref?.revisionId
      if (!tab.workerId || !artifactId || !revisionId)
        return undefined
      const artifactViewMode = tab.artifactViewMode ?? meta?.artifactViewMode
      return {
        kind: 'artifact',
        originalTabId: tab.id,
        label,
        workerId: tab.workerId,
        artifactId,
        revisionId,
        ...(artifactViewMode
          ? { artifactViewMode }
          : {}),
        ...(parentTabId
          ? { parentTabId }
          : {}),
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    case TabType.ARTIFACT_GROUP: {
      const groupId = tab.artifactGroupAddress?.ref?.groupId
      if (!tab.workerId || !groupId)
        return undefined
      return {
        kind: 'artifactGroup',
        originalTabId: tab.id,
        label,
        workerId: tab.workerId,
        groupId,
        ...(parentTabId
          ? { parentTabId }
          : {}),
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    case TabType.ARTIFACTS: {
      if (!tab.workerId)
        return undefined
      return {
        kind: 'artifacts',
        originalTabId: tab.id,
        label,
        workerId: tab.workerId,
        workingDir: tab.workingDir ?? '',
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    case TabType.USAGE: {
      if (!tab.workerId)
        return undefined
      return {
        kind: 'usage',
        originalTabId: tab.id,
        label,
        workerId: tab.workerId,
        workingDir: tab.workingDir ?? '',
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    case TabType.PREVIOUS_ATTEMPT:
    case TabType.AUTOMATION: {
      const targetId = tab.type === TabType.AUTOMATION ? tab.automationId : tab.attemptAgentId
      if (!targetId || !tab.workerId)
        return undefined
      return {
        kind: tab.type === TabType.AUTOMATION ? 'automation' : 'previousAttempt',
        targetId,
        originalTabId: tab.id,
        label,
        workerId: tab.workerId,
        tileId,
      }
    }
    case TabType.MEMORY:
    case TabType.SEARCH:
    case TabType.OVERVIEW:
    case TabType.SIDE_CHATS: {
      if (!tab.workerId)
        return undefined
      return {
        kind: ({
          [TabType.MEMORY]: 'memory',
          [TabType.SEARCH]: 'search',
          [TabType.OVERVIEW]: 'overview',
          [TabType.SIDE_CHATS]: 'sideChats',
        } as const)[tab.type],
        originalTabId: tab.id,
        label,
        workerId: tab.workerId,
        workingDir: tab.workingDir ?? '',
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    default:
      return assertNever(tab)
  }
}

export function createClosedTabStore() {
  const [byWorkspace, setByWorkspace] = createSignal<Record<string, ClosedTabEntry[]>>({})
  const [generation, setGeneration] = createSignal(0)

  const appendWithCap = (workspaceId: string, entry: ClosedTabEntry) => {
    setByWorkspace((prev) => {
      const existing = prev[workspaceId] ?? []
      const combined = [
        ...existing,
        entry,
      ]
      return {
        ...prev,
        [workspaceId]: combined.length > MAX_CLOSED_TABS_PER_WORKSPACE
          ? combined.slice(-MAX_CLOSED_TABS_PER_WORKSPACE)
          : combined,
      }
    })
  }

  const peek = (workspaceId: string): ClosedTabEntry | undefined => {
    const list = byWorkspace()[workspaceId]
    return list && list.length > 0
      ? list[list.length - 1]
      : undefined
  }

  const push = (input: PushClosedTabInput): ClosedTabEntry | undefined => {
    if (!input.workspaceId || input.items.length === 0)
      return undefined
    const entry: ClosedTabEntry = {
      id: input.id ?? generateId(),
      workspaceId: input.workspaceId,
      closedAt: input.closedAt ?? Date.now(),
      label: input.label,
      items: input.items,
    }
    appendWithCap(input.workspaceId, entry)
    return entry
  }

  const removeById = (workspaceId: string, entryId: string): ClosedTabEntry | undefined => {
    const current = byWorkspace()[workspaceId]
    if (!current || current.length === 0)
      return undefined
    const entry = current.find(candidate => candidate.id === entryId)
    if (!entry)
      return undefined
    setByWorkspace((prev) => {
      const list = prev[workspaceId]
      if (!list)
        return prev
      const nextList = list.filter(item => item.id !== entryId)
      const next = { ...prev }
      if (nextList.length === 0)
        delete next[workspaceId]
      else
        next[workspaceId] = nextList
      return next
    })
    return entry
  }

  return {
    generation,

    workspaceIds(): string[] {
      const map = byWorkspace()
      const ids: string[] = []
      for (const [wsId, list] of Object.entries(map)) {
        if (list.length > 0)
          ids.push(wsId)
      }
      return ids
    },

    forWorkspace(workspaceId: string): readonly ClosedTabEntry[] {
      return byWorkspace()[workspaceId] ?? []
    },

    peek,

    count(workspaceId: string): number {
      return byWorkspace()[workspaceId]?.length ?? 0
    },

    hasClosedTabs(workspaceId: string): boolean {
      return (byWorkspace()[workspaceId]?.length ?? 0) > 0
    },

    push,

    pop(workspaceId: string): ClosedTabEntry | undefined {
      const top = peek(workspaceId)
      return top
        ? removeById(workspaceId, top.id)
        : undefined
    },

    removeById,

    pushBack(entry: ClosedTabEntry): void {
      push(entry)
    },

    deleteWorkspace(workspaceId: string): void {
      setByWorkspace((prev) => {
        if (!(workspaceId in prev))
          return prev
        const next = { ...prev }
        delete next[workspaceId]
        return next
      })
    },

    clearAccount(): void {
      setByWorkspace({})
      setGeneration(g => g + 1)
    },

    exportPersisted(): Record<string, ClosedTabEntry[]> {
      return byWorkspace()
    },

    hydratePersisted(persisted: Record<string, ClosedTabEntry[]>): void {
      setByWorkspace((current) => {
        const merged: Record<string, ClosedTabEntry[]> = { ...current }
        for (const [wsId, persistedList] of Object.entries(persisted)) {
          if (!wsId || persistedList.length === 0)
            continue
          const inSession = current[wsId] ?? []
          const inSessionIds = new Set(inSession.map(e => e.id))
          const older: ClosedTabEntry[] = []
          const seenOlder = new Set<string>()
          for (const entry of persistedList) {
            if (inSessionIds.has(entry.id) || seenOlder.has(entry.id))
              continue
            seenOlder.add(entry.id)
            older.push(entry)
          }
          const combined = [
            ...older,
            ...inSession,
          ]
          const capped = combined.length > MAX_CLOSED_TABS_PER_WORKSPACE
            ? combined.slice(-MAX_CLOSED_TABS_PER_WORKSPACE)
            : combined
          if (capped.length > 0)
            merged[wsId] = capped
        }
        return merged
      })
    },
  }
}

export type ClosedTabStore = ReturnType<typeof createClosedTabStore>
