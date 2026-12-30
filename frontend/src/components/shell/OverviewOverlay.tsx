import type { NeedsAttentionSectionProps } from '~/components/workspace/NeedsAttentionSection'
import type { DigestInterval, DigestWorker } from '~/stores/digest.store'
import type { AgentTab } from '~/stores/tab.types'
import { createEffect, createMemo, For, on, onCleanup, Show, untrack } from 'solid-js'
import { RelativeTime } from '~/components/chat/RelativeTime'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { PillGroup } from '~/components/common/PillGroup'
import { NeedsAttentionSection } from '~/components/workspace/NeedsAttentionSection'
import { createSlidePanel } from '~/hooks/createSlidePanel'
import { pluralize } from '~/lib/plural'
import { createDigestStore, digestCutoff } from '~/stores/digest.store'
import * as css from './OverviewOverlay.css'

const WORKSPACE_CHOICES = [
  { key: 'current', label: 'Current Workspace' },
  { key: 'all', label: 'All Workspaces' },
] as const

const CUTOFF_CHOICES = [
  { key: 'last', label: 'Last Visit' },
  { key: 'hour', label: '1h' },
  { key: 'day', label: '24h' },
  { key: 'week', label: '7d' },
] as const

const usd = new Intl.NumberFormat(undefined, { style: 'currency', currency: 'USD' })
const number = new Intl.NumberFormat()

export interface OverviewWorkingAgent {
  tab: AgentTab
  workspaceTitle: string
  role?: string | undefined
  todoCurrent?: string | undefined
  todoCompleted: number
  todoTotal: number
  background: number
  branch?: string | undefined
  added?: number | undefined
  deleted?: number | undefined
}

export interface OverviewSelection {
  scope: 'current' | 'all'
  interval: DigestInterval
  openedAt: number
  lastVisit: number
}

export interface OverviewOverlayProps {
  open: boolean
  selection: OverviewSelection
  workspaceId: string | null
  workspaceCount: number
  workers: readonly DigestWorker[]
  working: readonly OverviewWorkingAgent[]
  attention: NeedsAttentionSectionProps
  onClose: () => void
  onScopeChange: (scope: OverviewSelection['scope']) => void
  onIntervalChange: (interval: DigestInterval) => void
  onJump: (tab: AgentTab) => void
  onInterrupt: (tab: AgentTab) => void
}

