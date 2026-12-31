import type { Accessor } from 'solid-js'
import type {
  ActiveTraversal,
  ChatOriginRecord,
  HistoryEntry,
  HistoryTarget,
  NavigationCause,
  PersistedNavigationHistoryV1,
  ProvisionalState,
  TabSubLocation,
} from './navigationHistory.types'
import type { ViewerPosition } from '~/components/common/viewerPosition'
import { batch, createSignal, untrack } from 'solid-js'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  CHAT_OFFSET_TOLERANCE_PX,
  FILE_LINE_TOLERANCE,
  MAX_HISTORY_ENTRIES,
  MAX_PERSISTED_HISTORY_ENTRIES,
} from './navigationHistory.types'

export interface NavigationHistoryStoreOptions {
  now?: () => number
  nextVisitId?: () => string
}

export interface ArriveInput {
  target: HistoryTarget
  subLocation?: TabSubLocation | undefined
  cause: NavigationCause
}

export interface PromotedTabInfo {
  type: TabType
  id: string
  workerId?: string | undefined
  workspaceId: string
}

export type BeginStepSpec = { direction: -1 | 1 } | { visitId: string }

export interface BeginStepResult {
  epoch: number
  entry: HistoryEntry
  direction: -1 | 1
}

export interface NavigationHistoryList {
  forward: HistoryEntry[]
  current: HistoryEntry | undefined
  back: HistoryEntry[]
}

export interface NavigationHistoryStore {
  entries: Accessor<readonly HistoryEntry[]>
  committedIndex: Accessor<number>
  requestedIndex: Accessor<number>
  currentEntry: Accessor<HistoryEntry | undefined>
  provisional: Accessor<ProvisionalState | null>
  activeTraversal: Accessor<ActiveTraversal | null>
  arrive: (input: ArriveInput) => void
  settleProvisional: () => void
  updateCurrentSubLocation: (target: HistoryTarget, subLocation: TabSubLocation) => void
  promoteDraftToTab: (draftId: string, tab: PromotedTabInfo) => void
  replaceTabId: (retiredTabId: string, replacementTabId: string, workspaceId: string, workerId?: string) => void
  beginStep: (spec: BeginStepSpec, isReachable: (entry: HistoryEntry) => boolean) => BeginStepResult | null
  commitStep: (epoch: number, resolvedSubLocation?: TabSubLocation) => boolean
  abortStep: (epoch: number, opts?: { prune?: boolean }) => boolean
  peekReachable: (direction: -1 | 1, isReachable: (entry: HistoryEntry) => boolean) => HistoryEntry | undefined
  listReachable: (isReachable: (entry: HistoryEntry) => boolean, limit?: number) => NavigationHistoryList
  recordChatOrigin: (tabId: string, origin: ChatOriginRecord) => void
  getChatOrigin: (tabId: string) => ChatOriginRecord | undefined
  clearChatOrigin: (tabId: string) => void
  hasVisit: (visitId: string) => boolean
  exportPersisted: (browserTabId: string) => PersistedNavigationHistoryV1
  hydratePersisted: (payload: PersistedNavigationHistoryV1, browserTabId: string) => boolean
  reset: () => void
}

/** Whether two history targets refer to the same live entity (tab, draft, or empty workspace). */
export function isSameHistoryTarget(a: HistoryTarget, b: HistoryTarget): boolean {
  if (a.kind !== b.kind)
    return false
  switch (a.kind) {
    case 'tab':
      return b.kind === 'tab' && a.tabType === b.tabType && a.tabId === b.tabId
    case 'draft':
      return b.kind === 'draft' && a.draftId === b.draftId
    case 'workspace':
      return b.kind === 'workspace' && a.workspaceId === b.workspaceId
  }
}

