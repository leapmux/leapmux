import type { ClosedTabEntry, ClosedTabItem, ClosedTabStore } from './closedTabs.store'
import type { PersistedDraftRecord } from './draftTabs.persistence'
import { assertNever } from '~/lib/assertNever'
import { KEY_CLOSED_TABS } from '~/lib/browserStorage'
import { isObject } from '~/lib/jsonPick'
import { createAccountSnapshotPersistence } from './accountSnapshotPersistence'
import { MAX_CLOSED_TABS_PER_WORKSPACE, MAX_INT64 } from './closedTabs.store'
import { deserializeDraftRecord, serializeDraftRecord } from './draftTabs.persistence'
import {
  isArtifactViewMode,
  isComputerSessionModeChoice,
  isFileDiffBase,
  isFileDisplayMode,
  isFileOpenSource,
  isFileViewMode,
  isValidAgentProvider,
} from './tab.types'

/**
 * No delay. The browser can drop a write that starts while the page goes away, so a reload right after a close would
 * lose the tab. Tabs that close together still need only one write, because the timer runs after all of them.
 */
const PERSIST_DEBOUNCE_MS = 0
const POSITIVE_INT_RE = /^[1-9]\d*$/

export type PersistedClosedTabItem
  = | {
    kind: 'draft'
    label: string
    record: PersistedDraftRecord
  }
  | Exclude<ClosedTabItem, { kind: 'draft' }>

export interface PersistedClosedTabEntry {
  id: string
  workspaceId: string
  closedAt: number
  label: string
  items: PersistedClosedTabItem[]
}

export interface PersistedClosedTabsSnapshot {
  byWorkspace: Record<string, PersistedClosedTabEntry[]>
}

function stripUndefined<T extends Record<string, unknown>>(obj: T): T {
  const out: Record<string, unknown> = {}
  for (const [key, value] of Object.entries(obj)) {
    if (value !== undefined)
      out[key] = value
  }
  return out as T
}

function optionalNonEmptyString(value: unknown): string | undefined {
  return typeof value === 'string' && value.length > 0
    ? value
    : undefined
}

function stringValue(value: unknown): string {
  return typeof value === 'string'
    ? value
    : ''
}

function stringRecord(value: unknown): Record<string, string> | undefined {
  if (!isObject(value))
    return undefined
  const out: Record<string, string> = {}
  let hasAny = false
  for (const [k, v] of Object.entries(value)) {
    if (typeof v === 'string') {
      out[k] = v
      hasAny = true
    }
  }
  return hasAny
    ? out
    : undefined
}

function stringArray(value: unknown): string[] | undefined {
  if (!Array.isArray(value))
    return undefined
  const out = value.filter((item): item is string => typeof item === 'string' && item.length > 0)
  return out.length > 0
    ? out
    : undefined
}

function validPositiveInt64String(value: unknown): string | undefined {
  if (typeof value !== 'string' || !POSITIVE_INT_RE.test(value))
    return undefined
  try {
    const parsed = BigInt(value)
    if (parsed <= 0n || parsed > MAX_INT64)
      return undefined
    return parsed.toString()
  }
  catch {
    return undefined
  }
}

function serializeItem(item: ClosedTabItem): PersistedClosedTabItem {
  if (item.kind === 'draft') {
    return {
      kind: 'draft',
      label: item.label,
      record: serializeDraftRecord(item.draft),
    }
  }
  if (item.kind === 'agent') {
    return stripUndefined({
      ...item,
      options: item.options && Object.keys(item.options).length > 0
        ? { ...item.options }
        : undefined,
      additionalDirs: item.additionalDirs && item.additionalDirs.length > 0
        ? [...item.additionalDirs]
        : undefined,
    })
  }
  return stripUndefined({ ...item })
}

