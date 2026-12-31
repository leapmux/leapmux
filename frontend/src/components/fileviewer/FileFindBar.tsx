import type { NumberedFileLine } from '~/components/chat/model/readFileResult'
import type { FindMatcherOptions } from '~/lib/search/documentHighlights'
import ArrowDown from 'lucide-solid/icons/arrow-down'
import ArrowUp from 'lucide-solid/icons/arrow-up'
import Search from 'lucide-solid/icons/search'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, on, onCleanup, onMount } from 'solid-js'
import { collectSearchStream, streamSearchCode } from '~/api/workerSearch'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { SEARCH_DEBOUNCE_MS } from '~/generated/contracts/search'
import { SearchCaseMode, SearchResultMode, SearchSort } from '~/generated/proto/leapmux/v1/search_pb'
import { basename } from '~/lib/paths'
import {
  buildFindMatcher,
  clearPaneHighlights,
  collectTextRangesInRoot,
  setPaneHighlights,
} from '~/lib/search/documentHighlights'
import * as styles from './FileFindBar.css'

export interface FileFindMatch {
  readonly line: number
  readonly byteOffset?: number | undefined
  readonly matchEndByteOffset?: number | undefined
}

export interface FileFindBarProps {
  readonly ownerId: string
  readonly workerId: string
  readonly filePath: string
  readonly lines: readonly NumberedFileLine[]
  readonly isTruncated: boolean
  readonly containerEl: () => HTMLElement | undefined
  readonly initialQuery?: string | undefined
  readonly initialTargetLine?: number | undefined
  readonly onNavigateMatch: (match: FileFindMatch, query: string, opts: FindMatcherOptions) => void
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

  let inputEl: HTMLInputElement | undefined
  let activeAbort: AbortController | null = null
  let debounceTimer: ReturnType<typeof setTimeout> | null = null
  let pendingInitialTargetLine: number | undefined = props.initialTargetLine
  let disposed = false