function isSameSubLocation(a: TabSubLocation | undefined, b: TabSubLocation | undefined): boolean {
  if (a === undefined && b === undefined)
    return true
  if (a === undefined || b === undefined || a.kind !== b.kind)
    return false
  switch (a.kind) {
    case 'chat': {
      if (b.kind !== 'chat')
        return false
      const pa = a.position
      const pb = b.position
      if (pa.kind !== pb.kind)
        return false
      if (pa.kind === 'tail')
        return true
      if (pa.kind === 'anchor' && pb.kind === 'anchor')
        return pa.seq === pb.seq && Math.abs(pa.offsetWithinRow - pb.offsetWithinRow) <= CHAT_OFFSET_TOLERANCE_PX
      if (pa.kind === 'message' && pb.kind === 'message')
        return pa.seq === pb.seq && pa.messageId === pb.messageId
      return false
    }
    case 'file': {
      if (b.kind !== 'file')
        return false
      if (a.filePath !== b.filePath || a.fragment !== b.fragment)
        return false
      if (a.lineRange !== undefined && b.lineRange !== undefined) {
        return Math.abs(a.lineRange.startLine - b.lineRange.startLine) <= FILE_LINE_TOLERANCE
          && Math.abs(a.lineRange.endLine - b.lineRange.endLine) <= FILE_LINE_TOLERANCE
      }
      if (a.lineRange !== undefined || b.lineRange !== undefined)
        return false
      return true
    }
    case 'artifact-group': {
      if (b.kind !== 'artifact-group')
        return false
      if (a.selection.kind !== b.selection.kind)
        return false
      if (a.selection.kind === 'folder' && b.selection.kind === 'folder')
        return a.selection.groupId === b.selection.groupId
      if (a.selection.kind === 'leaf' && b.selection.kind === 'leaf') {
        return a.selection.artifactId === b.selection.artifactId
          && a.selection.revisionId === b.selection.revisionId
          && a.headingId === b.headingId
      }
      return false
    }
    case 'usage':
      return b.kind === 'usage' && a.mode === b.mode
  }
}

/** Whether two history locations are equivalent within sub-location tolerances. */
export function isSameHistoryLocation(
  a: Pick<HistoryEntry, 'target' | 'subLocation'>,
  b: Pick<HistoryEntry, 'target' | 'subLocation'>,
): boolean {
  return isSameHistoryTarget(a.target, b.target) && isSameSubLocation(a.subLocation, b.subLocation)
}

function collapseSegment(
  segment: readonly HistoryEntry[],
  preferVisitId?: string,
): HistoryEntry[] {
  const result: HistoryEntry[] = []
  for (const entry of segment) {
    const prev = result.at(-1)
    if (prev && isSameHistoryLocation(prev, entry)) {
      if (preferVisitId !== undefined && prev.visitId === preferVisitId)
        continue
      result[result.length - 1] = entry
    }
    else {
      result.push(entry)
    }
  }
  return result
}

function collapseAroundIndex(
  list: HistoryEntry[],
  index: number,
): { entries: HistoryEntry[], index: number } {
  const next = [...list]
  let idx = index
  if (idx < 0 || idx >= next.length)
    return { entries: next, index: Math.min(idx, next.length - 1) }

  // Collapse duplicate immediately before `idx` (keeping `next[idx]`).
  while (idx > 0 && isSameHistoryLocation(next[idx - 1]!, next[idx]!)) {
    next.splice(idx - 1, 1)
    idx--
  }
  // Collapse duplicate immediately after `idx` (keeping `next[idx]`).
  while (idx + 1 < next.length && isSameHistoryLocation(next[idx]!, next[idx + 1]!))
    next.splice(idx + 1, 1)

  return { entries: next, index: idx }
}

const INNER_VIEWER_PANES = ['rendered', 'source', 'hex', 'preview', 'table'] as const

function compactViewerPosition(pos: ViewerPosition): ViewerPosition {
  const result: ViewerPosition = {
    outer: { top: pos.outer.top, left: pos.outer.left },
  }
  for (const role of INNER_VIEWER_PANES) {
    const offset = pos[role]
    if (offset !== undefined)
      result[role] = { top: offset.top, left: offset.left }
  }
  return result
}