export function serializeClosedTabs(store: ClosedTabStore): PersistedClosedTabsSnapshot {
  const byWorkspace: Record<string, PersistedClosedTabEntry[]> = {}
  const persisted = store.exportPersisted()
  for (const [workspaceId, entries] of Object.entries(persisted)) {
    if (!workspaceId || entries.length === 0)
      continue
    const serializedEntries: PersistedClosedTabEntry[] = []
    for (const entry of entries) {
      if (!entry.id || entry.items.length === 0)
        continue
      serializedEntries.push({
        id: entry.id,
        workspaceId: entry.workspaceId,
        closedAt: entry.closedAt,
        label: entry.label,
        items: entry.items.map(serializeItem),
      })
    }
    if (serializedEntries.length > 0)
      byWorkspace[workspaceId] = serializedEntries
  }
  return {
    byWorkspace,
  }
}

// A record, and not a list, so that a kind that it omits is a compile error.
const CLOSED_TAB_KINDS: Record<ClosedTabItem['kind'], true> = {
  draft: true,
  agent: true,
  subagent: true,
  terminal: true,
  browser: true,
  computer: true,
  file: true,
  image: true,
  artifact: true,
  artifactGroup: true,
  artifacts: true,
  usage: true,
  sideChats: true,
  automation: true,
  previousAttempt: true,
  memory: true,
  overview: true,
  search: true,
}

function isClosedTabKind(value: unknown): value is ClosedTabItem['kind'] {
  return typeof value === 'string' && Object.hasOwn(CLOSED_TAB_KINDS, value)
}