  createEffect(on(() => [props.initialQuery, props.initialTargetLine] as const, ([nextQuery, nextTargetLine]) => {
    if (nextTargetLine !== undefined)
      pendingInitialTargetLine = nextTargetLine
    if (nextQuery !== undefined && nextQuery !== query())
      setQuery(nextQuery)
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

  const matcherOptions = createMemo<FindMatcherOptions>(() => ({
    caseSensitive: caseSensitive(),
    wholeWord: wholeWord(),
    regex: regexMode(),
  }))

  const applyHighlights = (): void => {
    if (disposed)
      return
    const root = props.containerEl()
    const q = query().trim()
    if (!root || !q) {
      clearPaneHighlights(props.ownerId)
      return
    }
    const matcher = buildFindMatcher(q, matcherOptions())
    if (!matcher) {
      clearPaneHighlights(props.ownerId)
      return
    }
    const ranges = collectTextRangesInRoot(root, matcher)
    const active = matches()[activeIndex()]
    const activeRanges: Range[] = []
    if (active) {
      const lineStr = String(active.line)
      for (const r of ranges) {
        const hostEl = r.commonAncestorContainer.nodeType === Node.ELEMENT_NODE
          ? (r.commonAncestorContainer as Element)
          : r.commonAncestorContainer.parentElement
        const lineEl = hostEl?.closest(`[data-line-num="${lineStr}"]`)
        if (lineEl) {
          activeRanges.push(r)
        }
      }
    }
    setPaneHighlights(props.ownerId, ranges, activeRanges)
  }

  onMount(() => {
    inputEl?.focus()
    inputEl?.select()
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
    cancelRun()
    clearPaneHighlights(props.ownerId)
  })

  const runSearch = async (q: string, opts: FindMatcherOptions): Promise<void> => {
    cancelRun()
    const trimmed = q.trim()
    if (!trimmed) {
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
      const nextIdx = pickInitialIndex(localMatches)
      setActiveIndex(nextIdx)
      if (nextIdx >= 0) {
        props.onNavigateMatch(localMatches[nextIdx]!, trimmed, opts)
      }
      queueMicrotask(applyHighlights)
      return
    }

    // Large truncated file (>1 MiB): stream SearchCode scoped to this file so matches past 1 MiB are found.
    const abortCtrl = new AbortController()
    activeAbort = abortCtrl
    setLoading(true)
    try {
      const slash = Math.max(props.filePath.lastIndexOf('/'), props.filePath.lastIndexOf('\\'))
      const dir = slash > 0 ? props.filePath.slice(0, slash) : ''
      const name = basename(props.filePath)
      const streamFn = props.streamCodeFn ?? streamSearchCode
      const collected = await collectSearchStream(
        streamFn(
          props.workerId,
          {
            common: {
              rawQuery: trimmed,
              literal: !opts.regex,
              regex: Boolean(opts.regex),
              caseMode: opts.caseSensitive ? SearchCaseMode.SENSITIVE : SearchCaseMode.INSENSITIVE,
              wholeWord: Boolean(opts.wholeWord),
              sort: SearchSort.SOURCE,
              resultMode: SearchResultMode.MATCH_LOCATIONS,
              limit: 500,
              exhaustive: true,
            },
            roots: dir ? [dir] : [],
            glob: name ? [name] : [],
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
        if (h.target.case === 'code' && h.target.value.absPath !== props.filePath && basename(h.target.value.absPath) !== name) {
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
      const nextIdx = pickInitialIndex(remoteMatches)
      setActiveIndex(nextIdx)
      if (nextIdx >= 0) {
        props.onNavigateMatch(remoteMatches[nextIdx]!, trimmed, opts)
      }
      queueMicrotask(applyHighlights)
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
    queueMicrotask(applyHighlights)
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
    props.onNavigateMatch(list[next]!, query().trim(), matcherOptions())
    queueMicrotask(applyHighlights)
  }

  const handleKeyDown = (e: KeyboardEvent): void => {
    if (composing())
      return
    if (e.key === 'Escape') {
      e.preventDefault()
      e.stopPropagation()
      props.onClose()
      return
    }
    if (e.key === 'Enter') {
      e.preventDefault()
      step(e.shiftKey ? -1 : 1)
    }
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
    <div
      class={styles.findBar}
      role="search"
      aria-label="Find in File"
      data-testid="file-find-bar"
    >
      <div class={styles.inputGroup}>
        <Icon icon={Search} size="xs" />
        <input
          ref={inputEl}
          type="text"
          class={styles.input}
          data-testid="file-find-input"
          placeholder="Find in File…"
          aria-label="Find in File"
          value={query()}
          onInput={(e) => {
            pendingInitialTargetLine = undefined
            setQuery(e.currentTarget.value)
          }}
          onCompositionStart={() => setComposing(true)}
          onCompositionEnd={(e) => {
            setComposing(false)
            pendingInitialTargetLine = undefined
            setQuery(e.currentTarget.value)
          }}
          onKeyDown={handleKeyDown}
        />
        <span class={styles.countBadge} data-testid="file-find-count">
          {countLabel()}
        </span>
      </div>

      <div class={styles.toggleGroup}>
        <Tooltip text="Match Case" ariaLabel>
          <button
            type="button"
            class={styles.toggleButton}
            classList={{ [styles.toggleButtonActive]: caseSensitive() }}
            data-testid="file-find-case"
            aria-pressed={caseSensitive()}
            onClick={() => setCaseSensitive(v => !v)}
          >
            Aa
          </button>
        </Tooltip>
        <Tooltip text="Match Whole Word" ariaLabel>
          <button
            type="button"
            class={styles.toggleButton}
            classList={{ [styles.toggleButtonActive]: wholeWord() }}
            data-testid="file-find-word"
            aria-pressed={wholeWord()}
            onClick={() => setWholeWord(v => !v)}
          >
            ab
          </button>
        </Tooltip>
        <Tooltip text="Use Regular Expression" ariaLabel>
          <button
            type="button"
            class={styles.toggleButton}
            classList={{ [styles.toggleButtonActive]: regexMode() }}
            data-testid="file-find-regex"
            aria-pressed={regexMode()}
            onClick={() => setRegexMode(v => !v)}
          >
            .*
          </button>
        </Tooltip>
      </div>

      <span class={styles.divider} aria-hidden="true" />

      <div class={styles.toggleGroup}>
        <Tooltip text="Previous Match" ariaLabel>
          <button
            type="button"
            class={styles.toggleButton}
            data-testid="file-find-prev"
            disabled={matches().length === 0}
            onClick={() => step(-1)}
          >
            <Icon icon={ArrowUp} size="xs" />
          </button>
        </Tooltip>
        <Tooltip text="Next Match" ariaLabel>
          <button
            type="button"
            class={styles.toggleButton}
            data-testid="file-find-next"
            disabled={matches().length === 0}
            onClick={() => step(1)}
          >
            <Icon icon={ArrowDown} size="xs" />
          </button>
        </Tooltip>
      </div>

      <Tooltip text="Close Find" ariaLabel>
        <button
          type="button"
          class={styles.toggleButton}
          data-testid="file-find-close"
          onClick={() => props.onClose()}
        >
          <Icon icon={X} size="xs" />
        </button>
      </Tooltip>
    </div>
  )
}
