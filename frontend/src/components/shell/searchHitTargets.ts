import type { LevelKey } from '~/components/memory/levelKeys'
import type { MemoryTarget } from '~/components/memory/memoryShell'
import type { MemoryHitTarget, SearchHit } from '~/generated/proto/leapmux/v1/search_pb'
import type { FileNavigationRequest } from '~/lib/linkFragments'
import { createSignal, onCleanup } from 'solid-js'
import { USER_LEVEL } from '~/components/memory/levelKeys'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { parseSearchQuery } from '~/lib/search/queryParser'

export interface FileSearchWindowRequest {
  readonly workerId: string
  readonly filePath: string
  readonly aroundByteOffset: number
  readonly matchEndByteOffset?: number | undefined
  readonly targetLine: number
  readonly query?: string | undefined
  readonly nonce: number
}

export interface ArtifactSearchQueryRequest {
  readonly workerId: string
  readonly artifactId: string
  readonly revisionId?: string | undefined
  readonly query: string
  readonly matchedInSource?: boolean | undefined
  readonly nonce: number
}

/**
 * Return false for closed chats that have no live successor tab to open.
 * Keeps Global Search open on Enter / double-click so the user stays in the preview.
 */
export function isOpenableSearchHit(hit: SearchHit): boolean {
  if (hit.target.case === 'chat' && hit.isClosed) {
    return Boolean(hit.target.value.isHistoricalAttempt && hit.target.value.liveAgentId)
  }
  return true
}

export interface PendingSearchJumps {
  readonly fileSearchWindow: {
    readonly active: () => FileSearchWindowRequest | undefined
    readonly set: (req: FileSearchWindowRequest | undefined) => void
    readonly nextNonce: () => number
    readonly onConsumed: (nonce: number) => void
  }
  readonly artifactSearchQuery: {
    readonly active: () => ArtifactSearchQueryRequest | undefined
    readonly set: (req: ArtifactSearchQueryRequest | undefined) => void
    readonly nextNonce: () => number
    readonly onConsumed: (nonce: number) => void
  }
  readonly clear: () => void
}

/**
 * Own the pending Global Search handoffs for FileViewer and ArtifactTabView,
 * clearing each immediately after consumption and wiping both on logout,
 * account switch, or account data deletion.
 */
export function createPendingSearchJumps(opts?: {
  onAccountEnd?: (listener: () => void) => () => void
}): PendingSearchJumps {
  let fileWindowNonce = 0
  let artifactQueryNonce = 0
  const [activeFileWindow, setActiveFileWindow] = createSignal<FileSearchWindowRequest | undefined>(undefined)
  const [activeArtifactQuery, setActiveArtifactQuery] = createSignal<ArtifactSearchQueryRequest | undefined>(undefined)

  const clear = (): void => {
    setActiveFileWindow(undefined)
    setActiveArtifactQuery(undefined)
  }

  if (opts?.onAccountEnd)
    onCleanup(opts.onAccountEnd(clear))
  onCleanup(onStorageAccountChange(clear))

  return {
    fileSearchWindow: {
      active: activeFileWindow,
      set: req => setActiveFileWindow(req),
      nextNonce: () => ++fileWindowNonce,
      onConsumed: (nonce: number) => {
        if (activeFileWindow()?.nonce === nonce)
          setActiveFileWindow(undefined)
      },
    },
    artifactSearchQuery: {
      active: activeArtifactQuery,
      set: req => setActiveArtifactQuery(req),
      nextNonce: () => ++artifactQueryNonce,
      onConsumed: (nonce: number) => {
        if (activeArtifactQuery()?.nonce === nonce)
          setActiveArtifactQuery(undefined)
      },
    },
    clear,
  }
}

export interface CodeHitOpenPlan {
  readonly path: string
  readonly at: {
    readonly workerId: string
    readonly workingDir: string
  }
  readonly target?: FileNavigationRequest | undefined
  readonly windowRequest: FileSearchWindowRequest
}

