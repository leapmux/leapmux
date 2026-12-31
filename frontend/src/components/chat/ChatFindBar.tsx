import type { FindMatcherOptions } from '~/lib/search/documentHighlights'
import { createEffect, createMemo, createSignal, on, onCleanup } from 'solid-js'
import { collectSearchStream, streamSearchTranscripts } from '~/api/workerSearch'
import { PaneFindBar, paneFindBarTextActionButton } from '~/components/common/PaneFindBar'
import { SEARCH_DEBOUNCE_MS } from '~/generated/contracts/search'
import {
  SearchCaseMode,
  SearchQueryMode,
  SearchResultMode,
  SearchSort,
} from '~/generated/proto/leapmux/v1/search_pb'
import { buildFindMatcher } from '~/lib/search/documentHighlights'
import { searchStore } from '~/stores/search.store'

export interface ChatFindMatch {
  readonly seq: bigint
  readonly messageId: string
  readonly partId: string
  readonly partField: string
  readonly matchCount: number
}

export interface ChatFindLiveMessage {
  readonly seq: bigint
  readonly id: string
  readonly text: string
  readonly partField?: string | undefined
}

export interface ChatFindBarProps {
  readonly workerId: string
  readonly agentId: string
  readonly initialQuery?: string | undefined
  readonly focusNonce?: number | undefined
  /** Optional live in-memory tail messages merged with backend MATCH_LOCATIONS. */
  readonly liveMessages?: (() => readonly ChatFindLiveMessage[]) | undefined
  readonly onMatchesChange?: ((seqs: readonly bigint[], activeSeq: bigint | undefined, query: string, opts: FindMatcherOptions) => void) | undefined
  readonly onNavigateMatch: (match: ChatFindMatch, query: string, opts: FindMatcherOptions) => void
  readonly onSearchEverywhere?: ((query: string) => void) | undefined
  readonly onClose: () => void
  readonly streamFn?: typeof streamSearchTranscripts | undefined
}

function matchKey(m: Pick<ChatFindMatch, 'seq' | 'partId'>): string {
  return `${m.seq.toString()}:${m.partId}`
}

