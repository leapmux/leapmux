import type {
  ArtifactGroupSubLocation,
  ChatHistoryPosition,
  FileSubLocation,
  HistoryEntry,
  HistoryTarget,
  PersistedNavigationHistoryV1,
  TabSubLocation,
  UsageSubLocation,
} from './navigationHistory.types'
import type { ScrollOffset, ViewerPosition } from '~/components/common/viewerPosition'
import type { UsageViewMode } from '~/stores/tab.types'
import { INNER_VIEWER_PANES } from '~/components/common/viewerPosition'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  hasStorageAccount,
  KEY_NAV_HISTORY,
  sessionStorageGet,
  sessionStorageRemove,
  sessionStorageSet,
} from '~/lib/browserStorage'
import { MAX_PERSISTED_HISTORY_ENTRIES } from './navigationHistory.types'

const DECIMAL_BIGINT_RE = /^\d+$/
const VALID_USAGE_MODES: ReadonlySet<string> = new Set<UsageViewMode>(['overview', 'limits', 'sessions'])

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function isNonEmptyString(value: unknown): value is string {
  return typeof value === 'string' && value.length > 0
}

function isValidTabType(value: unknown): value is TabType {
  return typeof value === 'number'
    && Number.isInteger(value)
    && value !== TabType.UNSPECIFIED
    && typeof TabType[value] === 'string'
}

function sanitizeScrollOffset(raw: unknown): ScrollOffset | undefined {
  if (!isRecord(raw))
    return undefined
  const { top, left } = raw
  if (typeof top !== 'number' || !Number.isFinite(top) || top < 0)
    return undefined
  if (typeof left !== 'number' || !Number.isFinite(left) || left < 0)
    return undefined
  return { top, left }
}

function sanitizeViewerPosition(raw: unknown): ViewerPosition | undefined {
  if (!isRecord(raw))
    return undefined
  const outer = sanitizeScrollOffset(raw.outer)
  if (!outer)
    return undefined
  const pos: ViewerPosition = { outer }
  for (const role of INNER_VIEWER_PANES) {
    if (raw[role] !== undefined) {
      const offset = sanitizeScrollOffset(raw[role])
      if (offset)
        pos[role] = offset
    }
  }
  return pos
}

function sanitizeTarget(raw: unknown): HistoryTarget | null {
  if (!isRecord(raw))
    return null
  switch (raw.kind) {
    case 'tab': {
      if (!isValidTabType(raw.tabType) || !isNonEmptyString(raw.tabId) || typeof raw.workspaceHintId !== 'string')
        return null
      const workerId = isNonEmptyString(raw.workerId) ? raw.workerId : undefined
      return {
        kind: 'tab',
        tabType: raw.tabType,
        tabId: raw.tabId,
        ...(workerId !== undefined ? { workerId } : {}),
        workspaceHintId: raw.workspaceHintId,
      }
    }
    case 'draft': {
      if (!isNonEmptyString(raw.draftId) || typeof raw.workspaceHintId !== 'string')
        return null
      return {
        kind: 'draft',
        draftId: raw.draftId,
        workspaceHintId: raw.workspaceHintId,
      }
    }
    case 'workspace': {
      if (!isNonEmptyString(raw.workspaceId))
        return null
      return {
        kind: 'workspace',
        workspaceId: raw.workspaceId,
      }
    }
    default:
      return null
  }
}

function sanitizeChatPosition(raw: unknown): ChatHistoryPosition | null {
  if (!isRecord(raw))
    return null
  switch (raw.kind) {
    case 'tail':
      return { kind: 'tail' }
    case 'anchor': {
      if (typeof raw.seq !== 'string' || !DECIMAL_BIGINT_RE.test(raw.seq))
        return null
      if (typeof raw.offsetWithinRow !== 'number' || !Number.isFinite(raw.offsetWithinRow))
        return null
      return {
        kind: 'anchor',
        seq: raw.seq,
        offsetWithinRow: raw.offsetWithinRow,
      }
    }
    case 'message': {
      if (typeof raw.seq !== 'string' || !DECIMAL_BIGINT_RE.test(raw.seq))
        return null
      const messageId = isNonEmptyString(raw.messageId) ? raw.messageId : undefined
      return {
        kind: 'message',
        seq: raw.seq,
        ...(messageId !== undefined ? { messageId } : {}),
      }
    }
    default:
      return null
  }
}

function stripQueryString(value: string): string {
  const queryIdx = value.indexOf('?')
  return queryIdx >= 0 ? value.slice(0, queryIdx) : value
}