function compactEntryForPersistence(entry: HistoryEntry): HistoryEntry {
  const target: HistoryTarget = entry.target.kind === 'tab'
    ? {
        kind: 'tab',
        tabType: entry.target.tabType,
        tabId: entry.target.tabId,
        ...(entry.target.workerId !== undefined ? { workerId: entry.target.workerId } : {}),
        workspaceHintId: entry.target.workspaceHintId,
      }
    : entry.target.kind === 'draft'
      ? {
          kind: 'draft',
          draftId: entry.target.draftId,
          workspaceHintId: entry.target.workspaceHintId,
        }
      : {
          kind: 'workspace',
          workspaceId: entry.target.workspaceId,
        }

  let subLocation: TabSubLocation | undefined
  const sub = entry.subLocation
  if (sub !== undefined) {
    switch (sub.kind) {
      case 'chat': {
        const pos = sub.position
        subLocation = {
          kind: 'chat',
          position: pos.kind === 'tail'
            ? { kind: 'tail' }
            : pos.kind === 'anchor'
              ? { kind: 'anchor', seq: pos.seq, offsetWithinRow: pos.offsetWithinRow }
              : {
                  kind: 'message',
                  seq: pos.seq,
                  ...(pos.messageId !== undefined ? { messageId: pos.messageId } : {}),
                },
        }
        break
      }
      case 'file':
        subLocation = {
          kind: 'file',
          ...(sub.filePath !== undefined ? { filePath: sub.filePath } : {}),
          ...(sub.lineRange !== undefined
            ? { lineRange: { startLine: sub.lineRange.startLine, endLine: sub.lineRange.endLine } }
            : {}),
          ...(sub.fragment !== undefined ? { fragment: sub.fragment } : {}),
          ...(sub.viewerPosition !== undefined ? { viewerPosition: compactViewerPosition(sub.viewerPosition) } : {}),
        }
        break
      case 'artifact-group':
        subLocation = {
          kind: 'artifact-group',
          selection: sub.selection.kind === 'folder'
            ? { kind: 'folder', groupId: sub.selection.groupId, relativePath: sub.selection.relativePath }
            : {
                kind: 'leaf',
                artifactId: sub.selection.artifactId,
                revisionId: sub.selection.revisionId,
                relativePath: sub.selection.relativePath,
              },
          ...(sub.headingId !== undefined ? { headingId: sub.headingId } : {}),
          ...(sub.scrollTop !== undefined ? { scrollTop: sub.scrollTop } : {}),
        }
        break
      case 'usage':
        subLocation = { kind: 'usage', mode: sub.mode }
        break
    }
  }

  return {
    visitId: entry.visitId,
    recordedAt: entry.recordedAt,
    target,
    ...(subLocation !== undefined ? { subLocation } : {}),
  }
}

const DEFAULT_VISIT_ID_RE = /^v-(\d+)$/

/**
 * Pure per-window chronological navigation history store.
 *
 * Holds up to `MAX_HISTORY_ENTRIES` entries with separated `committedIndex` and
 * `requestedIndex` (via `activeTraversal`), provisional cycling coalescing with
 * Forward preservation on round-trip, in-place draft promotion and active-tab
 * close repair, and layered chat origin linkage.
 */
