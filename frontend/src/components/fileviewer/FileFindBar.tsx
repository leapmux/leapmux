import type { NumberedFileLine } from '~/components/chat/model/readFileResult'
import type { FindMatcherOptions } from '~/lib/search/documentHighlights'
import { createEffect, createMemo, createSignal, on, onCleanup, onMount } from 'solid-js'
import { collectSearchStream, streamSearchCode } from '~/api/workerSearch'
import { PaneFindBar } from '~/components/common/PaneFindBar'
import { SEARCH_DEBOUNCE_MS } from '~/generated/contracts/search'
import { SearchCaseMode, SearchQueryMode, SearchResultMode, SearchSort } from '~/generated/proto/leapmux/v1/search_pb'
import {
  buildFindMatcher,
  clearPaneHighlights,
  collectTextRangesInRoot,
  setPaneHighlights,
} from '~/lib/search/documentHighlights'

export interface FileFindMatch {
  readonly line: number
  readonly byteOffset?: number | undefined
  readonly matchEndByteOffset?: number | undefined
}

export type FileFindNavigateReason = 'initial' | 'search' | 'step'

export interface FileFindBarProps {
  readonly ownerId: string
  readonly workerId: string
  readonly filePath: string
  readonly lines: readonly NumberedFileLine[]
  readonly isTruncated: boolean
  readonly containerEl: () => HTMLElement | undefined
  readonly initialQuery?: string | undefined
  readonly initialTargetLine?: number | undefined
  readonly focusNonce?: number | undefined
  readonly onNavigateMatch: (match: FileFindMatch, query: string, opts: FindMatcherOptions, reason?: FileFindNavigateReason) => void
  readonly onRegisterReapply?: ((reapply: () => void) => void) | undefined
  readonly onClose: () => void
  readonly streamCodeFn?: typeof streamSearchCode | undefined
}