function deserializeItem(raw: unknown): ClosedTabItem | undefined {
  if (!isObject(raw))
    return undefined
  const { kind } = raw
  if (!isClosedTabKind(kind))
    return undefined

  switch (kind) {
    case 'draft': {
      const draft = deserializeDraftRecord(raw.record)
      if (!draft || !draft.workspaceId)
        return undefined
      return {
        kind: 'draft',
        label: optionalNonEmptyString(raw.label) ?? 'New Tab',
        draft,
      }
    }
    case 'agent': {
      const originalTabId = optionalNonEmptyString(raw.originalTabId)
      const workerId = optionalNonEmptyString(raw.workerId)
      if (!originalTabId || !workerId || !isValidAgentProvider(raw.agentProvider))
        return undefined
      const label = optionalNonEmptyString(raw.label) ?? 'Agent'
      const resumeSessionId = optionalNonEmptyString(raw.resumeSessionId)
      const options = stringRecord(raw.options)
      const additionalDirs = stringArray(raw.additionalDirs)
      const parentTabId = optionalNonEmptyString(raw.parentTabId)
      const tileId = optionalNonEmptyString(raw.tileId)
      return {
        kind: 'agent',
        originalTabId,
        label,
        workerId,
        workingDir: stringValue(raw.workingDir),
        agentProvider: raw.agentProvider,
        title: stringValue(raw.title),
        ...(resumeSessionId !== undefined
          ? { resumeSessionId }
          : {}),
        ...(options !== undefined
          ? { options }
          : {}),
        ...(additionalDirs !== undefined
          ? { additionalDirs }
          : {}),
        ...(typeof raw.scratch === 'boolean'
          ? { scratch: raw.scratch }
          : {}),
        ...(typeof raw.roleId === 'string' && raw.roleId && { roleId: raw.roleId }),
        ...(raw.withoutWorkspaceMemory === true && { withoutWorkspaceMemory: true }),
        ...(parentTabId !== undefined
          ? { parentTabId }
          : {}),
        ...(tileId !== undefined
          ? { tileId }
          : {}),
      }
    }
    case 'subagent': {
      const originalTabId = optionalNonEmptyString(raw.originalTabId)
      const childAgentId = optionalNonEmptyString(raw.childAgentId)
      if (!originalTabId || !childAgentId)
        return undefined
      const label = optionalNonEmptyString(raw.label) ?? 'Subagent'
      const parentAgentId = optionalNonEmptyString(raw.parentAgentId)
      const rootAgentId = optionalNonEmptyString(raw.rootAgentId)
      const title = optionalNonEmptyString(raw.title)
      return {
        kind: 'subagent',
        originalTabId,
        label,
        childAgentId,
        ...(parentAgentId !== undefined
          ? { parentAgentId }
          : {}),
        ...(rootAgentId !== undefined
          ? { rootAgentId }
          : {}),
        ...(title !== undefined
          ? { title }
          : {}),
      }
    }
    case 'terminal': {
      const originalTabId = optionalNonEmptyString(raw.originalTabId)
      const workerId = optionalNonEmptyString(raw.workerId)
      if (!originalTabId || !workerId)
        return undefined
      const label = optionalNonEmptyString(raw.label) ?? 'Terminal'
      const parentTabId = optionalNonEmptyString(raw.parentTabId)
      const tileId = optionalNonEmptyString(raw.tileId)
      return {
        kind: 'terminal',
        originalTabId,
        label,
        workerId,
        workingDir: stringValue(raw.workingDir),
        shell: stringValue(raw.shell),
        shellStartDir: stringValue(raw.shellStartDir),
        title: stringValue(raw.title),
        ...(parentTabId !== undefined
          ? { parentTabId }
          : {}),
        ...(tileId !== undefined
          ? { tileId }
          : {}),
      }
    }
    case 'browser': {
      const originalTabId = optionalNonEmptyString(raw.originalTabId)
      const workerId = optionalNonEmptyString(raw.workerId)
      if (!originalTabId || !workerId)
        return undefined
      const label = optionalNonEmptyString(raw.label) ?? 'Browser'
      const url = optionalNonEmptyString(raw.url) ?? 'about:blank'
      const rawNetWorker = stringValue(raw.networkWorkerId)
      const profileId = optionalNonEmptyString(raw.profileId)
      const networkWorkerId = rawNetWorker === workerId
        ? ''
        : rawNetWorker
      const parentTabId = optionalNonEmptyString(raw.parentTabId)
      const tileId = optionalNonEmptyString(raw.tileId)
      return {
        kind: 'browser',
        originalTabId,
        label,
        workerId,
        workingDir: stringValue(raw.workingDir),
        url,
        networkWorkerId,
        ...(profileId ? { profileId } : {}),
        ...(parentTabId !== undefined
          ? { parentTabId }
          : {}),
        ...(tileId !== undefined
          ? { tileId }
          : {}),
      }
    }
    case 'computer': {
      const originalTabId = optionalNonEmptyString(raw.originalTabId)
      const workerId = optionalNonEmptyString(raw.workerId)
      if (!originalTabId || !workerId)
        return undefined
      const label = optionalNonEmptyString(raw.label) ?? 'Computer'
      const displayId = optionalNonEmptyString(raw.displayId)
      const parentTabId = optionalNonEmptyString(raw.parentTabId)
      const tileId = optionalNonEmptyString(raw.tileId)
      return {
        kind: 'computer',
        originalTabId,
        label,
        workerId,
        ...(isComputerSessionModeChoice(raw.mode)
          ? { mode: raw.mode }
          : {}),
        ...(displayId !== undefined
          ? { displayId }
          : {}),
        ...(parentTabId !== undefined
          ? { parentTabId }
          : {}),
        ...(tileId !== undefined
          ? { tileId }
          : {}),
      }
    }
    case 'file': {
      const originalTabId = optionalNonEmptyString(raw.originalTabId)
      const workerId = optionalNonEmptyString(raw.workerId)
      const filePath = optionalNonEmptyString(raw.filePath)
      if (!originalTabId || !workerId || !filePath)
        return undefined
      if (raw.displayMode !== undefined && !isFileDisplayMode(raw.displayMode))
        return undefined
      const label = optionalNonEmptyString(raw.label) ?? filePath
      const fileBaseRef = optionalNonEmptyString(raw.fileBaseRef)
      const parentTabId = optionalNonEmptyString(raw.parentTabId)
      const tileId = optionalNonEmptyString(raw.tileId)
      return {
        kind: 'file',
        originalTabId,
        label,
        workerId,
        workingDir: stringValue(raw.workingDir),
        filePath,
        ...(isFileViewMode(raw.fileViewMode)
          ? { fileViewMode: raw.fileViewMode }
          : {}),
        ...(isFileDiffBase(raw.fileDiffBase)
          ? { fileDiffBase: raw.fileDiffBase }
          : {}),
        ...(isFileDisplayMode(raw.displayMode)
          ? { displayMode: raw.displayMode }
          : {}),
        ...(isFileOpenSource(raw.fileOpenSource)
          ? { fileOpenSource: raw.fileOpenSource }
          : {}),
        ...(fileBaseRef !== undefined
          ? { fileBaseRef }
          : {}),
        ...(parentTabId !== undefined
          ? { parentTabId }
          : {}),
        ...(tileId !== undefined
          ? { tileId }
          : {}),
      }
    }
    case 'image': {
      const originalTabId = optionalNonEmptyString(raw.originalTabId)
      const workerId = optionalNonEmptyString(raw.workerId)
      const imageAgentId = optionalNonEmptyString(raw.imageAgentId)
      const imageSeq = validPositiveInt64String(raw.imageSeq)
      if (
        !originalTabId
        || !workerId
        || !imageAgentId
        || !imageSeq
        || typeof raw.imageIndex !== 'number'
        || !Number.isInteger(raw.imageIndex)
        || raw.imageIndex < 0
      ) {
        return undefined
      }
      const label = optionalNonEmptyString(raw.label) ?? 'Image'
      const parentTabId = optionalNonEmptyString(raw.parentTabId)
      const tileId = optionalNonEmptyString(raw.tileId)
      return {
        kind: 'image',
        originalTabId,
        label,
        workerId,
        title: stringValue(raw.title),
        imageAgentId,
        imageSeq,
        imageIndex: raw.imageIndex,
        ...(parentTabId !== undefined
          ? { parentTabId }
          : {}),
        ...(tileId !== undefined
          ? { tileId }
          : {}),
      }
    }
    case 'artifact': {
      const originalTabId = optionalNonEmptyString(raw.originalTabId)
      const workerId = optionalNonEmptyString(raw.workerId)
      const artifactId = optionalNonEmptyString(raw.artifactId)
      const revisionId = optionalNonEmptyString(raw.revisionId)
      if (!originalTabId || !workerId || !artifactId || !revisionId)
        return undefined
      const label = optionalNonEmptyString(raw.label) ?? 'Artifact'
      const parentTabId = optionalNonEmptyString(raw.parentTabId)
      const tileId = optionalNonEmptyString(raw.tileId)
      return {
        kind: 'artifact',
        originalTabId,
        label,
        workerId,
        artifactId,
        revisionId,
        ...(isArtifactViewMode(raw.artifactViewMode)
          ? { artifactViewMode: raw.artifactViewMode }
          : {}),
        ...(parentTabId !== undefined
          ? { parentTabId }
          : {}),
        ...(tileId !== undefined
          ? { tileId }
          : {}),
      }
    }
    case 'artifactGroup': {
      const originalTabId = optionalNonEmptyString(raw.originalTabId)
      const workerId = optionalNonEmptyString(raw.workerId)
      const groupId = optionalNonEmptyString(raw.groupId)
      if (!originalTabId || !workerId || !groupId)
        return undefined
      const label = optionalNonEmptyString(raw.label) ?? 'Artifact Group'
      const parentTabId = optionalNonEmptyString(raw.parentTabId)
      const tileId = optionalNonEmptyString(raw.tileId)
      return {
        kind: 'artifactGroup',
        originalTabId,
        label,
        workerId,
        groupId,
        ...(parentTabId !== undefined
          ? { parentTabId }
          : {}),
        ...(tileId !== undefined
          ? { tileId }
          : {}),
      }
    }
    case 'artifacts': {
      const originalTabId = optionalNonEmptyString(raw.originalTabId)
      const workerId = optionalNonEmptyString(raw.workerId)
      if (!originalTabId || !workerId)
        return undefined
      const label = optionalNonEmptyString(raw.label) ?? 'Artifacts'
      const tileId = optionalNonEmptyString(raw.tileId)
      return {
        kind: 'artifacts',
        originalTabId,
        label,
        workerId,
        workingDir: stringValue(raw.workingDir),
        ...(tileId !== undefined
          ? { tileId }
          : {}),
      }
    }
    case 'automation':
    case 'previousAttempt':
    case 'memory':
    case 'overview':
    case 'search':
    case 'usage':
    case 'sideChats': {
      const originalTabId = optionalNonEmptyString(raw.originalTabId)
      const workerId = optionalNonEmptyString(raw.workerId)
      if (!originalTabId || !workerId)
        return undefined
      const label = optionalNonEmptyString(raw.label) ?? ({
        automation: 'Automation',
        previousAttempt: 'Previous Attempt',
        memory: 'Memory',
        overview: 'Overview',
        search: 'Search',
        usage: 'Usage',
        sideChats: 'Side Chats',
      })[kind]
      const tileId = optionalNonEmptyString(raw.tileId)
      if (kind === 'automation' || kind === 'previousAttempt') {
        const targetId = optionalNonEmptyString(raw.targetId)
        return targetId ? { kind, originalTabId, label, workerId, tileId, targetId } : undefined
      }
      return {
        kind,
        originalTabId,
        label,
        workerId,
        workingDir: stringValue(raw.workingDir),
        ...(tileId !== undefined
          ? { tileId }
          : {}),
      }
    }
    default:
      return assertNever(kind)
  }
}