export function ChatFindBar(props: ChatFindBarProps) {
  const [query, setQuery] = createSignal(props.initialQuery ?? '')
  const [composing, setComposing] = createSignal(false)
  const [caseSensitive, setCaseSensitive] = createSignal(false)
  const [wholeWord, setWholeWord] = createSignal(false)
  const [regexMode, setRegexMode] = createSignal(false)
  const [matches, setMatches] = createSignal<readonly ChatFindMatch[]>([])
  const [activeIndex, setActiveIndex] = createSignal(-1)
  const [loading, setLoading] = createSignal(false)

  let activeAbort: AbortController | null = null
  let debounceTimer: ReturnType<typeof setTimeout> | null = null
  let userStepped = false
  let lastPublishedKey: string | null = null

  const matcherOptions = createMemo<FindMatcherOptions>(() => ({
    caseSensitive: caseSensitive(),
    wholeWord: wholeWord(),
    regex: regexMode(),
  }))

  const matchSeqs = createMemo(() => {
    const out: bigint[] = []
    let prev: bigint | undefined
    for (const m of matches()) {
      if (m.seq !== prev) {
        out.push(m.seq)
        prev = m.seq
      }
    }
    return out
  })

  createEffect(on(() => [props.initialQuery, props.focusNonce] as const, ([nextQuery]) => {
    if (nextQuery !== undefined && nextQuery !== query())
      setQuery(nextQuery)
  }, { defer: true }))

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
    cancelRun()
  })

  const runSearch = async (q: string, opts: FindMatcherOptions): Promise<void> => {
    cancelRun()
    const trimmed = q.trim()
    userStepped = false
    lastPublishedKey = null
    setActiveIndex(-1)
    if (!trimmed) {
      setMatches([])
      setLoading(false)
      props.onMatchesChange?.([], undefined, '', opts)
      return
    }

    const abortCtrl = new AbortController()
    activeAbort = abortCtrl
    setLoading(true)

    const mergedByKey = new Map<string, ChatFindMatch>()
    const authoritativeSeqs = new Set<bigint>()

    // Merge live in-memory tail immediately for 0 ms feedback on brand-new messages.
    const matcher = buildFindMatcher(trimmed, opts)
    if (matcher && props.liveMessages) {
      for (const msg of props.liveMessages()) {
        const hits = matcher(msg.text)
        if (hits.length > 0) {
          const item: ChatFindMatch = {
            seq: msg.seq,
            messageId: msg.id,
            partId: '',
            partField: msg.partField ?? '',
            matchCount: hits.length,
          }
          mergedByKey.set(matchKey(item), item)
        }
      }
    }

    const publish = (): void => {
      if (abortCtrl.signal.aborted)
        return
      const sorted = [...mergedByKey.values()].sort((a, b) => {
        if (a.seq !== b.seq)
          return a.seq < b.seq ? -1 : 1
        return a.partId < b.partId ? -1 : a.partId > b.partId ? 1 : 0
      })
      setMatches(sorted)

      let idx = -1
      if (sorted.length > 0) {
        if (userStepped && lastPublishedKey) {
          const foundIdx = sorted.findIndex(m => matchKey(m) === lastPublishedKey)
          idx = foundIdx >= 0 ? foundIdx : 0
        }
        else {
          idx = 0
        }
      }
      setActiveIndex(idx)
      const active = idx >= 0 ? sorted[idx] : undefined
      const nextKey = active ? matchKey(active) : null
      const activeChanged = nextKey !== lastPublishedKey
      lastPublishedKey = nextKey
      props.onMatchesChange?.(matchSeqs(), active?.seq, trimmed, opts)
      if (active && activeChanged && !userStepped) {
        props.onNavigateMatch(active, trimmed, opts)
      }
    }

    if (mergedByKey.size > 0) {
      publish()
    }

    try {
      const streamFn = props.streamFn ?? streamSearchTranscripts
      const handlePromise = streamFn(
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
          },
          agentIds: [props.agentId],
          includeArchived: true,
          includeClosed: true,
        },
        abortCtrl.signal,
      )
      await collectSearchStream(
        handlePromise,
        {
          onLocations: (locs) => {
            if (abortCtrl.signal.aborted)
              return
            for (const loc of locs) {
              if (!authoritativeSeqs.has(loc.seq)) {
                authoritativeSeqs.add(loc.seq)
                // Remove provisional live-tail placeholder once authoritative Worker locations arrive for this seq.
                mergedByKey.delete(`${loc.seq.toString()}:`)
              }
              const item: ChatFindMatch = {
                seq: loc.seq,
                messageId: loc.messageId,
                partId: loc.partId,
                partField: loc.partField,
                matchCount: Math.max(1, loc.matchCount),
              }
              mergedByKey.set(matchKey(item), item)
            }
            publish()
          },
        },
        abortCtrl.signal,
      )
      if (!abortCtrl.signal.aborted) {
        publish()
      }
    }
    catch {
      // Keep live in-memory matches if backend stream is cancelled or unavailable.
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
    if (composing())
      return
    cancelRun()
    if (!q.trim()) {
      void runSearch('', opts)
      return
    }
    debounceTimer = setTimeout(() => {
      debounceTimer = null
      void runSearch(q, opts)
    }, SEARCH_DEBOUNCE_MS)
  })

  const step = (delta: -1 | 1): void => {
    const list = matches()
    if (list.length === 0)
      return
    userStepped = true
    const cur = activeIndex()
    const next = cur < 0
      ? (delta > 0 ? 0 : list.length - 1)
      : (cur + delta + list.length) % list.length
    setActiveIndex(next)
    const target = list[next]!
    lastPublishedKey = matchKey(target)
    const opts = matcherOptions()
    props.onMatchesChange?.(matchSeqs(), target.seq, query().trim(), opts)
    props.onNavigateMatch(target, query().trim(), opts)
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
      testIdPrefix="chat-find"
      ariaLabel="Find in Chat"
      placeholder="Find in Chat…"
      sticky
      focusNonce={props.focusNonce}
      query={query()}
      onQueryChange={setQuery}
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
      extraAction={(
        <button
          type="button"
          class={paneFindBarTextActionButton}
          data-testid="chat-find-search-everywhere"
          onClick={() => {
            const q = query().trim()
            if (props.onSearchEverywhere)
              props.onSearchEverywhere(q)
            else
              searchStore.openDialog(q)
          }}
        >
          Search Everywhere
        </button>
      )}
    />
  )
}
