import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { SearchHit } from '~/generated/proto/leapmux/v1/search_pb'
import type { SearchDomainTab, SearchScopeMode, SearchStore } from '~/stores/search.store'
import ArrowLeft from 'lucide-solid/icons/arrow-left'
import PanelRight from 'lucide-solid/icons/panel-right'
import Search from 'lucide-solid/icons/search'
import { createMemo, createSignal, For, onMount, Show } from 'solid-js'
import { FilterTabBar } from '~/components/common/FilterTabBar'
import { Icon } from '~/components/common/Icon'
import { PillGroup } from '~/components/common/PillGroup'
import { SelectMenu } from '~/components/common/SelectMenu'
import { Tooltip } from '~/components/common/Tooltip'
import { SearchDomain, SearchSort } from '~/generated/proto/leapmux/v1/search_pb'
import { formatShortcut } from '~/lib/shortcuts/display'
import { searchStore } from '~/stores/search.store'
import * as styles from './SearchExperience.css'
import { SearchPreviewPane } from './SearchPreviewPane'
import { SearchResultRow } from './SearchResultRow'

export type SearchExperienceMode = 'dialog' | 'docked' | 'mobile'

export interface SearchWorkerOption {
  readonly id: string
  readonly label: string
}

export interface SearchExperienceProps {
  readonly mode: SearchExperienceMode
  readonly store?: SearchStore | undefined
  readonly workers?: readonly SearchWorkerOption[] | undefined
  readonly onOpenHit: (hit: SearchHit) => void
  readonly onDock?: (() => void) | undefined
  readonly onPopOut?: (() => void) | undefined
  readonly onClose?: (() => void) | undefined
  readonly inputRef?: ((el: HTMLInputElement) => void) | undefined
}

const DOMAIN_SECTION_TITLES: Record<SearchDomain, string> = {
  [SearchDomain.UNSPECIFIED]: 'Results',
  [SearchDomain.CHAT]: 'Chats',
  [SearchDomain.CODE]: 'Files',
  [SearchDomain.ARTIFACT]: 'Artifacts',
  [SearchDomain.MEMORY]: 'Memory',
  [SearchDomain.REVIEW]: 'Reviews',
  [SearchDomain.AUTOMATION]: 'Automations',
}

const DOMAIN_TAB_FOR_ENUM: Partial<Record<SearchDomain, SearchDomainTab>> = {
  [SearchDomain.CHAT]: 'chat',
  [SearchDomain.CODE]: 'code',
  [SearchDomain.ARTIFACT]: 'artifact',
  [SearchDomain.MEMORY]: 'memory',
  [SearchDomain.REVIEW]: 'review',
  [SearchDomain.AUTOMATION]: 'automation',
}

const SORT_OPTIONS: readonly SelectMenuOption[] = [
  { value: String(SearchSort.BEST), label: 'Best match' },
  { value: String(SearchSort.NEWEST), label: 'Newest' },
  { value: String(SearchSort.OLDEST), label: 'Oldest' },
  { value: String(SearchSort.SOURCE), label: 'Source order' },
]