/**
 * Strip structured query filters (e.g. `versions:all`, `type:code`, `is:closed`)
 * before forwarding a Global Search query into an in-pane Find bar.
 */
export function extractHighlightQuery(rawQuery: string): string {
  const trimmed = rawQuery.trim()
  if (!trimmed)
    return ''
  const parsed = parseSearchQuery(trimmed)
  if (parsed.positiveTerms.length > 0)
    return parsed.positiveTerms.join(' ')
  return trimmed
}

/**
 * Build the `tabOps.handleFileOpen` arguments and `FileViewer.searchWindowRequest`
 * payload for a Global Search code hit.
 */
export function buildCodeHitOpenPlan(
  hit: SearchHit,
  rawQuery: string,
  nonce: number,
): CodeHitOpenPlan | null {
  if (hit.target.case !== 'code')
    return null
  const codeTarget = hit.target.value
  const line = hit.locator?.line ?? 0
  const targetLine = line > 0 ? line : 1
  const aroundByteOffset = Number(hit.locator?.startByte ?? 0n)
  const rawEndByte = hit.locator?.endByte ? Number(hit.locator.endByte) : undefined
  const matchEndByteOffset = rawEndByte !== undefined && rawEndByte >= aroundByteOffset
    ? rawEndByte
    : undefined
  const highlightQuery = extractHighlightQuery(rawQuery)

  return {
    path: codeTarget.absPath,
    at: {
      workerId: hit.workerId,
      workingDir: codeTarget.rootPath,
    },
    ...(line > 0 ? { target: { lineRange: { startLine: line, endLine: line }, fragment: `L${line}` } } : {}),
    windowRequest: {
      workerId: hit.workerId,
      filePath: codeTarget.absPath,
      aroundByteOffset,
      ...(matchEndByteOffset !== undefined ? { matchEndByteOffset } : {}),
      targetLine,
      ...(highlightQuery ? { query: highlightQuery } : {}),
      nonce,
    },
  }
}

/**
 * Build the pending `ArtifactTabView.searchQuery` payload for a Global Search artifact hit.
 */
export function buildArtifactSearchQuery(
  hit: SearchHit,
  rawQuery: string,
  nonce: number,
): ArtifactSearchQueryRequest | undefined {
  if (hit.target.case !== 'artifact')
    return undefined
  const artTarget = hit.target.value
  if (artTarget.isGroup || !artTarget.artifactId)
    return undefined
  const query = extractHighlightQuery(rawQuery)
  if (!query)
    return undefined
  return {
    workerId: hit.workerId,
    artifactId: artTarget.artifactId,
    ...(artTarget.revisionId ? { revisionId: artTarget.revisionId } : {}),
    query,
    ...(artTarget.matchedInSource ? { matchedInSource: true } : {}),
    nonce,
  }
}

/**
 * Map a `MemoryHitTarget` from `WorkerSearchService/SearchMemory` into the
 * `MemoryTarget` shape expected by `openMemory(...)`.
 */
export function memoryTargetFromSearchHit(target: MemoryHitTarget): MemoryTarget {
  if (target.isRole && target.entryId.startsWith('role:')) {
    return { level: target.entryId as LevelKey }
  }
  const rawLevel = target.level.trim()
  let level: LevelKey | undefined
  if (rawLevel === 'user' || rawLevel === 'user:') {
    level = USER_LEVEL
  }
  else if (
    rawLevel.startsWith('repository:')
    || rawLevel.startsWith('workspace:')
    || rawLevel.startsWith('role:')
  ) {
    level = rawLevel as LevelKey
  }
  const entryId = !target.isInstruction && !target.isRole && target.entryId
    ? target.entryId
    : undefined
  return {
    ...(level ? { level } : {}),
    ...(entryId ? { entryId } : {}),
  }
}