export function createNavigationHistoryStore(options?: NavigationHistoryStoreOptions): NavigationHistoryStore {
  const now = options?.now ?? (() => Date.now())
  let visitSeq = 0
  const nextVisitId = options?.nextVisitId ?? (() => `v-${++visitSeq}`)

  const [entries, setEntries] = createSignal<readonly HistoryEntry[]>([])
  const [committedIndex, setCommittedIndex] = createSignal(-1)
  const [provisional, setProvisional] = createSignal<ProvisionalState | null>(null)
  const [activeTraversal, setActiveTraversal] = createSignal<ActiveTraversal | null>(null)
  const [chatOrigins, setChatOrigins] = createSignal<ReadonlyMap<string, ChatOriginRecord>>(new Map())

  let traversalEpoch = 0

  const requestedIndex = (): number => activeTraversal()?.requestedIndex ?? committedIndex()

  const currentEntry = (): HistoryEntry | undefined => {
    const list = entries()
    const idx = committedIndex()
    return idx >= 0 && idx < list.length
      ? list[idx]
      : undefined
  }

  const settleProvisional = (): void => {
    untrack(() => {
      if (provisional() !== null)
        setProvisional(null)
    })
  }

  const arrive = ({ target, subLocation, cause }: ArriveInput): void => {
    if (cause === 'traversal')
      return

    untrack(() => batch(() => {
      if (activeTraversal() !== null)
        setActiveTraversal(null)

      const list = entries()
      const idx = committedIndex()
      const prov = provisional()

      const makeEntry = (): HistoryEntry => ({
        visitId: nextVisitId(),
        target,
        ...(subLocation !== undefined ? { subLocation } : {}),
        recordedAt: now(),
      })

      if (cause === 'repair') {
        const replacement = makeEntry()
        if (list.length === 0 || idx < 0) {
          setEntries([replacement])
          setCommittedIndex(0)
          setProvisional(null)
          return
        }
        const next = [...list]
        next[idx] = replacement
        const collapsed = collapseAroundIndex(next, idx)
        setEntries(collapsed.entries)
        setCommittedIndex(collapsed.index)
        setProvisional(null)
        return
      }

      if (cause === 'cycle' || cause === 'attention-cycle') {
        if (list.length === 0 || idx < 0) {
          setEntries([makeEntry()])
          setCommittedIndex(0)
          setProvisional(null)
          return
        }
        const current = list[idx]
        if (current && isSameHistoryLocation(current, { target, subLocation }))
          return

        // Already cycling provisionally: either round-trip back to origin (restoring savedForward)
        // or replace the provisional entry in place.
        if (prov !== null && prov.entryIndex === idx) {
          const originEntry = prov.prevIndex >= 0 && prov.prevIndex < list.length
            ? list[prov.prevIndex]
            : undefined
          if (originEntry && isSameHistoryLocation(originEntry, { target, subLocation })) {
            const restored = [
              ...list.slice(0, prov.prevIndex + 1),
              ...prov.savedForward,
            ]
            const collapsed = collapseAroundIndex(restored, prov.prevIndex)
            setEntries(collapsed.entries)
            setCommittedIndex(collapsed.index)
            setProvisional(null)
            return
          }
          const replaced = [...list]
          replaced[idx] = makeEntry()
          setEntries(replaced)
          setProvisional({ ...prov, cause })
          return
        }

        // First cycle step from a settled entry: snapshot Forward and append provisional entry.
        const savedForward = list.slice(idx + 1)
        const next = [...list.slice(0, idx + 1), makeEntry()]
        let nextIdx = next.length - 1
        let prevIndex = idx
        if (next.length > MAX_HISTORY_ENTRIES) {
          const excess = next.length - MAX_HISTORY_ENTRIES
          next.splice(0, excess)
          nextIdx -= excess
          prevIndex -= excess
        }
        setEntries(next)
        setCommittedIndex(nextIdx)
        setProvisional(prevIndex >= 0
          ? { entryIndex: nextIdx, prevIndex, savedForward, cause }
          : null)
        return
      }

      // Direct settled arrival ('visit' | 'external').
      if (prov !== null)
        setProvisional(null)

      if (idx >= 0 && idx < list.length && isSameHistoryLocation(list[idx]!, { target, subLocation }))
        return

      const base = idx >= 0
        ? list.slice(0, idx + 1)
        : []
      const next = [...base, makeEntry()]
      if (next.length > MAX_HISTORY_ENTRIES)
        next.splice(0, next.length - MAX_HISTORY_ENTRIES)
      setEntries(next)
      setCommittedIndex(next.length - 1)
    }))
  }

  const updateCurrentSubLocation = (target: HistoryTarget, subLocation: TabSubLocation): void => {
    untrack(() => {
      const list = entries()
      const idx = committedIndex()
      if (idx < 0 || idx >= list.length)
        return
      const curr = list[idx]!
      if (!isSameHistoryTarget(curr.target, target))
        return

      batch(() => {
        const next = [...list]
        next[idx] = { ...curr, subLocation }
        if (provisional() === null) {
          const collapsed = collapseAroundIndex(next, idx)
          setEntries(collapsed.entries)
          setCommittedIndex(collapsed.index)
        }
        else {
          setEntries(next)
        }
      })
    })
  }

  const rewriteEntriesAndCollapse = (
    matches: (entry: HistoryEntry) => boolean,
    rewrite: (entry: HistoryEntry) => HistoryEntry,
  ): boolean => {
    const list = entries()
    const prov = provisional()
    const hasMatch = list.some(matches)
      || (prov?.savedForward.some(matches) ?? false)
    if (!hasMatch)
      return false

    batch(() => {
      const rewritten = list.map(rewrite)
      const idx = committedIndex()
      const active = activeTraversal()
      const deduped: HistoryEntry[] = []
      const oldToNew: number[] = Array.from({ length: rewritten.length })
      for (let i = 0; i < rewritten.length; i++) {
        const entry = rewritten[i]!
        const prev = deduped.at(-1)
        if (prev && isSameHistoryLocation(prev, entry)) {
          const targetSlot = deduped.length - 1
          if (i === idx || (active !== null && i === active.requestedIndex && oldToNew[idx] !== targetSlot))
            deduped[targetSlot] = entry
          oldToNew[i] = targetSlot
        }
        else {
          oldToNew[i] = deduped.length
          deduped.push(entry)
        }
      }

      const nextIdx = deduped.length === 0 || idx < 0 || idx >= oldToNew.length
        ? -1
        : oldToNew[idx]!
      setEntries(deduped)
      setCommittedIndex(nextIdx)

      if (prov) {
        const nextEntryIdx = prov.entryIndex >= 0 && prov.entryIndex < oldToNew.length
          ? oldToNew[prov.entryIndex]!
          : nextIdx
        const nextPrevIdx = prov.prevIndex >= 0 && prov.prevIndex < oldToNew.length
          ? oldToNew[prov.prevIndex]!
          : -1
        if (nextPrevIdx < 0 || nextEntryIdx <= nextPrevIdx) {
          setProvisional(null)
        }
        else {
          setProvisional({
            ...prov,
            entryIndex: nextEntryIdx,
            prevIndex: nextPrevIdx,
            savedForward: collapseSegment(prov.savedForward.map(rewrite)),
          })
        }
      }

      if (active) {
        const nextReqIdx = active.requestedIndex >= 0 && active.requestedIndex < oldToNew.length
          ? oldToNew[active.requestedIndex]!
          : nextIdx
        const nextReqEntry = nextReqIdx >= 0 && nextReqIdx < deduped.length
          ? deduped[nextReqIdx]
          : undefined
        setActiveTraversal(nextReqEntry
          ? { ...active, requestedIndex: nextReqIdx, entry: nextReqEntry }
          : null)
      }
    })
    return true
  }

  const promoteDraftToTab = (draftId: string, tab: PromotedTabInfo): void => {
    untrack(() => {
      rewriteEntriesAndCollapse(
        entry => entry.target.kind === 'draft' && entry.target.draftId === draftId,
        (entry) => {
          if (entry.target.kind !== 'draft' || entry.target.draftId !== draftId)
            return entry
          return {
            ...entry,
            target: {
              kind: 'tab',
              tabType: tab.type,
              tabId: tab.id,
              ...(tab.workerId !== undefined ? { workerId: tab.workerId } : {}),
              workspaceHintId: tab.workspaceId,
            },
          }
        },
      )
    })
  }

  const replaceTabId = (
    retiredTabId: string,
    replacementTabId: string,
    workspaceId: string,
    workerId?: string,
  ): void => {
    if (!retiredTabId || !replacementTabId || retiredTabId === replacementTabId)
      return
    untrack(() => {
      rewriteEntriesAndCollapse(
        entry => entry.target.kind === 'tab'
          && entry.target.tabType === TabType.AGENT
          && entry.target.tabId === retiredTabId,
        (entry) => {
          if (
            entry.target.kind !== 'tab'
            || entry.target.tabType !== TabType.AGENT
            || entry.target.tabId !== retiredTabId
          ) {
            return entry
          }
          const nextWorkerId = workerId ?? entry.target.workerId
          return {
            ...entry,
            target: {
              kind: 'tab',
              tabType: entry.target.tabType,
              tabId: replacementTabId,
              ...(nextWorkerId !== undefined ? { workerId: nextWorkerId } : {}),
              workspaceHintId: workspaceId || entry.target.workspaceHintId,
            },
          }
        },
      )

      const origins = chatOrigins()
      const retiredOrigin = origins.get(retiredTabId)
      if (retiredOrigin) {
        const nextOrigins = new Map(origins)
        nextOrigins.delete(retiredTabId)
        if (!nextOrigins.has(replacementTabId))
          nextOrigins.set(replacementTabId, retiredOrigin)
        setChatOrigins(nextOrigins)
      }
    })
  }

  const pruneWalkedSegment = (
    list: readonly HistoryEntry[],
    pivotIdx: number,
    rawTargetIdx: number,
    isReachable: (entry: HistoryEntry) => boolean,
    preferMiddleVisitId?: string,
  ): { entries: HistoryEntry[], targetIndex: number, pivotIndex: number, collapsedPreferIndex?: number } | null => {
    const lo = Math.min(pivotIdx, rawTargetIdx)
    const hi = Math.max(pivotIdx, rawTargetIdx)
    const leftEnd = list[lo]!
    const rightEnd = list[hi]!
    const pivotReachable = isReachable(list[pivotIdx]!)

    const prefix = list.slice(0, lo)
    const middle = collapseSegment(list.slice(lo + 1, hi).filter(isReachable), preferMiddleVisitId)
    const suffix = list.slice(hi + 1)

    const canCollapseLeft = lo === rawTargetIdx || pivotReachable
    const canCollapseRight = hi === rawTargetIdx || pivotReachable

    let collapsedTo: 'left' | 'right' | undefined
    if (canCollapseLeft) {
      while (middle.length > 0 && isSameHistoryLocation(leftEnd, middle[0]!)) {
        const dropped = middle.shift()!
        if (preferMiddleVisitId !== undefined && dropped.visitId === preferMiddleVisitId)
          collapsedTo = 'left'
      }
    }
    if (canCollapseRight) {
      while (middle.length > 0 && isSameHistoryLocation(middle.at(-1)!, rightEnd)) {
        const dropped = middle.pop()!
        if (preferMiddleVisitId !== undefined && dropped.visitId === preferMiddleVisitId)
          collapsedTo = 'right'
      }
    }

    if (middle.length === 0 && pivotReachable && isSameHistoryLocation(leftEnd, rightEnd))
      return null

    const rebuilt = [...prefix, leftEnd, ...middle, rightEnd, ...suffix]
    const loIndex = prefix.length
    const hiIndex = prefix.length + 1 + middle.length
    const collapsedPreferIndex = collapsedTo === 'left'
      ? loIndex
      : collapsedTo === 'right'
        ? hiIndex
        : undefined
    return rawTargetIdx < pivotIdx
      ? {
          entries: rebuilt,
          targetIndex: loIndex,
          pivotIndex: hiIndex,
          ...(collapsedPreferIndex !== undefined ? { collapsedPreferIndex } : {}),
        }
      : {
          entries: rebuilt,
          targetIndex: hiIndex,
          pivotIndex: loIndex,
          ...(collapsedPreferIndex !== undefined ? { collapsedPreferIndex } : {}),
        }
  }

  const beginStep = (
    spec: BeginStepSpec,
    isReachable: (entry: HistoryEntry) => boolean,
  ): BeginStepResult | null => {
    let result: BeginStepResult | null = null
    untrack(() => batch(() => {
      // Finalize any provisional entry first so pressing Back on provisional E keeps E in Forward.
      if (provisional() !== null)
        setProvisional(null)

      const list = entries()
      const active = activeTraversal()
      const baseCommitted = committedIndex()
      const pivotIdx = active ? active.requestedIndex : baseCommitted
      if (list.length === 0 || pivotIdx < 0 || pivotIdx >= list.length) {
        if (!active)
          setActiveTraversal(null)
        return
      }

      const pivot = list[pivotIdx]!
      const pivotReachable = isReachable(pivot)
      let rawTargetIdx = -1
      let direction: -1 | 1 = -1

      if ('direction' in spec) {
        direction = spec.direction
        for (let i = pivotIdx + direction; i >= 0 && i < list.length; i += direction) {
          const candidate = list[i]!
          if (!isReachable(candidate))
            continue
          if (pivotReachable && isSameHistoryLocation(candidate, pivot))
            continue
          rawTargetIdx = i
          break
        }
      }
      else {
        if (pivot.visitId === spec.visitId) {
          if (!active)
            setActiveTraversal(null)
          return
        }
        const found = list.findIndex(e => e.visitId === spec.visitId)
        if (found >= 0 && found !== pivotIdx && isReachable(list[found]!)) {
          rawTargetIdx = found
          direction = found < pivotIdx ? -1 : 1
        }
      }

      if (rawTargetIdx < 0) {
        if (!active)
          setActiveTraversal(null)
        return
      }

      const prevCommittedVisitId = active ? list[baseCommitted]?.visitId : undefined
      const pruned = pruneWalkedSegment(list, pivotIdx, rawTargetIdx, isReachable, prevCommittedVisitId)
      if (!pruned) {
        if (!active)
          setActiveTraversal(null)
        return
      }

      let nextCommitted = pruned.pivotIndex
      if (active) {
        const relocated = prevCommittedVisitId !== undefined
          ? pruned.entries.findIndex(e => e.visitId === prevCommittedVisitId)
          : -1
        nextCommitted = relocated >= 0
          ? relocated
          : (pruned.collapsedPreferIndex ?? pruned.pivotIndex)
      }

      setEntries(pruned.entries)
      setCommittedIndex(nextCommitted)

      const targetEntry = pruned.entries[pruned.targetIndex]!
      const epoch = ++traversalEpoch
      setActiveTraversal({
        epoch,
        requestedIndex: pruned.targetIndex,
        entry: targetEntry,
        direction,
      })
      result = { epoch, entry: targetEntry, direction }
    }))
    return result
  }

  const commitStep = (epoch: number, resolvedSubLocation?: TabSubLocation): boolean => untrack(() => {
    const active = activeTraversal()
    if (!active || active.epoch !== epoch)
      return false
    batch(() => {
      const list = [...entries()]
      const targetIdx = active.requestedIndex
      if (targetIdx < 0 || targetIdx >= list.length) {
        setActiveTraversal(null)
        return
      }
      if (resolvedSubLocation !== undefined)
        list[targetIdx] = { ...list[targetIdx]!, subLocation: resolvedSubLocation }
      const collapsed = collapseAroundIndex(list, targetIdx)
      setEntries(collapsed.entries)
      setCommittedIndex(collapsed.index)
      setActiveTraversal(null)
    })
    return true
  })

  const abortStep = (epoch: number, opts?: { prune?: boolean }): boolean => untrack(() => {
    const active = activeTraversal()
    if (!active || active.epoch !== epoch)
      return false
    batch(() => {
      if (opts?.prune) {
        const list = [...entries()]
        const deadIdx = active.requestedIndex
        if (deadIdx >= 0 && deadIdx < list.length) {
          list.splice(deadIdx, 1)
          let nextCommitted = committedIndex()
          if (deadIdx < nextCommitted)
            nextCommitted--
          else if (deadIdx === nextCommitted)
            nextCommitted = Math.min(nextCommitted, list.length - 1)
          const collapsed = list.length > 0 && nextCommitted >= 0
            ? collapseAroundIndex(list, nextCommitted)
            : { entries: list, index: list.length === 0 ? -1 : 0 }
          setEntries(collapsed.entries)
          setCommittedIndex(collapsed.index)
        }
      }
      setActiveTraversal(null)
    })
    return true
  })

  const peekReachable = (
    direction: -1 | 1,
    isReachable: (entry: HistoryEntry) => boolean,
  ): HistoryEntry | undefined => {
    const list = entries()
    const idx = committedIndex()
    if (list.length === 0 || idx < 0 || idx >= list.length)
      return undefined
    const curr = list[idx]!
    const currentReachable = isReachable(curr)
    for (let i = idx + direction; i >= 0 && i < list.length; i += direction) {
      const candidate = list[i]!
      if (!isReachable(candidate))
        continue
      if (currentReachable && isSameHistoryLocation(candidate, curr))
        continue
      return candidate
    }
    return undefined
  }

  const listReachable = (
    isReachable: (entry: HistoryEntry) => boolean,
    limit = 20,
  ): NavigationHistoryList => {
    const list = entries()
    const idx = committedIndex()
    if (list.length === 0 || idx < 0 || idx >= list.length || limit <= 0)
      return { forward: [], current: undefined, back: [] }

    const curr = list[idx]!
    const current = isReachable(curr) ? curr : undefined

    const beforeChrono = collapseSegment(list.slice(0, idx).filter(isReachable))
    const afterChrono = collapseSegment(list.slice(idx + 1).filter(isReachable))

    if (current) {
      while (beforeChrono.length > 0 && isSameHistoryLocation(beforeChrono.at(-1)!, current))
        beforeChrono.pop()
      while (afterChrono.length > 0 && isSameHistoryLocation(afterChrono[0]!, current))
        afterChrono.shift()
    }

    const budget = Math.max(0, limit - (current ? 1 : 0))
    const half = Math.floor(budget / 2)
    let forwardCount = Math.min(afterChrono.length, half)
    const backCount = Math.min(beforeChrono.length, budget - forwardCount)
    const remaining = budget - forwardCount - backCount
    if (remaining > 0 && forwardCount < afterChrono.length)
      forwardCount = Math.min(afterChrono.length, forwardCount + remaining)

    // Keep entries closest to `current`: nearest forward entries are at the start of `afterChrono`,
    // nearest back entries are at the end of `beforeChrono`.
    const forward = afterChrono.slice(0, forwardCount).reverse()
    const back = beforeChrono.slice(beforeChrono.length - backCount).reverse()

    return { forward, current, back }
  }

  const recordChatOrigin = (tabId: string, origin: ChatOriginRecord): void => {
    setChatOrigins((prev) => {
      const next = new Map(prev)
      next.set(tabId, origin)
      return next
    })
  }

  const getChatOrigin = (tabId: string): ChatOriginRecord | undefined => chatOrigins().get(tabId)

  const clearChatOrigin = (tabId: string): void => {
    setChatOrigins((prev) => {
      if (!prev.has(tabId))
        return prev
      const next = new Map(prev)
      next.delete(tabId)
      return next
    })
  }

  const hasVisit = (visitId: string): boolean => entries().some(e => e.visitId === visitId)

  const exportPersisted = (browserTabId: string): PersistedNavigationHistoryV1 => {
    const list = entries()
    const idx = committedIndex()
    if (list.length === 0 || idx < 0) {
      return {
        version: 1,
        browserTabId,
        committedIndex: -1,
        entries: [],
      }
    }

    let start = 0
    let end = list.length
    if (list.length > MAX_PERSISTED_HISTORY_ENTRIES) {
      const half = Math.floor(MAX_PERSISTED_HISTORY_ENTRIES / 2)
      start = Math.max(0, idx - half)
      end = start + MAX_PERSISTED_HISTORY_ENTRIES
      if (end > list.length) {
        end = list.length
        start = Math.max(0, end - MAX_PERSISTED_HISTORY_ENTRIES)
      }
    }

    const sliced = list.slice(start, end).map(compactEntryForPersistence)
    const persistedIndex = Math.max(0, Math.min(idx - start, sliced.length - 1))

    return {
      version: 1,
      browserTabId,
      committedIndex: persistedIndex,
      entries: sliced,
    }
  }

  const hydratePersisted = (payload: PersistedNavigationHistoryV1, browserTabId: string): boolean => {
    if (payload.version !== 1 || payload.browserTabId !== browserTabId || !Array.isArray(payload.entries))
      return false
    const compact = payload.entries.slice(-MAX_PERSISTED_HISTORY_ENTRIES).map(compactEntryForPersistence)
    const nextIdx = compact.length === 0
      ? -1
      : Math.max(0, Math.min(payload.committedIndex, compact.length - 1))

    // Advance default visit ID counter past any hydrated `v-N` IDs so future IDs stay unique.
    for (const entry of compact) {
      const match = DEFAULT_VISIT_ID_RE.exec(entry.visitId)
      if (match) {
        const parsed = Number(match[1])
        if (Number.isSafeInteger(parsed) && parsed > visitSeq)
          visitSeq = parsed
      }
    }

    batch(() => {
      setEntries(compact)
      setCommittedIndex(nextIdx)
      setProvisional(null)
      setActiveTraversal(null)
    })
    return true
  }

  const reset = (): void => {
    batch(() => {
      setEntries([])
      setCommittedIndex(-1)
      setProvisional(null)
      setActiveTraversal(null)
      setChatOrigins(new Map())
    })
  }

  return {
    entries,
    committedIndex,
    requestedIndex,
    currentEntry,
    provisional,
    activeTraversal,
    arrive,
    settleProvisional,
    updateCurrentSubLocation,
    promoteDraftToTab,
    replaceTabId,
    beginStep,
    commitStep,
    abortStep,
    peekReachable,
    listReachable,
    recordChatOrigin,
    getChatOrigin,
    clearChatOrigin,
    hasVisit,
    exportPersisted,
    hydratePersisted,
    reset,
  }
}