export function SearchExperience(props: SearchExperienceProps) {
  const store = () => props.store ?? searchStore
  let inputEl: HTMLInputElement | undefined

  onMount(() => {
    if (inputEl) {
      props.inputRef?.(inputEl)
      inputEl.focus()
      inputEl.select()
    }
  })

  const workerLabelMap = createMemo(() => {
    const map = new Map<string, string>()
    for (const w of props.workers ?? []) {
      map.set(w.id, w.label)
    }
    return map
  })

  const workerOptions = createMemo<SelectMenuOption[]>(() => [
    { value: '', label: 'All Workers' },
    ...(props.workers ?? []).map(w => ({ value: w.id, label: w.label })),
  ])

  const domainCounts = createMemo(() => {
    const counts = new Map<SearchDomain, number>()
    for (const h of store().hits()) {
      counts.set(h.domain, (counts.get(h.domain) ?? 0) + 1)
    }
    return counts
  })

  const filterTabs = createMemo(() => {
    const total = store().hits().length
    const c = domainCounts()
    const fmt = (label: string, n: number) => (n > 0 ? `${label} ${n}` : label)
    return [
      { key: 'all' as const, label: fmt('All', total) },
      { key: 'chat' as const, label: fmt('Chats', c.get(SearchDomain.CHAT) ?? 0) },
      { key: 'code' as const, label: fmt('Files', c.get(SearchDomain.CODE) ?? 0) },
      { key: 'artifact' as const, label: fmt('Artifacts', c.get(SearchDomain.ARTIFACT) ?? 0) },
      { key: 'memory' as const, label: fmt('Memory', c.get(SearchDomain.MEMORY) ?? 0) },
      { key: 'review' as const, label: fmt('Reviews', c.get(SearchDomain.REVIEW) ?? 0) },
      { key: 'automation' as const, label: fmt('Automations', c.get(SearchDomain.AUTOMATION) ?? 0) },
    ]
  })

  const handleKeyDown = (e: KeyboardEvent): void => {
    if (store().isComposing())
      return
    if (e.altKey && !e.ctrlKey && !e.metaKey) {
      const k = e.key.toLowerCase()
      if (k === 'c') {
        e.preventDefault()
        store().toggleCaseSensitive()
        return
      }
      if (k === 'w') {
        e.preventDefault()
        store().toggleWholeWord()
        return
      }
      if (k === 'r') {
        e.preventDefault()
        store().toggleRegexMode()
        return
      }
    }
    if (e.key === 'Escape') {
      if (props.onClose) {
        e.preventDefault()
        props.onClose()
      }
      return
    }
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      store().stepNextResult()
      return
    }
    if (e.key === 'ArrowUp') {
      e.preventDefault()
      store().stepPreviousResult()
      return
    }
    if (e.key === 'Enter') {
      if ((e.metaKey || e.ctrlKey) && props.mode === 'dialog' && props.onDock) {
        e.preventDefault()
        props.onDock()
        return
      }
      const hit = store().selectedHit()
      if (hit) {
        e.preventDefault()
        props.onOpenHit(hit)
      }
    }
  }

  const [mobilePreviewOpen, setMobilePreviewOpen] = createSignal(false)

  const openOrSelectHit = (hit: SearchHit): void => {
    store().selectHit(hit.hitId)
    if (props.mode === 'docked') {
      props.onOpenHit(hit)
    }
    else if (props.mode === 'mobile') {
      setMobilePreviewOpen(true)
    }
  }

  const stepAndOpen = (delta: -1 | 1): void => {
    const hit = delta > 0 ? store().stepNextResult() : store().stepPreviousResult()
    if (hit && props.mode === 'docked') {
      props.onOpenHit(hit)
    }
  }

  const coverageSummary = createMemo(() => {
    const cov = store().coverage()
    const parts: string[] = []
    if (cov.failedWorkers.length > 0) {
      parts.push(`${cov.completedWorkers.length} of ${cov.queriedWorkers.length} Workers searched`)
    }
    if (cov.warmingWorkers.length > 0) {
      parts.push('Indexing in progress')
    }
    for (const w of cov.warnings) {
      parts.push(w)
    }
    return parts.join(' · ')
  })

  const resultsListContent = () => (
    <div
      id="search-results-panel"
      role="tabpanel"
      class={styles.resultsList}
      data-testid="search-results-list"
    >
      <Show
        when={store().rawQuery().trim().length > 0}
        fallback={(
          <div class={styles.emptyState}>
            <div>Search across chats, files, artifacts, memory, reviews, and automations.</div>
            <Show when={store().recentQueries().length > 0}>
              <div class={styles.keyHintRow}>
                <For each={store().recentQueries().slice(0, 5)}>
                  {q => (
                    <button
                      type="button"
                      class="outline"
                      onClick={() => store().setRawQuery(q, true)}
                    >
                      {q}
                    </button>
                  )}
                </For>
              </div>
            </Show>
          </div>
        )}
      >
        <Show
          when={store().hits().length > 0}
          fallback={(
            <div class={styles.emptyState} data-testid="search-empty-state">
              {store().loading() ? 'Searching…' : 'No matching results.'}
            </div>
          )}
        >
          <Show when={store().activeDomain() === 'all' && store().groupedResults().bestMatches.length > 0}>
            <div class={styles.sectionHeader}>
              <span>Best matches</span>
            </div>
            <For each={store().groupedResults().bestMatches}>
              {hit => (
                <SearchResultRow
                  hit={hit}
                  selected={store().selectedHitId() === hit.hitId}
                  workerLabel={workerLabelMap().get(hit.workerId) ?? hit.workerId}
                  onSelect={() => openOrSelectHit(hit)}
                  onOpen={() => props.onOpenHit(hit)}
                />
              )}
            </For>
          </Show>

          <For each={store().groupedResults().groups}>
            {group => (
              <>
                <Show when={store().activeDomain() === 'all'}>
                  <div class={styles.sectionHeader}>
                    <span>{`${DOMAIN_SECTION_TITLES[group.domain]} (${group.hits.length})`}</span>
                    <button
                      type="button"
                      class={styles.sectionShowAll}
                      onClick={() => {
                        const tab = DOMAIN_TAB_FOR_ENUM[group.domain]
                        if (tab)
                          store().setActiveDomain(tab)
                      }}
                    >
                      Show All
                    </button>
                  </div>
                </Show>
                <For each={group.hits}>
                  {hit => (
                    <SearchResultRow
                      hit={hit}
                      selected={store().selectedHitId() === hit.hitId}
                      workerLabel={workerLabelMap().get(hit.workerId) ?? hit.workerId}
                      onSelect={() => openOrSelectHit(hit)}
                      onOpen={() => props.onOpenHit(hit)}
                    />
                  )}
                </For>
              </>
            )}
          </For>

          <Show when={store().coverage().hasMore}>
            <button
              type="button"
              class="outline"
              data-testid="search-load-more"
              disabled={store().loadingMore()}
              onClick={() => void store().loadMore()}
            >
              {store().loadingMore() ? 'Loading…' : 'Load More Results'}
            </button>
          </Show>
        </Show>
      </Show>
    </div>
  )

  return (
    <div
      class={styles.experienceRoot}
      classList={{ [styles.experienceDialogRoot]: props.mode === 'dialog' }}
      data-testid={`search-experience-${props.mode}`}
      onKeyDown={handleKeyDown}
    >
      <div class={styles.topControls}>
        <div class={styles.searchRow}>
          <div class={styles.searchInputShell}>
            <Icon icon={Search} size="sm" />
            <input
              ref={(el) => {
                inputEl = el
                props.inputRef?.(el)
              }}
              type="text"
              class={styles.searchInput}
              data-testid="global-search-input"
              placeholder="Search chats, code, artifacts, memory…"
              aria-label="Global search query"
              value={store().rawQuery()}
              onInput={e => store().setRawQuery(e.currentTarget.value)}
              onCompositionStart={() => store().setComposing(true)}
              onCompositionEnd={(e) => {
                store().setComposing(false)
                store().setRawQuery(e.currentTarget.value)
              }}
            />
            <div class={styles.flagToggleGroup}>
              <Tooltip text="Match Case (Alt+C)" ariaLabel>
                <button
                  type="button"
                  class={styles.flagToggle}
                  classList={{ [styles.flagToggleActive]: store().caseSensitive() }}
                  data-testid="global-search-case"
                  aria-pressed={store().caseSensitive()}
                  onClick={() => store().toggleCaseSensitive()}
                >
                  Aa
                </button>
              </Tooltip>
              <Tooltip text="Match Whole Word (Alt+W)" ariaLabel>
                <button
                  type="button"
                  class={styles.flagToggle}
                  classList={{ [styles.flagToggleActive]: store().wholeWord() }}
                  data-testid="global-search-word"
                  aria-pressed={store().wholeWord()}
                  onClick={() => store().toggleWholeWord()}
                >
                  ab
                </button>
              </Tooltip>
              <Tooltip text="Use Regular Expression (Alt+R)" ariaLabel>
                <button
                  type="button"
                  class={styles.flagToggle}
                  classList={{ [styles.flagToggleActive]: store().regexMode() }}
                  data-testid="global-search-regex"
                  aria-pressed={store().regexMode()}
                  onClick={() => store().toggleRegexMode()}
                >
                  .*
                </button>
              </Tooltip>
            </div>
          </div>

          <Show when={props.mode === 'dialog' && props.onDock}>
            <button
              type="button"
              class="outline"
              data-testid="global-search-dock"
              onClick={() => props.onDock?.()}
            >
              <Icon icon={PanelRight} size="xs" />
              {' '}
              Dock Search
            </button>
          </Show>
        </div>

        <div class={styles.filterBarRow}>
          <PillGroup<SearchScopeMode>
            label="Search scope"
            options={[
              { key: 'workspace', label: 'This workspace' },
              { key: 'everywhere', label: 'Everywhere' },
            ]}
            selectedKey={store().scope()}
            onSelect={v => store().setScope(v)}
            small
          />

          <div class={styles.keyHintRow}>
            <SelectMenu
              variant="chip"
              ariaLabel="Filter by Worker"
              emptyLabel="All Workers"
              options={workerOptions()}
              value={store().selectedWorkerId() ?? ''}
              onChange={v => store().setSelectedWorkerId(v || null)}
            />
            <SelectMenu
              variant="chip"
              ariaLabel="Sort search results"
              emptyLabel="Best match"
              options={SORT_OPTIONS}
              value={String(store().sort())}
              onChange={v => store().setSort(Number(v) as SearchSort)}
            />
          </div>
        </div>
      </div>

      <Show when={store().errorMessage()}>
        {err => <div class={styles.errorBanner} role="alert" data-testid="global-search-error">{err()}</div>}
      </Show>

      <div class={styles.domainTabsWrap}>
        <FilterTabBar<SearchDomainTab>
          tabs={filterTabs()}
          active={store().activeDomain()}
          onSelect={tab => store().setActiveDomain(tab)}
          ariaLabel="Search domains"
          panelId="search-results-panel"
          testId="global-search-domain-tabs"
          tabTestId={key => `global-search-tab-${key}`}
        />
      </div>

      <div class={styles.horizontalDivider} />

      <Show
        when={props.mode === 'dialog'}
        fallback={(
          <>
            <div
              class={styles.bodySingleColumn}
              classList={{ [styles.hiddenColumn]: props.mode === 'mobile' && mobilePreviewOpen() && Boolean(store().selectedHit()) }}
            >
              {resultsListContent()}
            </div>
            <Show when={props.mode === 'mobile' && mobilePreviewOpen() && store().selectedHit()}>
              <div class={styles.bodySingleColumn}>
                <div class={styles.sectionHeader}>
                  <button
                    type="button"
                    class="outline"
                    data-testid="search-mobile-back"
                    onClick={() => setMobilePreviewOpen(false)}
                  >
                    <Icon icon={ArrowLeft} size="xs" />
                    {' '}
                    Back to Results
                  </button>
                </div>
                <SearchPreviewPane
                  hit={store().selectedHit()}
                  workerLabel={store().selectedHit()
                    ? (workerLabelMap().get(store().selectedHit()!.workerId) ?? store().selectedHit()!.workerId)
                    : undefined}
                  canStep={store().orderedHits().length > 1}
                  onPrevious={() => store().stepPreviousResult()}
                  onNext={() => store().stepNextResult()}
                  onOpen={props.onOpenHit}
                />
              </div>
            </Show>
          </>
        )}
      >
        <div class={styles.bodySplit}>
          {resultsListContent()}
          <div class={styles.verticalDivider} />
          <SearchPreviewPane
            hit={store().selectedHit()}
            workerLabel={store().selectedHit()
              ? (workerLabelMap().get(store().selectedHit()!.workerId) ?? store().selectedHit()!.workerId)
              : undefined}
            canStep={store().orderedHits().length > 1}
            onPrevious={() => stepAndOpen(-1)}
            onNext={() => stepAndOpen(1)}
            onOpen={props.onOpenHit}
          />
        </div>
      </Show>

      <div class={styles.horizontalDivider} />

      <div class={styles.footerBar}>
        <div>
          <Show when={coverageSummary()}>
            {summary => <span class={styles.warningPill} data-testid="search-coverage-warning">{summary()}</span>}
          </Show>
          <Show when={!coverageSummary() && store().orderedHits().length > 0}>
            <span data-testid="search-result-counter">
              {`${Math.max(0, store().selectedHitIndex()) + 1} of ${store().orderedHits().length}`}
            </span>
          </Show>
        </div>

        <Show
          when={props.mode === 'docked'}
          fallback={(
            <div class={styles.keyHintRow}>
              <span>↑↓ Navigate</span>
              <span>Enter Open</span>
              <Show when={props.mode === 'dialog'}>
                <span>{`${formatShortcut('$mod+Enter')} Dock`}</span>
              </Show>
              <span>Esc Close</span>
            </div>
          )}
        >
          <div class={styles.keyHintRow}>
            <button
              type="button"
              class="outline"
              data-testid="docked-search-prev"
              disabled={store().hits().length === 0}
              onClick={() => stepAndOpen(-1)}
            >
              Previous
            </button>
            <button
              type="button"
              class="outline"
              data-testid="docked-search-next"
              disabled={store().hits().length === 0}
              onClick={() => stepAndOpen(1)}
            >
              Next
            </button>
          </div>
        </Show>
      </div>
    </div>
  )
}
