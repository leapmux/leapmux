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
import { createSignal } from 'solid-js'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { assertNever } from '~/lib/assertNever'
import { generateId } from '~/lib/crdt/ops'
import { isSubagentTab, tabDisplayLabel } from './tab.helpers'

/** Maximum number of closed-tab entries retained per workspace. */
export const MAX_CLOSED_TABS_PER_WORKSPACE = 20

const MAX_INT64 = 9223372036854775807n

export type ClosedTabItem
  = | {
    kind: 'draft'
    label: string
    draft: DraftTab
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
    kind: 'artifacts'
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

/** In-session binary attachments for closed draft items, keyed by draft ID. */
export type ClosedTabAttachmentMap = Map<string, FileAttachment[]>

export interface PoppedClosedTabEntry {
  entry: ClosedTabEntry
  attachments: ClosedTabAttachmentMap
}

export interface PushClosedTabInput {
  workspaceId: string
  label: string
  items: ClosedTabItem[]
  closedAt?: number | undefined
  id?: string | undefined
  attachments?: ClosedTabAttachmentMap | undefined
}

const VALID_FILE_DISPLAY_MODES = new Set<string>(['render', 'source', 'split'])

export function isFileDisplayMode(value: unknown): value is FileDisplayMode {
  return typeof value === 'string' && VALID_FILE_DISPLAY_MODES.has(value)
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
      if (!tab.workerId || tab.agentProvider === undefined)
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
      const artifactViewMode = meta?.artifactViewMode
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
    default:
      return assertNever(tab)
  }
}

export function createClosedTabStore() {
  const [byWorkspace, setByWorkspace] = createSignal<Record<string, ClosedTabEntry[]>>({})
  const [generation, setGeneration] = createSignal(0)
  const attachments: ClosedTabAttachmentMap = new Map()

  const storeEntryAttachments = (entry: ClosedTabEntry, incoming?: ClosedTabAttachmentMap) => {
    if (!incoming || incoming.size === 0)
      return
    for (const item of entry.items) {
      if (item.kind !== 'draft')
        continue
      const files = incoming.get(item.draft.id)
      if (files && files.length > 0)
        attachments.set(item.draft.id, [...files])
    }
  }

  const releaseEntryAttachments = (entry: ClosedTabEntry) => {
    for (const item of entry.items) {
      if (item.kind === 'draft')
        attachments.delete(item.draft.id)
    }
  }

  const takeEntryAttachments = (entry: ClosedTabEntry): ClosedTabAttachmentMap => {
    const taken: ClosedTabAttachmentMap = new Map()
    for (const item of entry.items) {
      if (item.kind !== 'draft')
        continue
      const files = attachments.get(item.draft.id)
      if (files && files.length > 0)
        taken.set(item.draft.id, files)
      attachments.delete(item.draft.id)
    }
    return taken
  }

  const appendWithCap = (workspaceId: string, entry: ClosedTabEntry, entryAttachments?: ClosedTabAttachmentMap) => {
    storeEntryAttachments(entry, entryAttachments)
    setByWorkspace((prev) => {
      const existing = prev[workspaceId] ?? []
      const combined = [...existing, entry]
      let nextList = combined
      if (combined.length > MAX_CLOSED_TABS_PER_WORKSPACE) {
        const overflow = combined.length - MAX_CLOSED_TABS_PER_WORKSPACE
        for (let i = 0; i < overflow; i++)
          releaseEntryAttachments(combined[i]!)
        nextList = combined.slice(overflow)
      }
      return {
        ...prev,
        [workspaceId]: nextList,
      }
    })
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

    peek(workspaceId: string): ClosedTabEntry | undefined {
      const list = byWorkspace()[workspaceId]
      return list && list.length > 0
        ? list[list.length - 1]
        : undefined
    },

    count(workspaceId: string): number {
      return byWorkspace()[workspaceId]?.length ?? 0
    },

    hasClosedTabs(workspaceId: string): boolean {
      return (byWorkspace()[workspaceId]?.length ?? 0) > 0
    },

    /** Read in-memory attachments retained for a closed draft (session-local). */
    attachmentsForDraft(draftId: string): readonly FileAttachment[] | undefined {
      return attachments.get(draftId)
    },

    push(input: PushClosedTabInput): ClosedTabEntry | undefined {
      if (!input.workspaceId || input.items.length === 0)
        return undefined
      const entry: ClosedTabEntry = {
        id: input.id ?? generateId(),
        workspaceId: input.workspaceId,
        closedAt: input.closedAt ?? Date.now(),
        label: input.label,
        items: input.items,
      }
      appendWithCap(input.workspaceId, entry, input.attachments)
      return entry
    },

    pop(workspaceId: string): PoppedClosedTabEntry | undefined {
      const current = byWorkspace()[workspaceId]
      if (!current || current.length === 0)
        return undefined
      const entry = current[current.length - 1]!
      const taken = takeEntryAttachments(entry)
      setByWorkspace((prev) => {
        const list = prev[workspaceId]
        if (!list || list.length === 0)
          return prev
        const nextList = list.slice(0, -1)
        const next = { ...prev }
        if (nextList.length === 0)
          delete next[workspaceId]
        else
          next[workspaceId] = nextList
        return next
      })
      return { entry, attachments: taken }
    },

    removeById(workspaceId: string, entryId: string): PoppedClosedTabEntry | undefined {
      const current = byWorkspace()[workspaceId]
      if (!current || current.length === 0)
        return undefined
      const index = current.findIndex(entry => entry.id === entryId)
      if (index === -1)
        return undefined
      const entry = current[index]!
      const taken = takeEntryAttachments(entry)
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
      return { entry, attachments: taken }
    },

    pushBack(entry: ClosedTabEntry, entryAttachments?: ClosedTabAttachmentMap): void {
      if (!entry.workspaceId || entry.items.length === 0)
        return
      appendWithCap(entry.workspaceId, entry, entryAttachments)
    },

    deleteWorkspace(workspaceId: string): void {
      const current = byWorkspace()[workspaceId]
      if (!current)
        return
      for (const entry of current)
        releaseEntryAttachments(entry)
      setByWorkspace((prev) => {
        if (!(workspaceId in prev))
          return prev
        const next = { ...prev }
        delete next[workspaceId]
        return next
      })
    },

    clearAccount(): void {
      attachments.clear()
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
          let capped = combined
          if (combined.length > MAX_CLOSED_TABS_PER_WORKSPACE) {
            const overflow = combined.length - MAX_CLOSED_TABS_PER_WORKSPACE
            for (let i = 0; i < overflow; i++)
              releaseEntryAttachments(combined[i]!)
            capped = combined.slice(overflow)
          }
          if (capped.length > 0)
            merged[wsId] = capped
        }
        return merged
      })
    },
  }
}

export type ClosedTabStore = ReturnType<typeof createClosedTabStore>
