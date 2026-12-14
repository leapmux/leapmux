import type { ClosedTabEntry, ClosedTabItem, ClosedTabStore } from './closedTabs.store'
import type { PersistedDraftRecord } from './draftTabs.persistence'
import type { ArtifactViewMode, FileDiffBase, FileDisplayMode, FileOpenSource, FileViewMode } from './tab.types'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { StorageAccount } from '~/lib/browserStorage'
import { createEffect, createSignal, onCleanup, untrack } from 'solid-js'
import { assertNever } from '~/lib/assertNever'
import {
  flushStorageWrites,
  KEY_CLOSED_TABS,
  localStorageDrop,
  localStorageLoad,
  localStorageStore,
  onBeforeStorageFlush,
  onStorageAccountChange,
  storageAccountId,
} from '~/lib/browserStorage'
import { isFileDisplayMode, MAX_CLOSED_TABS_PER_WORKSPACE } from './closedTabs.store'
import { deserializeDraftRecord, serializeDraftRecord } from './draftTabs.persistence'

export type PersistedClosedTabItem
  = | {
    kind: 'draft'
    label: string
    record: PersistedDraftRecord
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

export interface PersistedClosedTabEntry {
  id: string
  workspaceId: string
  closedAt: number
  label: string
  items: PersistedClosedTabItem[]
}

export interface PersistedClosedTabsSnapshot {
  /** Map from non-empty workspaceId to LIFO stack (oldest first, newest last, max 20 per workspace). */
  byWorkspace: Record<string, PersistedClosedTabEntry[]>
}

const PERSIST_DEBOUNCE_MS = 300
const POSITIVE_DECIMAL_RE = /^[1-9]\d*$/
const MAX_INT64 = 9223372036854775807n

const VALID_FILE_VIEW_MODES = new Set<string>([
  'working',
  'head',
  'staged',
  'unified-diff',
  'split-diff',
])
const VALID_FILE_DIFF_BASES = new Set<string>(['head-vs-working', 'head-vs-staged'])
const VALID_FILE_OPEN_SOURCES = new Set<string>(['all', 'changed', 'staged', 'unstaged'])
const VALID_ARTIFACT_VIEW_MODES = new Set<string>(['preview', 'data', 'source', 'compare'])

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function isNonEmptyString(value: unknown): value is string {
  return typeof value === 'string' && value.length > 0
}

function optionalString(value: unknown): string | undefined {
  return typeof value === 'string' && value.length > 0
    ? value
    : undefined
}

function isFileViewMode(value: unknown): value is FileViewMode {
  return typeof value === 'string' && VALID_FILE_VIEW_MODES.has(value)
}

function isFileDiffBase(value: unknown): value is FileDiffBase {
  return typeof value === 'string' && VALID_FILE_DIFF_BASES.has(value)
}

function isFileOpenSource(value: unknown): value is FileOpenSource {
  return typeof value === 'string' && VALID_FILE_OPEN_SOURCES.has(value)
}

function isArtifactViewMode(value: unknown): value is ArtifactViewMode {
  return typeof value === 'string' && VALID_ARTIFACT_VIEW_MODES.has(value)
}

function parsePositiveInt64String(value: unknown): string | undefined {
  if (typeof value !== 'string' || !POSITIVE_DECIMAL_RE.test(value))
    return undefined
  try {
    const parsed = BigInt(value)
    return parsed > 0n && parsed <= MAX_INT64
      ? value
      : undefined
  }
  catch {
    return undefined
  }
}

function parseStringRecord(raw: unknown): Record<string, string> | undefined {
  if (!isRecord(raw))
    return undefined
  const out: Record<string, string> = {}
  let count = 0
  for (const [k, v] of Object.entries(raw)) {
    if (typeof v === 'string') {
      out[k] = v
      count++
    }
  }
  return count > 0
    ? out
    : undefined
}

function parseStringArray(raw: unknown): string[] | undefined {
  if (!Array.isArray(raw))
    return undefined
  const filtered = raw.filter((v): v is string => typeof v === 'string' && v.length > 0)
  return filtered.length > 0
    ? filtered
    : undefined
}

function serializeItem(item: ClosedTabItem, now: number): PersistedClosedTabItem {
  switch (item.kind) {
    case 'draft':
      return {
        kind: 'draft',
        label: item.label,
        record: serializeDraftRecord(item.draft, now),
      }
    case 'agent':
      return {
        kind: 'agent',
        originalTabId: item.originalTabId,
        label: item.label,
        workerId: item.workerId,
        workingDir: item.workingDir,
        agentProvider: item.agentProvider,
        title: item.title,
        ...(item.resumeSessionId !== undefined
          ? { resumeSessionId: item.resumeSessionId }
          : {}),
        ...(item.options !== undefined
          ? {
              options: { ...item.options },
            }
          : {}),
        ...(item.additionalDirs !== undefined
          ? {
              additionalDirs: [...item.additionalDirs],
            }
          : {}),
        ...(item.scratch !== undefined
          ? { scratch: item.scratch }
          : {}),
        ...(item.parentTabId !== undefined
          ? { parentTabId: item.parentTabId }
          : {}),
        ...(item.tileId !== undefined
          ? { tileId: item.tileId }
          : {}),
      }
    case 'subagent':
      return {
        kind: 'subagent',
        originalTabId: item.originalTabId,
        label: item.label,
        childAgentId: item.childAgentId,
        ...(item.parentAgentId !== undefined
          ? { parentAgentId: item.parentAgentId }
          : {}),
        ...(item.rootAgentId !== undefined
          ? { rootAgentId: item.rootAgentId }
          : {}),
        ...(item.title !== undefined
          ? { title: item.title }
          : {}),
      }
    case 'terminal':
      return {
        kind: 'terminal',
        originalTabId: item.originalTabId,
        label: item.label,
        workerId: item.workerId,
        workingDir: item.workingDir,
        shell: item.shell,
        shellStartDir: item.shellStartDir,
        title: item.title,
        ...(item.parentTabId !== undefined
          ? { parentTabId: item.parentTabId }
          : {}),
        ...(item.tileId !== undefined
          ? { tileId: item.tileId }
          : {}),
      }
    case 'browser':
      return {
        kind: 'browser',
        originalTabId: item.originalTabId,
        label: item.label,
        workerId: item.workerId,
        workingDir: item.workingDir,
        url: item.url,
        networkWorkerId: item.networkWorkerId,
        ...(item.parentTabId !== undefined
          ? { parentTabId: item.parentTabId }
          : {}),
        ...(item.tileId !== undefined
          ? { tileId: item.tileId }
          : {}),
      }
    case 'file':
      return {
        kind: 'file',
        originalTabId: item.originalTabId,
        label: item.label,
        workerId: item.workerId,
        workingDir: item.workingDir,
        filePath: item.filePath,
        ...(item.fileViewMode !== undefined
          ? { fileViewMode: item.fileViewMode }
          : {}),
        ...(item.fileDiffBase !== undefined
          ? { fileDiffBase: item.fileDiffBase }
          : {}),
        ...(item.displayMode !== undefined
          ? { displayMode: item.displayMode }
          : {}),
        ...(item.fileOpenSource !== undefined
          ? { fileOpenSource: item.fileOpenSource }
          : {}),
        ...(item.parentTabId !== undefined
          ? { parentTabId: item.parentTabId }
          : {}),
        ...(item.tileId !== undefined
          ? { tileId: item.tileId }
          : {}),
      }
    case 'image':
      return {
        kind: 'image',
        originalTabId: item.originalTabId,
        label: item.label,
        workerId: item.workerId,
        title: item.title,
        imageAgentId: item.imageAgentId,
        imageSeq: item.imageSeq,
        imageIndex: item.imageIndex,
        ...(item.parentTabId !== undefined
          ? { parentTabId: item.parentTabId }
          : {}),
        ...(item.tileId !== undefined
          ? { tileId: item.tileId }
          : {}),
      }
    case 'artifact':
      return {
        kind: 'artifact',
        originalTabId: item.originalTabId,
        label: item.label,
        workerId: item.workerId,
        artifactId: item.artifactId,
        revisionId: item.revisionId,
        ...(item.artifactViewMode !== undefined
          ? { artifactViewMode: item.artifactViewMode }
          : {}),
        ...(item.parentTabId !== undefined
          ? { parentTabId: item.parentTabId }
          : {}),
        ...(item.tileId !== undefined
          ? { tileId: item.tileId }
          : {}),
      }
    case 'artifacts':
      return {
        kind: 'artifacts',
        originalTabId: item.originalTabId,
        label: item.label,
        workerId: item.workerId,
        workingDir: item.workingDir,
        ...(item.tileId !== undefined
          ? { tileId: item.tileId }
          : {}),
      }
    default:
      return assertNever(item)
  }
}

function deserializeItem(raw: unknown, workspaceId: string): ClosedTabItem | undefined {
  if (!isRecord(raw) || typeof raw.kind !== 'string' || !isNonEmptyString(raw.label))
    return undefined

  switch (raw.kind) {
    case 'draft': {
      const draft = deserializeDraftRecord(raw.record)
      if (!draft || draft.workspaceId !== workspaceId)
        return undefined
      return {
        kind: 'draft',
        label: raw.label,
        draft,
      }
    }
    case 'agent': {
      if (
        !isNonEmptyString(raw.originalTabId)
        || !isNonEmptyString(raw.workerId)
        || typeof raw.workingDir !== 'string'
        || typeof raw.agentProvider !== 'number'
        || !Number.isInteger(raw.agentProvider)
        || typeof raw.title !== 'string'
      ) {
        return undefined
      }
      const resumeSessionId = optionalString(raw.resumeSessionId)
      const options = parseStringRecord(raw.options)
      const additionalDirs = parseStringArray(raw.additionalDirs)
      const scratch = raw.scratch === true
        ? true
        : undefined
      const parentTabId = optionalString(raw.parentTabId)
      const tileId = optionalString(raw.tileId)
      return {
        kind: 'agent',
        originalTabId: raw.originalTabId,
        label: raw.label,
        workerId: raw.workerId,
        workingDir: raw.workingDir,
        agentProvider: raw.agentProvider as AgentProvider,
        title: raw.title,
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
    case 'subagent': {
      if (!isNonEmptyString(raw.originalTabId) || !isNonEmptyString(raw.childAgentId))
        return undefined
      const parentAgentId = optionalString(raw.parentAgentId)
      const rootAgentId = optionalString(raw.rootAgentId)
      const title = optionalString(raw.title)
      return {
        kind: 'subagent',
        originalTabId: raw.originalTabId,
        label: raw.label,
        childAgentId: raw.childAgentId,
        ...(parentAgentId
          ? { parentAgentId }
          : {}),
        ...(rootAgentId
          ? { rootAgentId }
          : {}),
        ...(title
          ? { title }
          : {}),
      }
    }
    case 'terminal': {
      if (
        !isNonEmptyString(raw.originalTabId)
        || !isNonEmptyString(raw.workerId)
        || typeof raw.workingDir !== 'string'
        || typeof raw.shell !== 'string'
        || typeof raw.shellStartDir !== 'string'
        || typeof raw.title !== 'string'
      ) {
        return undefined
      }
      const parentTabId = optionalString(raw.parentTabId)
      const tileId = optionalString(raw.tileId)
      return {
        kind: 'terminal',
        originalTabId: raw.originalTabId,
        label: raw.label,
        workerId: raw.workerId,
        workingDir: raw.workingDir,
        shell: raw.shell,
        shellStartDir: raw.shellStartDir,
        title: raw.title,
        ...(parentTabId
          ? { parentTabId }
          : {}),
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    case 'browser': {
      if (
        !isNonEmptyString(raw.originalTabId)
        || !isNonEmptyString(raw.workerId)
        || typeof raw.workingDir !== 'string'
        || typeof raw.url !== 'string'
        || typeof raw.networkWorkerId !== 'string'
      ) {
        return undefined
      }
      const networkWorkerId = raw.networkWorkerId && raw.networkWorkerId !== raw.workerId
        ? raw.networkWorkerId
        : ''
      const parentTabId = optionalString(raw.parentTabId)
      const tileId = optionalString(raw.tileId)
      return {
        kind: 'browser',
        originalTabId: raw.originalTabId,
        label: raw.label,
        workerId: raw.workerId,
        workingDir: raw.workingDir,
        url: raw.url || 'about:blank',
        networkWorkerId,
        ...(parentTabId
          ? { parentTabId }
          : {}),
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    case 'file': {
      if (
        !isNonEmptyString(raw.originalTabId)
        || !isNonEmptyString(raw.workerId)
        || typeof raw.workingDir !== 'string'
        || !isNonEmptyString(raw.filePath)
      ) {
        return undefined
      }
      if (raw.displayMode !== undefined && !isFileDisplayMode(raw.displayMode))
        return undefined
      if (raw.fileViewMode !== undefined && !isFileViewMode(raw.fileViewMode))
        return undefined
      if (raw.fileDiffBase !== undefined && !isFileDiffBase(raw.fileDiffBase))
        return undefined
      if (raw.fileOpenSource !== undefined && !isFileOpenSource(raw.fileOpenSource))
        return undefined
      const parentTabId = optionalString(raw.parentTabId)
      const tileId = optionalString(raw.tileId)
      return {
        kind: 'file',
        originalTabId: raw.originalTabId,
        label: raw.label,
        workerId: raw.workerId,
        workingDir: raw.workingDir,
        filePath: raw.filePath,
        ...(raw.fileViewMode !== undefined
          ? { fileViewMode: raw.fileViewMode }
          : {}),
        ...(raw.fileDiffBase !== undefined
          ? { fileDiffBase: raw.fileDiffBase }
          : {}),
        ...(raw.displayMode !== undefined
          ? { displayMode: raw.displayMode }
          : {}),
        ...(raw.fileOpenSource !== undefined
          ? { fileOpenSource: raw.fileOpenSource }
          : {}),
        ...(parentTabId
          ? { parentTabId }
          : {}),
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    case 'image': {
      if (
        !isNonEmptyString(raw.originalTabId)
        || !isNonEmptyString(raw.workerId)
        || typeof raw.title !== 'string'
        || !isNonEmptyString(raw.imageAgentId)
        || typeof raw.imageIndex !== 'number'
        || !Number.isInteger(raw.imageIndex)
        || raw.imageIndex < 0
      ) {
        return undefined
      }
      const imageSeq = parsePositiveInt64String(raw.imageSeq)
      if (!imageSeq)
        return undefined
      const parentTabId = optionalString(raw.parentTabId)
      const tileId = optionalString(raw.tileId)
      return {
        kind: 'image',
        originalTabId: raw.originalTabId,
        label: raw.label,
        workerId: raw.workerId,
        title: raw.title,
        imageAgentId: raw.imageAgentId,
        imageSeq,
        imageIndex: raw.imageIndex,
        ...(parentTabId
          ? { parentTabId }
          : {}),
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    case 'artifact': {
      if (
        !isNonEmptyString(raw.originalTabId)
        || !isNonEmptyString(raw.workerId)
        || !isNonEmptyString(raw.artifactId)
        || !isNonEmptyString(raw.revisionId)
      ) {
        return undefined
      }
      if (raw.artifactViewMode !== undefined && !isArtifactViewMode(raw.artifactViewMode))
        return undefined
      const parentTabId = optionalString(raw.parentTabId)
      const tileId = optionalString(raw.tileId)
      return {
        kind: 'artifact',
        originalTabId: raw.originalTabId,
        label: raw.label,
        workerId: raw.workerId,
        artifactId: raw.artifactId,
        revisionId: raw.revisionId,
        ...(raw.artifactViewMode !== undefined
          ? { artifactViewMode: raw.artifactViewMode }
          : {}),
        ...(parentTabId
          ? { parentTabId }
          : {}),
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    case 'artifacts': {
      if (
        !isNonEmptyString(raw.originalTabId)
        || !isNonEmptyString(raw.workerId)
        || typeof raw.workingDir !== 'string'
      ) {
        return undefined
      }
      const tileId = optionalString(raw.tileId)
      return {
        kind: 'artifacts',
        originalTabId: raw.originalTabId,
        label: raw.label,
        workerId: raw.workerId,
        workingDir: raw.workingDir,
        ...(tileId
          ? { tileId }
          : {}),
      }
    }
    default:
      return undefined
  }
}

export function serializeClosedTabs(store: ClosedTabStore, now = Date.now()): PersistedClosedTabsSnapshot {
  const exported = store.exportPersisted()
  const byWorkspace: Record<string, PersistedClosedTabEntry[]> = {}
  for (const [workspaceId, entries] of Object.entries(exported)) {
    if (!workspaceId || entries.length === 0)
      continue
    const capped = entries.slice(-MAX_CLOSED_TABS_PER_WORKSPACE)
    const serialized: PersistedClosedTabEntry[] = []
    for (const entry of capped) {
      if (!entry.id || entry.items.length === 0)
        continue
      serialized.push({
        id: entry.id,
        workspaceId,
        closedAt: entry.closedAt,
        label: entry.label,
        items: entry.items.map(item => serializeItem(item, now)),
      })
    }
    if (serialized.length > 0)
      byWorkspace[workspaceId] = serialized
  }
  return { byWorkspace }
}

export function deserializeClosedTabs(raw: unknown): Record<string, ClosedTabEntry[]> {
  if (!isRecord(raw) || !isRecord(raw.byWorkspace))
    return {}
  const result: Record<string, ClosedTabEntry[]> = {}
  for (const [workspaceId, rawEntries] of Object.entries(raw.byWorkspace)) {
    if (!workspaceId || !Array.isArray(rawEntries))
      continue
    const decoded: ClosedTabEntry[] = []
    const seenIds = new Set<string>()
    for (const rawEntry of rawEntries) {
      if (!isRecord(rawEntry) || !isNonEmptyString(rawEntry.id) || seenIds.has(rawEntry.id))
        continue
      if (rawEntry.workspaceId !== workspaceId || !isNonEmptyString(rawEntry.label) || !Array.isArray(rawEntry.items))
        continue
      const items: ClosedTabItem[] = []
      for (const rawItem of rawEntry.items) {
        const item = deserializeItem(rawItem, workspaceId)
        if (item)
          items.push(item)
      }
      if (items.length === 0)
        continue
      seenIds.add(rawEntry.id)
      decoded.push({
        id: rawEntry.id,
        workspaceId,
        closedAt: typeof rawEntry.closedAt === 'number' && Number.isFinite(rawEntry.closedAt)
          ? rawEntry.closedAt
          : 0,
        label: rawEntry.label,
        items,
      })
    }
    if (decoded.length > 0)
      result[workspaceId] = decoded.slice(-MAX_CLOSED_TABS_PER_WORKSPACE)
  }
  return result
}

function isEmptySnapshot(snapshot: PersistedClosedTabsSnapshot): boolean {
  return Object.keys(snapshot.byWorkspace).length === 0
}

export interface ClosedTabsPersistenceOptions {
  onAccountEnd: (fn: () => void) => () => void
  debounceMs?: number
}

export function createClosedTabsPersistence(store: ClosedTabStore, opts: ClosedTabsPersistenceOptions): void {
  const debounceMs = opts.debounceMs ?? PERSIST_DEBOUNCE_MS
  const [hydrated, setHydrated] = createSignal<{ account: StorageAccount, generation: number } | null>(null)
  let disposed = false
  let timer: ReturnType<typeof setTimeout> | undefined
  let lastPersistedEmpty = true

  const cancelDebounce = () => {
    if (timer !== undefined) {
      clearTimeout(timer)
      timer = undefined
    }
  }

  const canWrite = (): boolean => {
    const h = hydrated()
    return h !== null && storageAccountId() === h.account && store.generation() === h.generation
  }

  const writeOrDrop = (snapshot: PersistedClosedTabsSnapshot) => {
    if (isEmptySnapshot(snapshot)) {
      lastPersistedEmpty = true
      void localStorageDrop(KEY_CLOSED_TABS)
    }
    else {
      lastPersistedEmpty = false
      void localStorageStore(KEY_CLOSED_TABS, snapshot)
    }
  }

  const queueFlush = () => {
    cancelDebounce()
    if (!canWrite())
      return
    const snapshot = untrack(() => serializeClosedTabs(store))
    if (isEmptySnapshot(snapshot) && lastPersistedEmpty)
      return
    writeOrDrop(snapshot)
  }

  const flushNow = () => {
    queueFlush()
    void flushStorageWrites()
  }

  const loadForCurrentAccount = () => {
    cancelDebounce()
    setHydrated(null)
    lastPersistedEmpty = true
    const account = storageAccountId()
    if (!account)
      return
    const generation = store.generation()
    void localStorageLoad<PersistedClosedTabsSnapshot>(KEY_CLOSED_TABS).then(
      (raw) => {
        if (disposed || storageAccountId() !== account || store.generation() !== generation)
          return
        if (raw) {
          const decoded = deserializeClosedTabs(raw)
          lastPersistedEmpty = Object.keys(decoded).length === 0
          store.hydratePersisted(decoded)
        }
        setHydrated({ account, generation })
      },
      () => {
        if (disposed || storageAccountId() !== account || store.generation() !== generation)
          return
        setHydrated({ account, generation })
      },
    )
  }

  createEffect(() => {
    const h = hydrated()
    if (h === null || storageAccountId() !== h.account || store.generation() !== h.generation)
      return
    const snapshot = serializeClosedTabs(store)
    cancelDebounce()
    if (isEmptySnapshot(snapshot) && lastPersistedEmpty)
      return
    timer = setTimeout(() => {
      timer = undefined
      if (!canWrite())
        return
      writeOrDrop(snapshot)
    }, debounceMs)
  })

  const stopAccountEnd = opts.onAccountEnd(() => {
    flushNow()
    setHydrated(null)
    store.clearAccount()
  })

  const stopAccountChange = onStorageAccountChange(() => {
    cancelDebounce()
    setHydrated(null)
    store.clearAccount()
    loadForCurrentAccount()
  })

  const stopUnloadFlush = onBeforeStorageFlush(queueFlush)

  loadForCurrentAccount()

  onCleanup(() => {
    disposed = true
    cancelDebounce()
    stopAccountEnd()
    stopAccountChange()
    stopUnloadFlush()
    store.clearAccount()
  })
}
