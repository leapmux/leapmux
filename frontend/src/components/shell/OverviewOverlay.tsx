import type { NeedsAttentionSectionProps } from '~/components/workspace/NeedsAttentionSection'
import type { DigestInterval, DigestWorker } from '~/stores/digest.store'
import type { AgentTab } from '~/stores/tab.types'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import ExternalLink from 'lucide-solid/icons/external-link'
import { createEffect, createMemo, For, on, onCleanup, Show, untrack } from 'solid-js'
import { RelativeTime } from '~/components/chat/RelativeTime'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { IconButton } from '~/components/common/IconButton'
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
  inTab?: boolean
  onOpenTab?: (() => void) | undefined
  open: boolean
  selection: OverviewSelection
  workspaceId: string | null
  workspaceCount: number
  workspaceTitle?: (id: string) => string | undefined
  opener?: HTMLElement | undefined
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
  const slide = createSlidePanel({ open: () => props.inTab || props.open })
  const digest = createDigestStore()
  let closeButton: HTMLButtonElement | undefined
  let lastFocused: HTMLElement | undefined
  let panel: HTMLElement | undefined
  onCleanup(digest.cancel)
  createEffect(on(() => props.open, (open) => {
    if (props.inTab) {
      if (!open)
        digest.cancel()
      return
    }
    if (!open) {
      digest.cancel()
      const opener = lastFocused
      const focused = document.activeElement
      if (opener?.isConnected && (focused === document.body || panel?.contains(focused))) {
        queueMicrotask(() => {
          if (!props.open && (document.activeElement === focused || document.activeElement === document.body))
            opener.focus({ preventScroll: true })
        })
      }
      lastFocused = undefined
      return
    }
    lastFocused = props.opener ?? (document.activeElement instanceof HTMLElement ? document.activeElement : undefined)
    queueMicrotask(() => {
      if (untrack(() => props.open))
        closeButton?.focus()
    })
    // Escape also works when focus has moved to the sidebar or document body.
    // Native dialogs and open popovers handle their own close request.
    function closeOnEscape(event: KeyboardEvent) {
      if (event.key !== 'Escape' || event.isComposing || event.defaultPrevented
        || (event.target instanceof Element && event.target.closest('dialog[open], [popover]:popover-open'))) {
        return
      }
      event.preventDefault()
      event.stopPropagation()
      props.onClose()
    }
    window.addEventListener('keydown', closeOnEscape, true)
    onCleanup(() => window.removeEventListener('keydown', closeOnEscape, true))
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
  const onlineWorkersKey = createMemo(() => props.workers
    .filter(worker => worker.online)
    .map(worker => worker.id)
    .sort()
    .join('\0'))
  createEffect(() => {
    if (!props.open)
      return
    void onlineWorkersKey()
    const { interval, lastVisit, openedAt } = props.selection
    void digest.load(untrack(() => props.workers), digestCutoff(interval, lastVisit, openedAt), workspace())
  })
  const waiting = () => attention().filter(item => item.tier === 'action' || item.tier === 'question').length
  const errors = () => attention().filter(item => item.tier === 'error').length

  return (
    <Show when={slide.present()}>
      <section
        aria-label="Overview"
        class={props.inTab ? css.tabPanel : css.panel}
        ref={(element) => {
          panel = element
          slide.panelRef(element)
        }}
        data-testid={props.inTab ? 'overview-tab' : 'overview-overlay'}
        data-open={slide.isOpen()}
        onTransitionEnd={slide.onTransitionEnd}
      >
        <header class={css.header}>
          <div>
            <h2 class={css.title}>Overview</h2>
            <p class={css.subtext}>{`${working().length} working · ${waiting()} waiting · ${pluralize(errors(), 'error')} · ${pluralize(props.workspaceCount, 'workspace')} · ${pluralize(props.workers.filter(worker => worker.online).length, 'machine')} online`}</p>
          </div>
          <div class={css.controls}>
            <PillGroup label="Overview workspace" options={WORKSPACE_CHOICES} selectedKey={props.selection.scope} onSelect={props.onScopeChange} small />
            <Show when={props.onOpenTab}>
              <IconButton icon={ExternalLink} size="sm" title="Open in Tab" onClick={() => props.onOpenTab?.()} data-testid="overview-open-tab" />
            </Show>
            <Show when={!props.inTab}>
              <button ref={closeButton} type="button" class="outline small" aria-label="Close Overview" onClick={() => props.onClose()}>Esc</button>
            </Show>
          </div>
        </header>
        <div class={css.body}>
          <section class={css.section} aria-label="Needs attention">
            <h3 class={css.sectionTitle}>{`Needs attention (${attention().length})`}</h3>
            <Show when={attention().length} fallback={<p class={css.subtext}>No items need attention.</p>}>
              <NeedsAttentionSection {...props.attention} items={attention()} showJumpToTab onFocusAfterEmpty={() => closeButton?.focus()} />
            </Show>
          </section>
          <section class={css.section} aria-label="Active & working">
            <h3 class={css.sectionTitle}>{`Active & working (${working().length})`}</h3>
            <Show when={working().length} fallback={<p class={css.subtext}>No agents are working.</p>}>
              <For each={working()}>
                {row => (
                  <article class={css.row}>
                    <div class={css.rowMain}>
                      <div class={css.rowHeader}>
                        <span class="badge compact" data-variant="secondary">Working</span>
                        <strong class={css.rowTitle}>{`${row.workspaceTitle} · ${row.tab.title || 'Agent'}`}</strong>
                        <Show when={[row.tab.agentProvider === undefined ? '' : agentProviderLabel(row.tab.agentProvider), row.role, row.added || row.deleted ? `+${row.added ?? 0} −${row.deleted ?? 0}` : ''].filter(Boolean).join(' · ')}>
                          {meta => <span class={css.subtext}>{meta()}</span>}
                        </Show>
                      </div>
                      <Show when={[row.todoTotal > 0 && `Todo ${row.todoCompleted}/${row.todoTotal}`, row.todoCurrent, row.branch, row.background > 0 && pluralize(row.background, 'background task')].filter(Boolean).join(' · ')}>
                        {detail => <p class={css.subtext}>{detail()}</p>}
                      </Show>
                    </div>
                    <div class={css.controls}>
                      <button type="button" class="outline small" onClick={() => props.onInterrupt(row.tab)}>Interrupt</button>
                      <button type="button" class="outline small" onClick={() => props.onJump(row.tab)}>Jump to Tab</button>
                    </div>
                  </article>
                )}
              </For>
            </Show>
          </section>
          <section class={css.section} aria-label="Since you were away">
            <div class={css.sectionHeader}>
              <h3 class={css.sectionTitle}>Since you were away (digest)</h3>
              <PillGroup label="Digest interval" options={CUTOFF_CHOICES} selectedKey={props.selection.interval} onSelect={props.onIntervalChange} small />
            </div>
            <Show when={digest.result()} fallback={<p class={css.subtext} role="status">{digest.loading() ? 'Loading the digest…' : 'No activity to show.'}</p>}>
              {result => (
                <>
                  <div class={css.stats}>
                    <div class={css.stat}>
                      <strong class={css.statValue}>{result().turnsFinished}</strong>
                      <span class={css.subtext}>Turns finished</span>
                    </div>
                    <div class={css.stat}>
                      <strong class={css.statValue}>{`${result().todosCompleted} / ${result().todos}`}</strong>
                      <span class={css.subtext}>Todos completed</span>
                    </div>
                    <div class={css.stat}>
                      <strong class={css.statValue}>{`${result().automationRuns} (${result().failedAutomationRuns} failed)`}</strong>
                      <span class={css.subtext}>Automation runs</span>
                    </div>
                    <div class={css.stat}>
                      <strong class={css.statValue}>{usd.format(Number(result().costUsdMicros) / 1_000_000)}</strong>
                      <span class={css.subtext}>{`Usage (${number.format(result().tokens)} ${result().tokens === 1n ? 'token' : 'tokens'})`}</span>
                    </div>
                  </div>
                  <Show when={result().offline.length > 0 || result().unavailable.length > 0}>
                    <p class={css.subtext}>{`Digest unavailable from ${[...result().offline, ...result().unavailable].join(', ')}.`}</p>
                  </Show>
                  <For each={result().agents.filter(row => row.turnsFinished || row.errorsCount || row.todoTotal || row.compactionsCount || row.subagentReports || row.gitChangedFiles || row.waitingForUser)}>
                    {row => (
                      <article class={css.row}>
                        <div class={css.rowMain}>
                          <strong class={css.rowTitle}>{[props.workspaceTitle?.(row.workspaceId), row.title || 'Agent'].filter(Boolean).join(' · ')}</strong>
                          <p class={css.subtext}>
                            {[
                              row.turnsFinished > 0 && `${pluralize(row.turnsFinished, 'turn')} finished`,
                              row.errorsCount > 0 && pluralize(row.errorsCount, 'error'),
                              row.todoTotal > 0 && `${row.todoCompleted} / ${pluralize(row.todoTotal, 'todo')} done`,
                              row.todoCurrent,
                              row.compactionsCount > 0 && pluralize(row.compactionsCount, 'compaction'),
                              row.subagentReports > 0 && pluralize(row.subagentReports, 'subagent report'),
                              row.gitBranch,
                              row.gitChangedFiles > 0 && `+${row.gitAdded} −${row.gitDeleted} across ${pluralize(row.gitChangedFiles, 'file')}`,
                              row.waitingForUser && (row.waitingSummary || 'Waiting for a reply or permission'),
                            ].filter(Boolean).join(' · ')}
                          </p>
                        </div>
                        <Show when={row.lastActivityAt}>
                          {at => <RelativeTime class={css.subtext} timestamp={timestampDate(at()).getTime()} />}
                        </Show>
                      </article>
                    )}
                  </For>
                  <For each={result().automations}>
                    {run => (
                      <article class={css.row}>
                        <div class={css.rowMain}>
                          <strong class={css.rowTitle}>{run.automationName}</strong>
                          <p class={css.subtext}>{run.summary}</p>
                        </div>
                        <Show when={run.endedAt ?? run.startedAt}>
                          {at => <RelativeTime class={css.subtext} timestamp={timestampDate(at()).getTime()} />}
                        </Show>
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