export function FileFindBar(props: FileFindBarProps) {
  const [query, setQuery] = createSignal(props.initialQuery ?? '')
  const [composing, setComposing] = createSignal(false)
  const [caseSensitive, setCaseSensitive] = createSignal(false)
  const [wholeWord, setWholeWord] = createSignal(false)
  const [regexMode, setRegexMode] = createSignal(false)
  const [matches, setMatches] = createSignal<readonly FileFindMatch[]>([])
  const [activeIndex, setActiveIndex] = createSignal(-1)
  const [loading, setLoading] = createSignal(false)

  let activeAbort: AbortController | null = null
  let debounceTimer: ReturnType<typeof setTimeout> | null = null
  let pendingInitialTargetLine: number | undefined = props.initialTargetLine
  let pendingInitialAutoNav = Boolean(props.initialQuery)
  let cachedRanges: Range[] = []
  let highlightScheduled = false
  let disposed = false

  const matcherOptions = createMemo<FindMatcherOptions>(() => ({
    caseSensitive: caseSensitive(),
    wholeWord: wholeWord(),
    regex: regexMode(),
  }))

  const activeLineRangesFrom = (ranges: readonly Range[], active: FileFindMatch | undefined): Range[] => {
    if (!active)
      return []
    const lineStr = String(active.line)
    const activeRanges: Range[] = []
    for (const r of ranges) {
      const hostEl = r.commonAncestorContainer.nodeType === Node.ELEMENT_NODE
        ? (r.commonAncestorContainer as Element)
        : r.commonAncestorContainer.parentElement
      if (hostEl?.closest(`[data-line-num="${lineStr}"]`)) {
        activeRanges.push(r)
      }
    }
    return activeRanges
  }

  const applyHighlights = (): void => {
    highlightScheduled = false
    if (disposed)
      return
    const root = props.containerEl()
    const q = query().trim()
    if (!root || !q) {
      cachedRanges = []
      clearPaneHighlights(props.ownerId)
      return
    }
    const matcher = buildFindMatcher(q, matcherOptions())
    if (!matcher) {
      cachedRanges = []
      clearPaneHighlights(props.ownerId)
      return
    }
    cachedRanges = collectTextRangesInRoot(root, matcher)
    const active = matches()[activeIndex()]
    setPaneHighlights(props.ownerId, cachedRanges, activeLineRangesFrom(cachedRanges, active))
  }

  const scheduleHighlights = (): void => {
    if (highlightScheduled || disposed)
      return
    highlightScheduled = true
    queueMicrotask(applyHighlights)
  }

  const applyActiveHighlightOnly = (): void => {
    if (disposed)
      return
    if (cachedRanges.length === 0) {
      scheduleHighlights()
      return
    }
    const active = matches()[activeIndex()]
    setPaneHighlights(props.ownerId, cachedRanges, activeLineRangesFrom(cachedRanges, active))
  }

  createEffect(on(() => [props.initialQuery, props.initialTargetLine] as const, ([nextQuery, nextTargetLine]) => {
    if (nextTargetLine !== undefined)
      pendingInitialTargetLine = nextTargetLine
    if (nextQuery !== undefined && nextQuery !== query()) {
      pendingInitialAutoNav = true
      setQuery(nextQuery)
      return
    }
    // Same-query jump to a different target line: update activeIndex and navigate immediately.
    if (nextTargetLine !== undefined) {
      const list = matches()
      const matchedIdx = list.findIndex(m => m.line === nextTargetLine)
      if (matchedIdx >= 0) {
        pendingInitialTargetLine = undefined
        pendingInitialAutoNav = false
        setActiveIndex(matchedIdx)
        props.onNavigateMatch(list[matchedIdx]!, query().trim(), matcherOptions(), 'initial')
        applyActiveHighlightOnly()
      }
    }
  }, { defer: true }))

  const pickInitialIndex = (found: readonly FileFindMatch[]): number => {
    if (found.length === 0)
      return -1
    if (pendingInitialTargetLine !== undefined) {
      const targetLine = pendingInitialTargetLine
      pendingInitialTargetLine = undefined
      const matchedIdx = found.findIndex(m => m.line === targetLine)
      if (matchedIdx >= 0)
        return matchedIdx
    }
    return 0
  }

  onMount(() => {
    props.onRegisterReapply?.(applyHighlights)
  })

  const cancelRun = (): void => {
    if (debounceTimer !== null) {
      clearTimeout(debounceTimer)
      debounceTimer = null
    }
    if (activeAbort) {
      activeAbort.abort()
      activeAbort = null
    }
  }

  onCleanup(() => {
    disposed = true
    cachedRanges = []
    cancelRun()
    clearPaneHighlights(props.ownerId)
  })

  const runSearch = async (q: string, opts: FindMatcherOptions): Promise<void> => {
    cancelRun()
    const trimmed = q.trim()
    if (!trimmed) {
      cachedRanges = []
      setMatches([])
      setActiveIndex(-1)
      setLoading(false)
      clearPaneHighlights(props.ownerId)
      return
    }

    if (!props.isTruncated) {
      const matcher = buildFindMatcher(trimmed, opts)
      const localMatches: FileFindMatch[] = []
      if (matcher) {
        for (const ln of props.lines) {
          if (ln.num === null)
            continue
          const hits = matcher(ln.text)
          for (let i = 0; i < hits.length; i++) {
            localMatches.push({ line: ln.num })
          }
        }
      }
      setMatches(localMatches)
      const isInitial = pendingInitialAutoNav || pendingInitialTargetLine !== undefined
      pendingInitialAutoNav = false
      const nextIdx = pickInitialIndex(localMatches)
      setActiveIndex(nextIdx)
      if (nextIdx >= 0) {
        props.onNavigateMatch(localMatches[nextIdx]!, trimmed, opts, isInitial ? 'initial' : 'search')
      }
      scheduleHighlights()
      return
    }

    // Large truncated file (>1 MiB): pass the exact file path as a single-file root
    // so codeindex scans only this file without basename glob collisions or metacharacter failures.
    const abortCtrl = new AbortController()
    activeAbort = abortCtrl
    setLoading(true)
    try {
      const streamFn = props.streamCodeFn ?? streamSearchCode
      const collected = await collectSearchStream(
        streamFn(
          props.workerId,
          {
            common: {
              rawQuery: trimmed,
              queryMode: opts.regex ? SearchQueryMode.REGEX : SearchQueryMode.LITERAL,
              caseMode: opts.caseSensitive ? SearchCaseMode.SENSITIVE : SearchCaseMode.INSENSITIVE,
              wholeWord: Boolean(opts.wholeWord),
              sort: SearchSort.SOURCE,
              resultMode: SearchResultMode.MATCH_LOCATIONS,
              limit: 500,
              exhaustive: true,
            },
            roots: props.filePath ? [props.filePath] : [],
            noIgnore: true,
            includeHidden: true,
          },
          abortCtrl.signal,
        ),
        undefined,
        abortCtrl.signal,
      )
      if (abortCtrl.signal.aborted)
        return
      const remoteMatches: FileFindMatch[] = []
      for (const h of collected.hits) {
        if (h.target.case === 'code' && h.target.value.absPath && h.target.value.absPath !== props.filePath) {
          continue
        }
        const line = h.locator?.line ?? 1
        remoteMatches.push({
          line,
          byteOffset: h.locator ? Number(h.locator.startByte) : undefined,
          matchEndByteOffset: h.locator ? Number(h.locator.endByte) : undefined,
        })
      }
      setMatches(remoteMatches)
      const isInitial = pendingInitialAutoNav || pendingInitialTargetLine !== undefined
      pendingInitialAutoNav = false
      const nextIdx = pickInitialIndex(remoteMatches)
      setActiveIndex(nextIdx)
      if (nextIdx >= 0) {
        props.onNavigateMatch(remoteMatches[nextIdx]!, trimmed, opts, isInitial ? 'initial' : 'search')
      }
      scheduleHighlights()
    }
    catch {
      // Ignore abort / stream errors on close.
    }
    finally {
      if (activeAbort === abortCtrl) {
        activeAbort = null
        setLoading(false)
      }
    }
  }

  createEffect(() => {
    const q = query()
    const opts = matcherOptions()
    const _trunc = props.isTruncated
    if (!_trunc) {
      // Track props.lines only for non-truncated files where matches are scanned locally.
      void props.lines
    }
    if (composing())
      return
    cancelRun()
    if (!q.trim()) {
      void runSearch('', opts)
      return
    }
    if (!_trunc) {
      void runSearch(q, opts)
      return
    }
    debounceTimer = setTimeout(() => {
      debounceTimer = null
      void runSearch(q, opts)
    }, SEARCH_DEBOUNCE_MS)
  })

  // Re-apply DOM highlights when a newly loaded >1 MiB window updates lines,
  // without re-running SearchCode or resetting activeIndex.
  createEffect(() => {
    void props.lines
    scheduleHighlights()
  })

  const step = (delta: -1 | 1): void => {
    const list = matches()
    if (list.length === 0)
      return
    const cur = activeIndex()
    const next = cur < 0
      ? (delta > 0 ? 0 : list.length - 1)
      : (cur + delta + list.length) % list.length
    setActiveIndex(next)
    props.onNavigateMatch(list[next]!, query().trim(), matcherOptions(), 'step')
    applyActiveHighlightOnly()
  }

  const countLabel = createMemo(() => {
    const total = matches().length
    if (!query().trim() || (composing() && total === 0))
      return ''
    if (loading() && total === 0)
      return '…'
    if (total === 0)
      return '0 / 0'
    return `${Math.max(0, activeIndex()) + 1} / ${total}`
  })

  return (
    <PaneFindBar
      testIdPrefix="file-find"
      ariaLabel="Find in File"
      placeholder="Find in File…"
      focusNonce={props.focusNonce}
      query={query()}
      onQueryChange={(next) => {
        pendingInitialTargetLine = undefined
        pendingInitialAutoNav = false
        setQuery(next)
      }}
      onComposingChange={setComposing}
      countLabel={countLabel()}
      caseSensitive={caseSensitive()}
      onToggleCaseSensitive={() => setCaseSensitive(v => !v)}
      wholeWord={wholeWord()}
      onToggleWholeWord={() => setWholeWord(v => !v)}
      regexMode={regexMode()}
      onToggleRegexMode={() => setRegexMode(v => !v)}
      hasMatches={matches().length > 0}
      onPrevious={() => step(-1)}
      onNext={() => step(1)}
      onClose={props.onClose}
    />
  )
}