export function OverviewOverlay(props: OverviewOverlayProps) {
  const slide = createSlidePanel({ open: () => props.open })
  const digest = createDigestStore()
  let closeButton: HTMLButtonElement | undefined
  let lastFocused: HTMLElement | undefined
  onCleanup(digest.cancel)
  createEffect(on(() => props.open, (open) => {
    if (!open) {
      digest.cancel()
      if (lastFocused?.isConnected)
        lastFocused.focus({ preventScroll: true })
      lastFocused = undefined
      return
    }
    lastFocused = document.activeElement instanceof HTMLElement ? document.activeElement : undefined
    queueMicrotask(() => {
      if (untrack(() => props.open))
        closeButton?.focus()
    })
  }))
  const workspace = () => props.selection.scope === 'current' ? props.workspaceId ?? '' : ''
  const working = createMemo(() => props.working.filter(row => !workspace() || row.tab.workspaceId === workspace()))
  const attention = createMemo(() => props.attention.items.filter((item) => {
    if (!workspace())
      return true
    if (item.kind === 'tab')
      return item.workspaceId === workspace()
    if (item.kind === 'automation')
      return item.known.automation.workspaceId === workspace()
    return true
  }))
  createEffect(() => {
    if (!props.open)
      return
    const { interval, lastVisit, openedAt } = props.selection
    void digest.load(props.workers, digestCutoff(interval, lastVisit, openedAt), workspace())
  })
  function onKeyDown(event: KeyboardEvent) {
    if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      props.onClose()
    }
  }
  return (
    <Show when={slide.present()}>
      <section
        aria-label="Overview"
        class={css.panel}
        ref={slide.panelRef}
        data-testid="overview-overlay"
        data-open={slide.isOpen()}
        onTransitionEnd={slide.onTransitionEnd}
        onKeyDown={onKeyDown}
      >
        <header class={css.header}>
          <div>
            <h2 class={css.title}>Overview</h2>
            <p class={css.subtext}>{`${working().length} working · ${attention().length} need attention · ${pluralize(props.workspaceCount, 'workspace')} · ${pluralize(props.workers.filter(worker => worker.online).length, 'machine')} online`}</p>
          </div>
          <div class={css.controls}>
            <PillGroup label="Overview workspace" options={WORKSPACE_CHOICES} selectedKey={props.selection.scope} onSelect={props.onScopeChange} small />
            <button ref={closeButton} type="button" class="outline" aria-label="Close Overview" onClick={() => props.onClose()}>Esc</button>
          </div>
        </header>
        <div class={css.body}>
          <section class={css.section} aria-label="Needs attention">
            <h3 class={css.sectionTitle}>{`Needs attention (${attention().length})`}</h3>
            <Show when={attention().length} fallback={<p class={css.subtext}>No items need attention.</p>}>
              <NeedsAttentionSection {...props.attention} items={attention()} />
            </Show>
          </section>
          <section class={css.section} aria-label="Active & Working">
            <h3 class={css.sectionTitle}>{`Active & Working (${working().length})`}</h3>
            <Show when={working().length} fallback={<p class={css.subtext}>No agents are working.</p>}>
              <For each={working()}>
                {row => (
                  <article class={css.row}>
                    <div class={css.rowMain}>
                      <span class={css.badge}>Working</span>
                      {' '}
                      <strong>{`${row.workspaceTitle} · ${row.tab.title || 'Agent'}`}</strong>
                      {' '}
                      <span class={css.subtext}>{[row.tab.agentProvider === undefined ? '' : agentProviderLabel(row.tab.agentProvider), row.role, row.added || row.deleted ? `+${row.added ?? 0} −${row.deleted ?? 0}` : ''].filter(Boolean).join(' · ')}</span>
                      <p class={css.subtext}>{[row.todoCurrent && `Todo ${row.todoCompleted}/${row.todoTotal} · ${row.todoCurrent}`, row.branch, row.background > 0 && pluralize(row.background, 'background task')].filter(Boolean).join(' · ')}</p>
                    </div>
                    <div class={css.controls}>
                      <button type="button" class="outline" onClick={() => props.onInterrupt(row.tab)}>Interrupt</button>
                      <button type="button" class="outline" onClick={() => props.onJump(row.tab)}>Jump to Tab</button>
                    </div>
                  </article>
                )}
              </For>
            </Show>
          </section>
          <section class={css.section} aria-label="Since You Were Away">
            <div class={css.sectionHeader}>
              <h3 class={css.sectionTitle}>Since You Were Away (Digest)</h3>
              <PillGroup label="Digest interval" options={CUTOFF_CHOICES} selectedKey={props.selection.interval} onSelect={props.onIntervalChange} small />
            </div>
            <Show when={digest.result()} fallback={<p class={css.subtext} role="status">{digest.loading() ? 'Loading the digest…' : 'No activity to show.'}</p>}>
              {result => (
                <>
                  <div class={css.stats}>
                    <div class={css.stat}>
                      <strong>{result().turnsFinished}</strong>
                      <span class={css.subtext}>Turns finished</span>
                    </div>
                    <div class={css.stat}>
                      <strong>{`${result().todosCompleted} / ${result().todos}`}</strong>
                      <span class={css.subtext}>Todos completed</span>
                    </div>
                    <div class={css.stat}>
                      <strong>{`${result().automationRuns} (${result().failedAutomationRuns} failed)`}</strong>
                      <span class={css.subtext}>Automation Runs</span>
                    </div>
                    <div class={css.stat}>
                      <strong>{usd.format(Number(result().costUsdMicros) / 1_000_000)}</strong>
                      <span class={css.subtext}>{`Usage (${number.format(result().tokens)} ${result().tokens === 1n ? 'token' : 'tokens'})`}</span>
                    </div>
                  </div>
                  <Show when={result().offline.length > 0 || result().unavailable.length > 0}>
                    <p class={css.subtext}>{`Digest unavailable from ${[...result().offline, ...result().unavailable].join(', ')}.`}</p>
                  </Show>
                  <For each={result().agents.filter(row => row.turnsFinished || row.errorsCount || row.todoTotal || row.compactionsCount || row.waitingForUser)}>
                    {row => (
                      <article class={css.row}>
                        <strong>{row.title || 'Agent'}</strong>
                        <span class={css.subtext}>{`${pluralize(row.turnsFinished, 'turn')} · ${pluralize(row.errorsCount, 'error')} · ${pluralize(row.todoCompleted, 'todo')} done`}</span>
                        <Show when={row.lastActivityAt}>
                          {at => <RelativeTime class={css.subtext} timestamp={new Date(Number(at().seconds) * 1000).toISOString()} />}
                        </Show>
                      </article>
                    )}
                  </For>
                  <For each={result().automations}>
                    {run => (
                      <article class={css.row}>
                        <strong>{run.automationName}</strong>
                        <span class={css.subtext}>{run.summary}</span>
                      </article>
                    )}
                  </For>
                </>
              )}
            </Show>
          </section>
        </div>
      </section>
    </Show>
  )
}