function sanitizeSubLocation(raw: unknown): TabSubLocation | undefined {
  if (!isRecord(raw))
    return undefined
  switch (raw.kind) {
    case 'chat': {
      const position = sanitizeChatPosition(raw.position)
      return position ? { kind: 'chat', position } : undefined
    }
    case 'file': {
      const sub: FileSubLocation = { kind: 'file' }
      if (isNonEmptyString(raw.filePath)) {
        const cleanFilePath = stripQueryString(raw.filePath)
        if (cleanFilePath.length > 0)
          sub.filePath = cleanFilePath
      }
      if (isRecord(raw.lineRange)) {
        const { startLine, endLine } = raw.lineRange
        if (
          typeof startLine === 'number'
          && Number.isSafeInteger(startLine)
          && startLine >= 1
          && typeof endLine === 'number'
          && Number.isSafeInteger(endLine)
          && endLine >= startLine
        ) {
          sub.lineRange = { startLine, endLine }
        }
      }
      if (isNonEmptyString(raw.fragment)) {
        const cleanFragment = stripQueryString(raw.fragment)
        if (cleanFragment.length > 0)
          sub.fragment = cleanFragment
      }
      const viewerPosition = sanitizeViewerPosition(raw.viewerPosition)
      if (viewerPosition)
        sub.viewerPosition = viewerPosition
      return sub
    }
    case 'artifact-group': {
      if (!isRecord(raw.selection))
        return undefined
      let selection: ArtifactGroupSubLocation['selection'] | undefined
      if (
        raw.selection.kind === 'folder'
        && isNonEmptyString(raw.selection.groupId)
        && typeof raw.selection.relativePath === 'string'
      ) {
        selection = {
          kind: 'folder',
          groupId: raw.selection.groupId,
          relativePath: stripQueryString(raw.selection.relativePath),
        }
      }
      else if (
        raw.selection.kind === 'leaf'
        && isNonEmptyString(raw.selection.artifactId)
        && isNonEmptyString(raw.selection.revisionId)
        && typeof raw.selection.relativePath === 'string'
      ) {
        selection = {
          kind: 'leaf',
          artifactId: raw.selection.artifactId,
          revisionId: raw.selection.revisionId,
          relativePath: stripQueryString(raw.selection.relativePath),
        }
      }
      if (!selection)
        return undefined
      const headingId = isNonEmptyString(raw.headingId) ? stripQueryString(raw.headingId) : undefined
      const scrollTop = typeof raw.scrollTop === 'number' && Number.isFinite(raw.scrollTop) && raw.scrollTop >= 0
        ? raw.scrollTop
        : undefined
      return {
        kind: 'artifact-group',
        selection,
        ...(headingId ? { headingId } : {}),
        ...(scrollTop !== undefined ? { scrollTop } : {}),
      }
    }
    case 'usage': {
      if (typeof raw.mode !== 'string' || !VALID_USAGE_MODES.has(raw.mode))
        return undefined
      const sub: UsageSubLocation = { kind: 'usage', mode: raw.mode as UsageViewMode }
      return sub
    }
    case 'side-chats': {
      const chat = raw.chat
      return isRecord(chat) && isNonEmptyString(chat.workerId) && isNonEmptyString(chat.chatId)
        ? { kind: 'side-chats', chat: { workerId: chat.workerId, chatId: chat.chatId } }
        : { kind: 'side-chats' }
    }
    default:
      return undefined
  }
}

function sanitizeEntry(raw: unknown): HistoryEntry | null {
  if (!isRecord(raw))
    return null
  if (!isNonEmptyString(raw.visitId))
    return null
  const recordedAt = typeof raw.recordedAt === 'number' && Number.isFinite(raw.recordedAt) && raw.recordedAt >= 0
    ? raw.recordedAt
    : 0
  const target = sanitizeTarget(raw.target)
  if (!target)
    return null
  const subLocation = sanitizeSubLocation(raw.subLocation)
  return {
    visitId: raw.visitId,
    recordedAt,
    target,
    ...(subLocation !== undefined ? { subLocation } : {}),
  }
}

/**
 * Validate and sanitize a persisted navigation history payload.
 * Returns `null` on schema mismatch, different `browserTabId`, or corrupt data.
 */
export function sanitizePersistedNavigationHistory(
  raw: unknown,
  expectedBrowserTabId: string,
): PersistedNavigationHistoryV1 | null {
  if (!expectedBrowserTabId || !isRecord(raw))
    return null
  if (raw.version !== 1 || raw.browserTabId !== expectedBrowserTabId)
    return null
  if (!Array.isArray(raw.entries))
    return null

  const seenVisitIds = new Set<string>()
  const sanitized: HistoryEntry[] = []
  const rawCommittedIndex = typeof raw.committedIndex === 'number' && Number.isInteger(raw.committedIndex)
    ? raw.committedIndex
    : -1
  let adjustedIndex = rawCommittedIndex

  for (let i = 0; i < raw.entries.length; i++) {
    const entry = sanitizeEntry(raw.entries[i])
    if (!entry || seenVisitIds.has(entry.visitId)) {
      if (i <= rawCommittedIndex)
        adjustedIndex--
      continue
    }
    seenVisitIds.add(entry.visitId)
    sanitized.push(entry)
  }

  let entries = sanitized
  if (entries.length > MAX_PERSISTED_HISTORY_ENTRIES) {
    const clampedIdx = Math.max(0, Math.min(adjustedIndex, entries.length - 1))
    const half = Math.floor(MAX_PERSISTED_HISTORY_ENTRIES / 2)
    let start = Math.max(0, clampedIdx - half)
    let end = start + MAX_PERSISTED_HISTORY_ENTRIES
    if (end > entries.length) {
      end = entries.length
      start = Math.max(0, end - MAX_PERSISTED_HISTORY_ENTRIES)
    }
    entries = entries.slice(start, end)
    adjustedIndex = clampedIdx - start
  }

  const committedIndex = entries.length === 0
    ? -1
    : Math.max(0, Math.min(adjustedIndex, entries.length - 1))

  return {
    version: 1,
    browserTabId: expectedBrowserTabId,
    committedIndex,
    entries,
  }
}

export function loadNavigationHistory(browserTabId: string): PersistedNavigationHistoryV1 | null {
  if (!hasStorageAccount() || !browserTabId)
    return null
  const raw = sessionStorageGet<unknown>(KEY_NAV_HISTORY)
  return sanitizePersistedNavigationHistory(raw, browserTabId)
}

export function saveNavigationHistory(payload: PersistedNavigationHistoryV1): void {
  if (!hasStorageAccount() || !payload.browserTabId)
    return
  const sanitized = sanitizePersistedNavigationHistory(payload, payload.browserTabId)
  if (!sanitized)
    return
  sessionStorageSet(KEY_NAV_HISTORY, sanitized)
}

export function clearNavigationHistoryStorage(): void {
  if (!hasStorageAccount())
    return
  sessionStorageRemove(KEY_NAV_HISTORY)
}