export function deserializeClosedTabs(raw: unknown): Record<string, ClosedTabEntry[]> {
  if (!isObject(raw) || !isObject(raw.byWorkspace))
    return {}

  const out: Record<string, ClosedTabEntry[]> = {}
  for (const [workspaceId, rawEntries] of Object.entries(raw.byWorkspace)) {
    if (!workspaceId || !Array.isArray(rawEntries))
      continue
    const entries: ClosedTabEntry[] = []
    const seenIds = new Set<string>()
    for (const rawEntry of rawEntries) {
      if (!isObject(rawEntry))
        continue
      const id = optionalNonEmptyString(rawEntry.id)
      if (!id || seenIds.has(id))
        continue
      const closedAt = typeof rawEntry.closedAt === 'number' && Number.isFinite(rawEntry.closedAt)
        ? rawEntry.closedAt
        : 0
      if (!Array.isArray(rawEntry.items))
        continue
      const items: ClosedTabItem[] = []
      for (const rawItem of rawEntry.items) {
        const parsed = deserializeItem(rawItem)
        if (parsed)
          items.push(parsed)
      }
      if (items.length === 0)
        continue
      seenIds.add(id)
      const label = optionalNonEmptyString(rawEntry.label) ?? items[0]!.label
      entries.push({
        id,
        workspaceId,
        closedAt,
        label,
        items,
      })
    }
    if (entries.length > 0) {
      out[workspaceId] = entries.length > MAX_CLOSED_TABS_PER_WORKSPACE
        ? entries.slice(-MAX_CLOSED_TABS_PER_WORKSPACE)
        : entries
    }
  }
  return out
}

function isEmptySnapshot(snapshot: PersistedClosedTabsSnapshot): boolean {
  return Object.keys(snapshot.byWorkspace).length === 0
}

export interface ClosedTabsPersistenceOptions {
  onAccountEnd: (fn: () => void) => () => void
  debounceMs?: number | undefined
}

export function createClosedTabsPersistence(store: ClosedTabStore, opts: ClosedTabsPersistenceOptions): void {
  createAccountSnapshotPersistence<PersistedClosedTabsSnapshot, Record<string, ClosedTabEntry[]>>({
    storageKey: KEY_CLOSED_TABS,
    debounceMs: opts.debounceMs ?? PERSIST_DEBOUNCE_MS,
    onAccountEnd: opts.onAccountEnd,
    generation: store.generation,
    track: () => {
      store.exportPersisted()
    },
    hasLocalData: () => Object.keys(store.exportPersisted()).length > 0,
    serialize: () => serializeClosedTabs(store),
    deserialize: deserializeClosedTabs,
    hydratePersisted: decoded => store.hydratePersisted(decoded),
    clearAccount: () => store.clearAccount(),
    isEmptySnapshot,
    isEmptyDecoded: decoded => Object.keys(decoded).length === 0,
  })
}
