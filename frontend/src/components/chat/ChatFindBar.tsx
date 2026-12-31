import type { FindMatcherOptions } from '~/lib/search/documentHighlights'
import ArrowDown from 'lucide-solid/icons/arrow-down'
import ArrowUp from 'lucide-solid/icons/arrow-up'
import Search from 'lucide-solid/icons/search'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, onCleanup, onMount } from 'solid-js'
import { collectSearchStream, streamSearchTranscripts } from '~/api/workerSearch'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { SEARCH_DEBOUNCE_MS } from '~/generated/contracts/search'
import {
  SearchCaseMode,
  SearchResultMode,
  SearchSort,
} from '~/generated/proto/leapmux/v1/search_pb'
import { buildFindMatcher } from '~/lib/search/documentHighlights'
import { searchStore } from '~/stores/search.store'
import * as styles from './ChatFindBar.css'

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
}

export interface ChatFindBarProps {
  readonly workerId: string
  readonly agentId: string
  readonly initialQuery?: string | undefined
  /** Optional live in-memory tail messages merged with backend MATCH_LOCATIONS. */
  readonly liveMessages?: (() => readonly ChatFindLiveMessage[]) | undefined
  readonly onMatchesChange?: ((seqs: readonly bigint[], activeSeq: bigint | undefined, query: string, opts: FindMatcherOptions) => void) | undefined
  readonly onNavigateMatch: (match: ChatFindMatch, query: string, opts: FindMatcherOptions) => void
  readonly onSearchEverywhere?: ((query: string) => void) | undefined
  readonly onClose: () => void
  readonly streamFn?: typeof streamSearchTranscripts | undefined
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

  let inputEl: HTMLInputElement | undefined
  let activeAbort: AbortController | null = null
  let debounceTimer: ReturnType<typeof setTimeout> | null = null

  const matcherOptions = createMemo<FindMatcherOptions>(() => ({
    caseSensitive: caseSensitive(),
    wholeWord: wholeWord(),
    regex: regexMode(),
  }))

  onMount(() => {
    inputEl?.focus()
    inputEl?.select()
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
    cancelRun()
  })

  const runSearch = async (q: string, opts: FindMatcherOptions): Promise<void> => {
    cancelRun()
    const trimmed = q.trim()
    if (!trimmed) {
      setMatches([])
      setActiveIndex(-1)
      setLoading(false)
      props.onMatchesChange?.([], undefined, '', opts)
      return
    }

    const abortCtrl = new AbortController()
    activeAbort = abortCtrl
    setLoading(true)

    const mergedBySeq = new Map<bigint, ChatFindMatch>()

    // Merge live in-memory tail immediately for 0 ms feedback on brand-new messages.
    const matcher = buildFindMatcher(trimmed, opts)
    if (matcher && props.liveMessages) {
      for (const msg of props.liveMessages()) {
        const hits = matcher(msg.text)
        if (hits.length > 0) {
          mergedBySeq.set(msg.seq, {
            seq: msg.seq,
            messageId: msg.id,
            partId: '',
            partField: 'reply',
            matchCount: hits.length,
          })
        }
      }
    }

    const publish = (selectFirstIfUnset: boolean): void => {
      if (abortCtrl.signal.aborted)
        return
      const sorted = [...mergedBySeq.values()].sort((a, b) => (a.seq < b.seq ? -1 : a.seq > b.seq ? 1 : 0))
      setMatches(sorted)
      let idx = activeIndex()
      if (sorted.length === 0) {
        idx = -1
      }
      else if (selectFirstIfUnset || idx < 0 || idx >= sorted.length) {
        idx = 0
      }
      setActiveIndex(idx)
      const active = idx >= 0 ? sorted[idx] : undefined
      props.onMatchesChange?.(sorted.map(m => m.seq), active?.seq, trimmed, opts)
      if (selectFirstIfUnset && active) {
        props.onNavigateMatch(active, trimmed, opts)
      }
    }

    if (mergedBySeq.size > 0) {
      publish(true)
    }

    try {
      const streamFn = props.streamFn ?? streamSearchTranscripts
      const handlePromise = streamFn(
        props.workerId,
        {
          common: {
            rawQuery: trimmed,
            regex: Boolean(opts.regex),
            literal: !opts.regex,
            caseMode: opts.caseSensitive ? SearchCaseMode.SENSITIVE : SearchCaseMode.INSENSITIVE,
            wholeWord: Boolean(opts.wholeWord),
            sort: SearchSort.SOURCE,
            resultMode: SearchResultMode.MATCH_LOCATIONS,
            limit: 500,
          },
          agentIds: [props.agentId],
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
              mergedBySeq.set(loc.seq, {
                seq: loc.seq,
                messageId: loc.messageId,
                partId: loc.partId,
                partField: loc.partField,
                matchCount: Math.max(1, loc.matchCount),
              })
            }
            publish(activeIndex() < 0)
          },
        },
        abortCtrl.signal,
      )
      if (!abortCtrl.signal.aborted) {
        publish(activeIndex() < 0 && mergedBySeq.size > 0)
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
    const cur = activeIndex()
    const next = cur < 0
      ? (delta > 0 ? 0 : list.length - 1)
      : (cur + delta + list.length) % list.length
    setActiveIndex(next)
    const target = list[next]!
    const opts = matcherOptions()
    props.onMatchesChange?.(list.map(m => m.seq), target.seq, query().trim(), opts)
    props.onNavigateMatch(target, query().trim(), opts)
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
      aria-label="Find in Chat"
      data-testid="chat-find-bar"
    >
      <div class={styles.inputGroup}>
        <Icon icon={Search} size="xs" />
        <input
          ref={inputEl}
          type="text"
          class={styles.input}
          data-testid="chat-find-input"
          placeholder="Find in Chat…"
          aria-label="Find in Chat"
          value={query()}
          onInput={e => setQuery(e.currentTarget.value)}
          onCompositionStart={() => setComposing(true)}
          onCompositionEnd={(e) => {
            setComposing(false)
            setQuery(e.currentTarget.value)
          }}
          onKeyDown={handleKeyDown}
        />
        <span class={styles.countBadge} data-testid="chat-find-count">
          {countLabel()}
        </span>
      </div>

      <div class={styles.toggleGroup}>
        <Tooltip text="Match Case" ariaLabel>
          <button
            type="button"
            class={styles.toggleButton}
            classList={{ [styles.toggleButtonActive]: caseSensitive() }}
            data-testid="chat-find-case"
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
            data-testid="chat-find-word"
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
            data-testid="chat-find-regex"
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
            data-testid="chat-find-prev"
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
            data-testid="chat-find-next"
            disabled={matches().length === 0}
            onClick={() => step(1)}
          >
            <Icon icon={ArrowDown} size="xs" />
          </button>
        </Tooltip>
      </div>

      <span class={styles.divider} aria-hidden="true" />

      <button
        type="button"
        class={styles.textActionButton}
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

      <Tooltip text="Close Find" ariaLabel>
        <button
          type="button"
          class={styles.toggleButton}
          data-testid="chat-find-close"
          onClick={() => props.onClose()}
        >
          <Icon icon={X} size="xs" />
        </button>
      </Tooltip>
    </div>
  )
}
