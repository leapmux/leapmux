import type { JSX } from 'solid-js'
import type { UsageSessionSummary, UsageTurnEvent } from '~/generated/proto/leapmux/v1/usage_pb'
import type { UsageStore, WorkerUsageSessionItem } from '~/stores/usage.store'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Search from 'lucide-solid/icons/search'
import { createEffect, createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { showWarnToast } from '~/components/common/Toast'
import { UsageCostSource } from '~/generated/proto/leapmux/v1/usage_pb'
import { formatUsdMicros, sumTokenBuckets } from '~/lib/usageAggregation'
import { usageStore } from '~/stores/usage.store'
import { formatCompactTokens, formatNativeAmount } from './UsageQuotaMeter'
import * as styles from './UsageTabView.css'

export interface UsageSessionsPaneProps {
  sessions: readonly WorkerUsageSessionItem[]
  loading: boolean
  loadingMore: boolean
  hasMore: boolean
  searchQuery: string
  redactPii: boolean
  store?: UsageStore | undefined
  onSearchChange: (query: string) => void
  onLoadMore: () => void
  onFocusTab?: ((tabId: string) => void) | undefined
  onJumpToAgentTurn?: ((agentId: string, occurredAt?: string) => void) | undefined
}

interface SessionTurnsState {
  loading: boolean
  turns: UsageTurnEvent[]
  error?: string
}

function sessionKey(item: WorkerUsageSessionItem): string {
  return `${item.workerId}:${item.session.agentProvider}:${item.session.agentSessionId}`
}

function sessionTotalTokens(s: UsageSessionSummary): bigint {
  if (!s.tokens)
    return 0n
  return sumTokenBuckets({
    uncachedInputTokens: s.tokens.uncachedInputTokens,
    cacheReadTokens: s.tokens.cacheReadTokens,
    cacheWriteTokens: s.tokens.cacheWriteTokens,
    nonReasoningOutputTokens: s.tokens.nonReasoningOutputTokens,
    reasoningTokens: s.tokens.reasoningTokens,
  })
}

function sessionCacheHitPct(s: UsageSessionSummary): number {
  const t = s.tokens
  if (!t)
    return 0
  const denom = t.cacheReadTokens + t.uncachedInputTokens + t.cacheWriteTokens
  if (denom <= 0n)
    return 0
  return Math.round((Number(t.cacheReadTokens) / Number(denom)) * 100)
}

function formatSessionOrTurnCost(
  costUsdMicros: bigint,
  costSource: UsageCostSource,
  creditsAmountMicros: bigint,
  creditsUnit: string,
): { text: string, muted: boolean } {
  const isPriced = costSource === UsageCostSource.PROVIDER_REPORTED
    || costSource === UsageCostSource.SERVER_ESTIMATE
    || costSource === UsageCostSource.CATALOG_ESTIMATE
    || costSource === UsageCostSource.USER_OVERRIDE
  if (isPriced || costUsdMicros > 0n) {
    const isEst = costSource !== UsageCostSource.PROVIDER_REPORTED
    return {
      text: `${isEst ? '~' : ''}${formatUsdMicros(costUsdMicros)}`,
      muted: false,
    }
  }
  if (creditsAmountMicros > 0n && creditsUnit) {
    return {
      text: formatNativeAmount(creditsAmountMicros, creditsUnit),
      muted: false,
    }
  }
  return { text: 'Plan quota', muted: true }
}

interface OrderedTurnRow {
  turn: UsageTurnEvent
  isChild: boolean
  rootTurnNumber?: number
}

/**
 * Arranges root turns newest-first while interleaving nested child subagent
 * turns immediately beneath their nearest preceding root turn (or after roots
 * when no root turn exists).
 */
function arrangeSessionTurns(sessionId: string, turns: readonly UsageTurnEvent[]): OrderedTurnRow[] {
  const roots: UsageTurnEvent[] = []
  const children: UsageTurnEvent[] = []

  for (const t of turns) {
    const isChild = Boolean(t.parentSessionId)
      || (Boolean(t.agentSessionId) && t.agentSessionId !== sessionId)
      || Boolean(t.subagentRole)
    if (isChild)
      children.push(t)
    else
      roots.push(t)
  }

  // Sort roots chronologically to assign stable turn numbers, then interleave
  // children in a single O(R + C) merge before emitting newest-first.
  roots.sort((a, b) => a.occurredAt.localeCompare(b.occurredAt))
  children.sort((a, b) => a.occurredAt.localeCompare(b.occurredAt))

  const rows: OrderedTurnRow[] = []
  if (roots.length === 0) {
    for (const child of children)
      rows.push({ turn: child, isChild: true })
    return rows
  }

  const childrenByRoot: UsageTurnEvent[][] = roots.map(() => [])
  const unassigned: UsageTurnEvent[] = []
  let rootIdx = 0

  for (const child of children) {
    while (
      rootIdx + 1 < roots.length
      && roots[rootIdx + 1]!.occurredAt !== ''
      && child.occurredAt >= roots[rootIdx + 1]!.occurredAt
    ) {
      rootIdx++
    }
    const root = roots[rootIdx]!
    if (!root.occurredAt || child.occurredAt >= root.occurredAt)
      childrenByRoot[rootIdx]!.push(child)
    else
      unassigned.push(child)
  }

  for (let i = roots.length - 1; i >= 0; i--) {
    rows.push({ turn: roots[i]!, isChild: false, rootTurnNumber: i + 1 })
    for (const child of childrenByRoot[i]!)
      rows.push({ turn: child, isChild: true })
  }

  for (const child of unassigned)
    rows.push({ turn: child, isChild: true })

  return rows
}

export function UsageSessionsPane(props: UsageSessionsPaneProps): JSX.Element {
  const store = () => props.store ?? usageStore
  const [expandedKeys, setExpandedKeys] = createSignal<Set<string>>(new Set())
  const toggleExpand = (item: WorkerUsageSessionItem) => {
    const key = sessionKey(item)
    const currentlyOpen = expandedKeys().has(key)
    setExpandedKeys((prev) => {
      const next = new Set(prev)
      if (currentlyOpen)
        next.delete(key)
      else
        next.add(key)
      return next
    })
  }

  return (
    <div data-testid="usage-sessions-pane">
      <div class={styles.sessionsToolbar}>
        <div>
          <p class={styles.overline}>Sessions · Click a session to see its turns and subagents</p>
          <span class={styles.sectionMeta}>
            LeapMux counts each response once, also the responses of subagents
          </span>
        </div>
        <div class={styles.searchInputWrap}>
          <Icon icon={Search} size="xs" class={styles.searchIcon} />
          <input
            type="search"
            class={styles.searchInput}
            placeholder="Search sessions…"
            aria-label="Search sessions"
            value={props.searchQuery}
            onInput={e => props.onSearchChange(e.currentTarget.value)}
            data-testid="usage-sessions-search"
          />
        </div>
      </div>

      <Show
        when={!props.loading || props.sessions.length > 0}
        fallback={<div class={styles.emptyPane}>Loading sessions…</div>}
      >
        <Show
          when={props.sessions.length > 0}
          fallback={<div class={styles.emptyPane}>No sessions found for the current filters.</div>}
        >
          <For each={props.sessions}>
            {(item) => {
              const key = () => sessionKey(item)
              const isOpen = createMemo(() => expandedKeys().has(key()))
              // A refreshed session gets a new row. Keep the expansion by key,
              // but fetch turns for this row and discard the previous result.
              const [turnsState, setTurnsState] = createSignal<SessionTurnsState>()
              const [attempt, setAttempt] = createSignal(0)
              createEffect(() => {
                if (!isOpen())
                  return
                void attempt()
                const controller = new AbortController()
                onCleanup(() => controller.abort())
                setTurnsState({ loading: true, turns: [] })
                void store().querySessionTurns(
                  item.workerId,
                  item.session.agentProvider,
                  item.session.agentSessionId,
                  controller.signal,
                ).then((turns) => {
                  if (!controller.signal.aborted)
                    setTurnsState({ loading: false, turns })
                }).catch((err: unknown) => {
                  if (controller.signal.aborted)
                    return
                  showWarnToast('Failed to load session turns', err)
                  setTurnsState({ loading: false, turns: [], error: 'Failed to load turns.' })
                })
              })
              const totalTok = () => sessionTotalTokens(item.session)
              const cachePct = () => sessionCacheHitPct(item.session)
              const costInfo = () => formatSessionOrTurnCost(
                item.session.costUsdMicros,
                item.session.costSource,
                item.session.creditsAmountMicros,
                item.session.creditsUnit,
              )
              const orderedRows = createMemo(() => arrangeSessionTurns(
                item.session.agentSessionId,
                turnsState()?.turns ?? [],
              ))
              const modelText = () => {
                const { primaryModelId, primaryModelEfforts } = item.session
                return primaryModelEfforts.length
                  ? `${primaryModelId} · Effort: ${primaryModelEfforts.join(', ')}`
                  : primaryModelId
              }
              const subLineText = () => {
                const parts: string[] = [
                  agentProviderLabel(item.session.agentProvider),
                ]
                if (item.session.primaryModelId)
                  parts.push(modelText())
                parts.push(item.workerName)
                if (item.session.workspaceHint) {
                  parts.push(props.redactPii
                    ? '[redacted]'
                    : item.session.workspaceHint)
                }
                return parts.join(' · ')
              }

              return (
                <div class={styles.sessionCard} data-testid={`usage-session-card-${item.session.agentSessionId}`}>
                  <button
                    type="button"
                    class={styles.sessionSummaryBtn}
                    aria-expanded={isOpen()}
                    onClick={() => toggleExpand(item)}
                    data-testid={`usage-session-toggle-${item.session.agentSessionId}`}
                  >
                    <Icon
                      icon={isOpen()
                        ? ChevronDown
                        : ChevronRight}
                      size="xs"
                    />
                    <span style={{ 'min-width': 0 }}>
                      <span class={styles.sessionTitleLine}>
                        <strong>{item.session.title || item.session.agentSessionId}</strong>
                        <Show
                          when={item.session.isLiveTab}
                          fallback={<span class="badge compact" data-variant="secondary">External</span>}
                        >
                          <span class="badge compact" data-variant="success">Live tab</span>
                        </Show>
                        <Show when={item.session.overageTokens > 0n}>
                          <span
                            class="badge compact"
                            data-variant="warning"
                            data-testid={`usage-session-overage-${item.session.agentSessionId}`}
                          >
                            {formatCompactTokens(item.session.overageTokens)}
                            {' '}
                            overage
                          </span>
                        </Show>
                      </span>
                      <ClippedText text={subLineText()} class={styles.sessionSubLine}>
                        {agentProviderLabel(item.session.agentProvider)}
                        <Show when={modelText()}>
                          {m => ` · ${m()}`}
                        </Show>
                        {' · '}
                        {item.workerName}
                        <Show when={item.session.workspaceHint}>
                          {ws => (
                            <>
                              {' · '}
                              <Show when={props.redactPii} fallback={ws()}>
                                <span class={styles.piiRedacted}>[redacted]</span>
                              </Show>
                            </>
                          )}
                        </Show>
                      </ClippedText>
                    </span>

                    <span class={styles.hideNarrow}>
                      {item.session.turnCount.toString()}
                      {' '}
                      turns
                      <Show when={item.session.subagentCount > 0n}>
                        {' (+'}
                        {item.session.subagentCount.toString()}
                        {' sub)'}
                      </Show>
                    </span>

                    <span class={styles.hideNarrow}>
                      {cachePct()}
                      % cache
                    </span>

                    <span class={styles.hideNarrow}>
                      <strong>{formatCompactTokens(totalTok())}</strong>
                      {' '}
                      tok
                    </span>

                    <span style={{ 'text-align': 'right' }}>
                      <Show when={!costInfo().muted} fallback={<span class={styles.mutedText}>{costInfo().text}</span>}>
                        <strong>{costInfo().text}</strong>
                      </Show>
                    </span>
                  </button>

                  <Show when={isOpen()}>
                    <div class={styles.sessionTurnsWrap} data-testid={`usage-session-turns-${item.session.agentSessionId}`}>
                      <Show when={turnsState()?.loading}>
                        <span class={styles.sectionMeta}>Loading turns…</span>
                      </Show>
                      <Show when={turnsState()?.error}>
                        {err => (
                          <div class={styles.bannerRow}>
                            <span class={styles.toneDangerText}>{err()}</span>
                            <button
                              type="button"
                              class="outline small"
                              onClick={() => setAttempt(v => v + 1)}
                              data-testid={`usage-session-retry-${item.session.agentSessionId}`}
                            >
                              Retry
                            </button>
                          </div>
                        )}
                      </Show>
                      <Show when={!turnsState()?.loading && !turnsState()?.error}>
                        <Show
                          when={orderedRows().length > 0}
                          fallback={<span class={styles.sectionMeta}>No turns are stored for this session.</span>}
                        >
                          <div class={styles.tableWrap}>
                            <table class={styles.dataTable}>
                              <thead>
                                <tr>
                                  <th class={styles.tableTh}>Turn / source</th>
                                  <th class={styles.tableTh}>Model</th>
                                  <th class={styles.tableThNum}>Uncached in</th>
                                  <th class={styles.tableThNum}>Cache read</th>
                                  <th class={styles.tableThNum}>Cache write</th>
                                  <th class={styles.tableThNum}>Out / rsn</th>
                                  <th class={styles.tableThNum}>Cost</th>
                                  <th class={styles.tableTh}>Action</th>
                                </tr>
                              </thead>
                              <tbody>
                                <For each={orderedRows()}>
                                  {(row) => {
                                    const t = row.turn
                                    const tb = t.tokens
                                    const turnCost = formatSessionOrTurnCost(
                                      t.costUsdMicros,
                                      t.costSource,
                                      t.creditsAmountMicros,
                                      t.creditsUnit,
                                    )
                                    const jumpTargetAgentId = t.agentId || item.session.agentId
                                    return (
                                      <tr class={styles.tableRow} data-turn-id={t.id} data-turn-child={row.isChild ? 'true' : 'false'}>
                                        <td class={row.isChild
                                          ? `${styles.tableTd} ${styles.childTurnIndent}`
                                          : styles.tableTd}
                                        >
                                          {row.isChild
                                            ? `└ Subagent: ${t.subagentRole || 'Child'}`
                                            : `Turn #${row.rootTurnNumber ?? 1} (Root)`}
                                          <Show when={t.isOverage}>
                                            {' '}
                                            <span
                                              class="badge compact"
                                              data-variant="warning"
                                              data-testid={`usage-turn-overage-${t.id}`}
                                            >
                                              Overage
                                            </span>
                                          </Show>
                                        </td>
                                        <td class={`${styles.tableTd} ${styles.mono}`}>
                                          <span>{t.modelId || t.servingModelId || '—'}</span>
                                          <Show when={t.effort}>
                                            {effort => (
                                              <>
                                                {' '}
                                                <span class="badge compact" data-variant="secondary">{`Effort: ${effort()}`}</span>
                                              </>
                                            )}
                                          </Show>
                                        </td>
                                        <td class={styles.tableTdNum}>{formatCompactTokens(tb?.uncachedInputTokens ?? 0n)}</td>
                                        <td class={styles.tableTdNum}>{formatCompactTokens(tb?.cacheReadTokens ?? 0n)}</td>
                                        <td class={styles.tableTdNum}>{formatCompactTokens(tb?.cacheWriteTokens ?? 0n)}</td>
                                        <td class={styles.tableTdNum}>
                                          {formatCompactTokens(tb?.nonReasoningOutputTokens ?? 0n)}
                                          {' / '}
                                          {formatCompactTokens(tb?.reasoningTokens ?? 0n)}
                                        </td>
                                        <td class={styles.tableTdNum}>
                                          <span class={turnCost.muted ? styles.mutedText : undefined}>{turnCost.text}</span>
                                        </td>
                                        <td class={styles.tableTd}>
                                          <Show when={row.isChild && t.agentId && (props.onFocusTab || props.onJumpToAgentTurn)}>
                                            <button
                                              type="button"
                                              class="outline small"
                                              onClick={() => {
                                                if (props.onFocusTab)
                                                  props.onFocusTab(t.agentId)
                                                else
                                                  props.onJumpToAgentTurn?.(t.agentId, t.occurredAt)
                                              }}
                                              data-testid={`usage-open-child-${t.id}`}
                                            >
                                              Open Child
                                            </button>
                                          </Show>
                                          <Show when={!row.isChild && jumpTargetAgentId && (props.onJumpToAgentTurn || props.onFocusTab)}>
                                            <button
                                              type="button"
                                              class="outline small"
                                              onClick={() => {
                                                if (props.onJumpToAgentTurn)
                                                  props.onJumpToAgentTurn(jumpTargetAgentId, t.occurredAt)
                                                else
                                                  props.onFocusTab?.(jumpTargetAgentId)
                                              }}
                                              data-testid={`usage-jump-turn-${t.id}`}
                                            >
                                              Jump
                                            </button>
                                          </Show>
                                        </td>
                                      </tr>
                                    )
                                  }}
                                </For>
                              </tbody>
                            </table>
                          </div>
                        </Show>
                      </Show>
                    </div>
                  </Show>
                </div>
              )
            }}
          </For>

          <Show when={props.hasMore}>
            <div class={styles.loadMoreWrap}>
              <button
                type="button"
                class="outline"
                disabled={props.loadingMore}
                onClick={() => props.onLoadMore()}
                data-testid="usage-sessions-load-more"
              >
                {props.loadingMore ? 'Loading more…' : 'Load More Sessions'}
              </button>
            </div>
          </Show>
        </Show>
      </Show>
    </div>
  )
}
