import type { MessageInitShape } from '@bufbuild/protobuf'
import type { JSX } from 'solid-js'
import type { WorkerNotAskedProviders } from './UsageScanConsentBanner'
import type { UsageChartMetric, UsageSeriesKey } from './UsageStackedChart'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { UsageAccountFilterSchema, UsageFilterSchema, UsagePriceOverride } from '~/generated/proto/leapmux/v1/usage_pb'
import type { UsagePaceMode } from '~/lib/browserPreferences'
import type { MergedUsageOverview } from '~/lib/usageAggregation'
import type { UsageViewMode } from '~/stores/tab.types'
import type { TabMetadataStore, UsageModeRequest } from '~/stores/tabMetadata.store'
import type { UsageStore, UsageWorkerTarget, WorkerUsageSessionItem } from '~/stores/usage.store'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Download from 'lucide-solid/icons/download'
import Eye from 'lucide-solid/icons/eye'
import EyeOff from 'lucide-solid/icons/eye-off'
import { createEffect, createMemo, createSignal, For, on, onCleanup, Show, untrack } from 'solid-js'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { PillGroup } from '~/components/common/PillGroup'
import { SelectMenu } from '~/components/common/SelectMenu'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { usePreferences } from '~/context/PreferencesContext'
import { PROVIDER_DISPLAY_ORDER } from '~/generated/contracts/providers'
import { UsageScanConsent, UsageScopeFilter } from '~/generated/proto/leapmux/v1/usage_pb'
import {
  formatLocalYmd,
  UNASSIGNED_WORKSPACE_LABEL,
} from '~/lib/usageAggregation'
import {
  downloadUsageBlob,
  exportUsageOverviewToCsv,
  exportUsageSessionsToCsv,
  exportUsageToJson,
} from '~/lib/usageExport'
import { buildWorkerNameMap, resolveUsageWorkerTargets, usageStore } from '~/stores/usage.store'
import { UsageLimitsPane } from './UsageLimitsPane'
import { UsageOverviewPane } from './UsageOverviewPane'
import { UsagePriceOverrideDialog } from './UsagePriceOverrideDialog'
import { formatRelativeAge } from './UsageQuotaMeter'
import { UsageScanConsentBanner } from './UsageScanConsentBanner'
import { UsageSessionsPane } from './UsageSessionsPane'
import * as styles from './UsageTabView.css'

export type UsageRangePreset = 'today' | '7d' | '30d' | 'custom'

export interface UsageTabViewProps {
  tabId: string
  visible: boolean
  /** Known Workers (online and offline). When omitted, derived from `store.quotaByWorker`. */
  workers?: readonly UsageWorkerTarget[] | undefined
  /** Pending mode navigation target (e.g. from `tabMetadata.get(tabId)?.usageModeTarget`). */
  modeTarget?: UsageModeRequest | null | undefined
  /** Called once `modeTarget` is consumed so the caller clears `usageModeTarget`. */
  onConsumeModeTarget?: ((nonce: number) => void) | undefined
  /** Optional `TabMetadataStore` to observe `usageModeTarget` directly when `modeTarget` is not wired. */
  tabMetadata?: TabMetadataStore | undefined
  onFocusTab?: ((tabId: string) => void) | undefined
  onInterruptAgent?: ((workerId: string, agentId: string) => Promise<void> | void) | undefined
  onJumpToAgentTurn?: ((agentId: string, occurredAt?: string) => void) | undefined
  /** Optional override for cancelling scheduled retries (defaults to `workerAgentInput.deleteQueuedAgentInput`). */
  onCancelRetry?: ((workerId: string, agentId: string, inputId: string) => Promise<void>) | undefined
  store?: UsageStore | undefined
  /** Optional clock provider for deterministic tests. */
  now?: (() => Date) | undefined
}

const MODE_OPTIONS = [
  { key: 'overview' as const, label: 'Overview' },
  { key: 'limits' as const, label: 'Limits' },
  { key: 'sessions' as const, label: 'Sessions' },
] as const

const RANGE_OPTIONS = [
  { key: 'today' as const, label: 'Today' },
  { key: '7d' as const, label: '7d' },
  { key: '30d' as const, label: '30d' },
  { key: 'custom' as const, label: 'Custom…' },
] as const

const METRIC_OPTIONS = [
  { key: 'tokens' as const, label: 'Tokens' },
  { key: 'cost' as const, label: 'Est. cost' },
] as const

const ALL_VALUE = '__all__'
const UNASSIGNED_WORKSPACE_FILTER = '__unassigned__'

function parseYmdLocal(ymd: string): Date | null {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(ymd.trim())
  if (!match)
    return null
  const year = Number(match[1])
  const month = Number(match[2])
  const day = Number(match[3])
  const d = new Date(year, month - 1, day, 0, 0, 0, 0)
  if (d.getFullYear() !== year || d.getMonth() !== month - 1 || d.getDate() !== day)
    return null
  return d
}

function formatCaptionDate(d: Date): string {
  return d.toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' })
}

export function UsageTabView(props: UsageTabViewProps): JSX.Element {
  const store = () => props.store ?? usageStore
  const nowFn = () => props.now?.() ?? new Date()
  const prefs = usePreferences()

  const paceMode = (): UsagePaceMode => prefs.usagePaceMode()
  const setPaceMode = (next: UsagePaceMode) => prefs.setUsagePaceMode(next)

  const redactPii = (): boolean => prefs.usageRedactPii()
  const setRedactPii = (next: boolean) => prefs.setUsageRedactPii(next)

  const initialToday = untrack(nowFn)
  const initialCustomStart = new Date(initialToday.getFullYear(), initialToday.getMonth(), 1)

  const [mode, setMode] = createSignal<UsageViewMode>('overview')
  const [range, setRange] = createSignal<UsageRangePreset>('30d')
  const [customStart, setCustomStart] = createSignal(formatLocalYmd(initialCustomStart))
  const [customEnd, setCustomEnd] = createSignal(formatLocalYmd(initialToday))
  const [metric, setMetric] = createSignal<UsageChartMetric>('tokens')

  // Multi-dimensional filters
  const [providerFilter, setProviderFilter] = createSignal<string>(ALL_VALUE)
  const [workerFilter, setWorkerFilter] = createSignal<string>(ALL_VALUE)
  const [accountFilter, setAccountFilter] = createSignal<string>(ALL_VALUE)
  const [modelFilter, setModelFilter] = createSignal<string>(ALL_VALUE)
  const [workspaceFilter, setWorkspaceFilter] = createSignal<string>(ALL_VALUE)
  const [scopeLeapMuxOnly, setScopeLeapMuxOnly] = createSignal(false)
  const [excludedOfflineIds, setExcludedOfflineIds] = createSignal<Set<string>>(new Set())
  const [hiddenSeries, setHiddenSeries] = createSignal<Set<UsageSeriesKey>>(new Set())

  // Data state
  const [overview, setOverview] = createSignal<MergedUsageOverview | null>(null)
  const [overviewLoading, setOverviewLoading] = createSignal(false)
  const [sessions, setSessions] = createSignal<WorkerUsageSessionItem[]>([])
  const [sessionsLoading, setSessionsLoading] = createSignal(false)
  const [sessionsLoadingMore, setSessionsLoadingMore] = createSignal(false)
  const [sessionsHasMore, setSessionsHasMore] = createSignal(false)
  const [sessionCursors, setSessionCursors] = createSignal<Record<string, string>>({})
  const [sessionSearch, setSessionSearch] = createSignal('')
  const [refreshingQuotas, setRefreshingQuotas] = createSignal(false)
  const [refreshNotice, setRefreshNotice] = createSignal('')
  const [pendingConsentWorkers, setPendingConsentWorkers] = createSignal<WorkerNotAskedProviders[]>([])
  const [priceOverrideModal, setPriceOverrideModal] = createSignal<{
    modelPattern: string
    existing?: UsagePriceOverride | undefined
  } | null>(null)
  const [refreshVersion, setRefreshVersion] = createSignal(0)

  // React to usageModeTarget requests from handleOpenUsageTab
  let lastConsumedNonce: number | null = null
  const activeModeTarget = () => props.modeTarget ?? props.tabMetadata?.get(props.tabId)?.usageModeTarget ?? null
  createEffect(() => {
    const target = activeModeTarget()
    if (!target || target.nonce === lastConsumedNonce)
      return
    lastConsumedNonce = target.nonce
    setMode(target.mode)
    if (props.onConsumeModeTarget) {
      props.onConsumeModeTarget(target.nonce)
    }
    else if (props.tabMetadata) {
      if (props.tabMetadata.get(props.tabId)?.usageModeTarget?.nonce === target.nonce)
        props.tabMetadata.patch(props.tabId, { usageModeTarget: null })
    }
  })

  // Resolve known Workers (explicit prop or fallback from quota store)
  const allWorkers = createMemo<UsageWorkerTarget[]>(() =>
    resolveUsageWorkerTargets(props.workers, store().quotaByWorker),
  )

  const filteredWorkers = createMemo<UsageWorkerTarget[]>(() => {
    const wf = workerFilter()
    const list = allWorkers()
    if (wf === ALL_VALUE)
      return list
    return list.filter(w => w.id === wf)
  })

  // Date window calculation
  const dateWindow = createMemo(() => {
    const now = nowFn()
    const endOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate(), 23, 59, 59, 999)
    const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate(), 0, 0, 0, 0)
    const preset = range()

    let start: Date
    let end: Date
    let granularity: 'day' | 'hour' = 'day'
    let days: number

    if (preset === 'today') {
      start = startOfToday
      end = endOfToday
      granularity = 'hour'
      days = 1
    }
    else if (preset === '7d') {
      start = new Date(startOfToday)
      start.setDate(start.getDate() - 6)
      end = endOfToday
      days = 7
    }
    else if (preset === '30d') {
      start = new Date(startOfToday)
      start.setDate(start.getDate() - 29)
      end = endOfToday
      days = 30
    }
    else {
      const parsedStart = parseYmdLocal(customStart()) ?? startOfToday
      const parsedEndBase = parseYmdLocal(customEnd()) ?? startOfToday
      const [sDate, eBase] = parsedStart <= parsedEndBase
        ? [parsedStart, parsedEndBase]
        : [parsedEndBase, parsedStart]
      start = sDate
      end = new Date(eBase.getFullYear(), eBase.getMonth(), eBase.getDate(), 23, 59, 59, 999)
      days = Math.max(1, Math.round((end.getTime() - start.getTime()) / (24 * 60 * 60 * 1000)))
      granularity = days <= 1
        ? 'hour'
        : 'day'
    }

    const caption = preset === 'today'
      ? `Today · ${formatCaptionDate(now)} · Per hour`
      : `${formatCaptionDate(start)} – ${formatCaptionDate(end)}`

    return {
      startRfc3339: start.toISOString(),
      endRfc3339: end.toISOString(),
      startDayKey: formatLocalYmd(start),
      granularity,
      days,
      caption,
    }
  })

  const activeFilter = createMemo<MessageInitShape<typeof UsageFilterSchema>>(() => {
    const win = dateWindow()
    const providers: AgentProvider[] = providerFilter() !== ALL_VALUE
      ? [
          Number(providerFilter()) as AgentProvider,
        ]
      : []
    const modelIds = modelFilter() !== ALL_VALUE
      ? [
          modelFilter(),
        ]
      : []
    const af = accountFilter()
    const accounts: MessageInitShape<typeof UsageAccountFilterSchema>[] = []
    if (af !== ALL_VALUE) {
      const sep = af.indexOf(':')
      if (sep > 0) {
        const provider = Number(af.slice(0, sep)) as AgentProvider
        const canonicalKey = af.slice(sep + 1)
        const keySet = new Set<string>([canonicalKey])
        const matched = untrack(() => overview()?.accounts ?? []).find(
          a => a.agentProvider === provider && a.effectiveIdentityKey === canonicalKey,
        )
        for (const k of matched?.identityKeys ?? [])
          keySet.add(k)
        const providerPrefix = `${provider}:`
        for (const [aliasKey, target] of Object.entries(store().accountLinks())) {
          if (target !== canonicalKey)
            continue
          if (aliasKey.startsWith(providerPrefix))
            keySet.add(aliasKey.slice(providerPrefix.length))
          else if (!aliasKey.includes(':'))
            keySet.add(aliasKey)
        }
        for (const identityKey of keySet)
          accounts.push({ agentProvider: provider, identityKey })
      }
    }
    const wsf = workspaceFilter()
    const includeUnassignedWorkspace = wsf === UNASSIGNED_WORKSPACE_FILTER
    const workspaceHints = !includeUnassignedWorkspace && wsf !== ALL_VALUE
      ? [wsf]
      : []
    return {
      startRfc3339: win.startRfc3339,
      endRfc3339: win.endRfc3339,
      providers,
      modelIds,
      accounts,
      workspaceHints,
      includeUnassignedWorkspace,
      scope: scopeLeapMuxOnly()
        ? UsageScopeFilter.LEAPMUX_ONLY
        : UsageScopeFilter.ALL_ACTIVITY,
    }
  })

  // Deduplicated quotas & live operational activity
  const workerNameMap = createMemo(() => buildWorkerNameMap(allWorkers()))

  const quotas = createMemo(() => {
    const pf = providerFilter()
    const wf = workerFilter()
    return store().getDeduplicatedQuotas({
      workerNames: workerNameMap(),
      paceMode: paceMode(),
      now: nowFn(),
      ...(wf !== ALL_VALUE
        ? { workerId: wf }
        : {}),
      ...(pf !== ALL_VALUE
        ? {
            provider: Number(pf) as AgentProvider,
          }
        : {}),
    })
  })

  const burningTabs = createMemo(() => {
    const pf = providerFilter()
    const wf = workerFilter()
    const targetProvider = pf !== ALL_VALUE
      ? Number(pf) as AgentProvider
      : null
    return store().burningTabs().filter(item =>
      (targetProvider === null || item.tab.agentProvider === targetProvider)
      && (wf === ALL_VALUE || item.workerId === wf),
    )
  })

  const scheduledRetries = createMemo(() => {
    const pf = providerFilter()
    const wf = workerFilter()
    const targetProvider = pf !== ALL_VALUE
      ? Number(pf) as AgentProvider
      : null
    return store().scheduledRetries().filter(item =>
      (targetProvider === null || item.retry.agentProvider === targetProvider)
      && (wf === ALL_VALUE || item.workerId === wf),
    )
  })

  // Fetch Overview when visible and inputs change
  createEffect(() => {
    if (!props.visible)
      return
    void refreshVersion()
    const workers = filteredWorkers()
    const filter = activeFilter()
    const granularity = dateWindow().granularity
    const excluded = excludedOfflineIds()

    if (workers.length === 0) {
      setOverview(null)
      setOverviewLoading(false)
      return
    }

    const controller = new AbortController()
    onCleanup(() => controller.abort())

    setOverviewLoading(true)
    void store().queryOverview(filter, {
      workers,
      includePriorPeriod: true,
      includeOfflineCached: true,
      excludeOfflineWorkerIds: excluded,
      granularity,
      signal: controller.signal,
    }).then((result) => {
      if (!controller.signal.aborted)
        setOverview(result)
    }).catch((err: unknown) => {
      if (!controller.signal.aborted)
        showWarnToast('Failed to query usage overview', err)
    }).finally(() => {
      if (!controller.signal.aborted)
        setOverviewLoading(false)
    })
  })

  // Fetch Sessions when in Sessions mode and visible
  let sessionsGeneration = 0
  let loadMoreController: AbortController | null = null
  const cancelInFlightLoadMore = () => {
    sessionsGeneration++
    if (loadMoreController) {
      loadMoreController.abort()
      loadMoreController = null
    }
    setSessionsLoadingMore(false)
  }
  onCleanup(cancelInFlightLoadMore)

  createEffect(() => {
    if (!props.visible || mode() !== 'sessions')
      return
    void refreshVersion()
    const workers = filteredWorkers()
    const filter = activeFilter()
    const search = sessionSearch().trim()

    cancelInFlightLoadMore()

    if (!workers.some(w => w.online)) {
      setSessions([])
      setSessionsHasMore(false)
      setSessionCursors({})
      setSessionsLoading(false)
      return
    }

    const controller = new AbortController()
    onCleanup(() => {
      controller.abort()
      cancelInFlightLoadMore()
    })

    setSessionsLoading(true)
    void store().querySessions(filter, {
      workers,
      limit: 50,
      searchQuery: search,
      signal: controller.signal,
    }).then((res) => {
      if (controller.signal.aborted)
        return
      setSessions(res.sessions)
      setSessionCursors(res.nextCursorByWorker)
      setSessionsHasMore(res.hasMore)
    }).catch((err: unknown) => {
      if (!controller.signal.aborted)
        showWarnToast('Failed to load usage sessions', err)
    }).finally(() => {
      if (!controller.signal.aborted)
        setSessionsLoading(false)
    })
  })

  // Check first-open local CLI history scan consent across online Workers
  const onlineWorkersKey = createMemo(() =>
    allWorkers().filter(w => w.online).map(w => w.id).sort().join(','),
  )

  createEffect(() => {
    if (!props.visible)
      return
    const key = onlineWorkersKey()
    if (!key) {
      setPendingConsentWorkers([])
      return
    }
    const online = untrack(() => allWorkers().filter(w => w.online))
    const activeStore = untrack(() => store())
    const controller = new AbortController()
    onCleanup(() => controller.abort())

    void Promise.all(online.map(async (w) => {
      try {
        const cfg = await activeStore.getConfig(w.id, controller.signal)
        const notAsked = cfg.providerScans
          .filter(ps => ps.consent === UsageScanConsent.NOT_ASKED)
          .map(ps => ps.agentProvider)
        return notAsked.length > 0
          ? { workerId: w.id, workerName: w.name, providers: notAsked }
          : null
      }
      catch {
        return null
      }
    })).then((results) => {
      if (controller.signal.aborted)
        return
      setPendingConsentWorkers(results.filter((r): r is WorkerNotAskedProviders => r !== null))
    })
  })

  // Trigger cached on-demand quota refresh when opening Usage across online Workers
  // (honoring each Worker's 5-minute cache and retryAt backoff).
  createEffect(on(
    () => [
      props.visible,
      onlineWorkersKey(),
    ] as const,
    ([visible, key]) => {
      if (!visible || !key)
        return
      const online = untrack(() => allWorkers().filter(w => w.online))
      const activeStore = untrack(() => store())
      const controller = new AbortController()
      onCleanup(() => controller.abort())

      void untrack(() => activeStore.refreshQuotas([], false, {
        workers: online,
        signal: controller.signal,
      })).catch(() => {
        // Passive and cached quotas remain visible; manual Refresh surfaces errors.
      })
    },
  ))

  const handleApplyConsent = async (
    consents: ReadonlyMap<AgentProvider, UsageScanConsent>,
    triggerScanNow: boolean,
  ) => {
    const pending = pendingConsentWorkers()
    if (pending.length === 0)
      return

    const succeededIds = new Set<string>()
    const errors: string[] = []
    const activeStore = store()
    await Promise.all(pending.map(async (w) => {
      const updates = w.providers
        .map((p) => {
          const c = consents.get(p)
          return c !== undefined
            ? { agentProvider: p, consent: c }
            : null
        })
        .filter((u): u is { agentProvider: AgentProvider, consent: UsageScanConsent } => u !== null)
      if (updates.length === 0)
        return
      try {
        await activeStore.updateConfig(w.workerId, {
          scanConsents: updates,
          triggerScanNow,
        })
        succeededIds.add(w.workerId)
      }
      catch {
        errors.push(w.workerName || w.workerId)
      }
    }))

    if (succeededIds.size > 0) {
      setPendingConsentWorkers(prev => prev.filter(w => !succeededIds.has(w.workerId)))
      setRefreshVersion(v => v + 1)
    }

    if (errors.length > 0) {
      showWarnToast(`Failed to save scan consent on: ${errors.join(', ')}`)
      return
    }
    setPendingConsentWorkers([])
    showInfoToast(
      triggerScanNow
        ? `Enabled local CLI history scanning on ${pending.map(w => w.workerName).join(', ')}.`
        : 'Kept LeapMux-only tracking (you can opt in anytime in Preferences → Usage).',
    )
  }

  const handleLoadMoreSessions = async () => {
    if (sessionsLoadingMore() || !sessionsHasMore())
      return
    const gen = sessionsGeneration
    const controller = new AbortController()
    loadMoreController = controller
    setSessionsLoadingMore(true)
    try {
      const res = await store().querySessions(activeFilter(), {
        workers: filteredWorkers(),
        limit: 50,
        cursorByWorker: sessionCursors(),
        searchQuery: sessionSearch().trim(),
        signal: controller.signal,
      })
      if (gen !== sessionsGeneration || controller.signal.aborted)
        return
      const existingKeys = new Set(sessions().map(s => `${s.session.agentProvider}:${s.session.agentSessionId}`))
      const appended = res.sessions.filter(s => !existingKeys.has(`${s.session.agentProvider}:${s.session.agentSessionId}`))
      setSessions(prev => [
        ...prev,
        ...appended,
      ])
      setSessionCursors(res.nextCursorByWorker)
      setSessionsHasMore(res.hasMore)
    }
    catch (err) {
      if (gen === sessionsGeneration && !controller.signal.aborted)
        showWarnToast('Failed to load additional sessions', err)
    }
    finally {
      if (loadMoreController === controller)
        loadMoreController = null
      if (gen === sessionsGeneration && !controller.signal.aborted)
        setSessionsLoadingMore(false)
    }
  }

  const handleRefreshQuotas = async () => {
    if (refreshingQuotas())
      return
    setRefreshingQuotas(true)
    setRefreshNotice('')
    try {
      const providers: AgentProvider[] = providerFilter() !== ALL_VALUE
        ? [
            Number(providerFilter()) as AgentProvider,
          ]
        : []
      const result = await store().refreshQuotas(providers, false, {
        workers: filteredWorkers(),
      })
      const retryHints: string[] = []
      let cachedCount = 0
      for (const statuses of Object.values(result.providerStatusesByWorker)) {
        for (const st of statuses) {
          if (st.servedFromCache)
            cachedCount++
          if (st.retryAfter)
            retryHints.push(`${agentProviderLabel(st.agentProvider)} retry after ${st.retryAfter}`)
        }
      }
      if (retryHints.length > 0) {
        setRefreshNotice(`Rate-limited: ${retryHints.join(' · ')}`)
      }
      else if (cachedCount > 0) {
        setRefreshNotice('Limits refreshed. For some agents, LeapMux used a result that is less than 5 minutes old.')
      }
      else if (result.refreshedWorkerIds.length > 0) {
        setRefreshNotice(`Refreshed quotas across ${result.refreshedWorkerIds.length} Worker${result.refreshedWorkerIds.length === 1
          ? ''
          : 's'}.`)
      }
    }
    catch (err) {
      showWarnToast('Failed to refresh quotas', err)
    }
    finally {
      setRefreshingQuotas(false)
    }
  }

  const handleOpenPriceOverride = async (modelPattern: string) => {
    let existing: UsagePriceOverride | undefined
    const firstOnline = allWorkers().find(w => w.online)
    if (firstOnline) {
      try {
        const resp = await store().listPriceOverrides(firstOnline.id)
        existing = resp.overrides.find(o => o.modelPattern === modelPattern)
      }
      catch {
        // Proceed with empty defaults if lookup fails.
      }
    }
    setPriceOverrideModal({ modelPattern, existing })
  }

  const handleToggleOfflineWorker = (workerId: string) => {
    setExcludedOfflineIds((prev) => {
      const next = new Set(prev)
      if (next.has(workerId))
        next.delete(workerId)
      else
        next.add(workerId)
      return next
    })
  }

  const handleAlignBillingCycle = () => {
    const now = nowFn()
    const firstOfMonth = new Date(now.getFullYear(), now.getMonth(), 1)
    setCustomStart(formatLocalYmd(firstOfMonth))
    setCustomEnd(formatLocalYmd(now))
  }

  const handleExportCsv = () => {
    const stamp = formatLocalYmd(nowFn())
    if (mode() === 'sessions') {
      const csv = exportUsageSessionsToCsv(sessions(), {
        redactPii: redactPii(),
      })
      downloadUsageBlob(csv, `usage-sessions-${stamp}.csv`, 'text/csv;charset=utf-8')
      showInfoToast(`Exported ${sessions().length} sessions to usage-sessions-${stamp}.csv`)
      return
    }
    const ov = overview()
    if (!ov) {
      showWarnToast('No usage data to export')
      return
    }
    const csv = exportUsageOverviewToCsv(ov, {
      redactPii: redactPii(),
    })
    downloadUsageBlob(csv, `usage-${stamp}.csv`, 'text/csv;charset=utf-8')
    showInfoToast(`Exported filtered usage to usage-${stamp}.csv`)
  }

  const handleExportJson = () => {
    const stamp = formatLocalYmd(nowFn())
    const payload = mode() === 'sessions'
      ? {
          exportedAt: nowFn().toISOString(),
          redactPii: redactPii(),
          sessions: sessions(),
        }
      : {
          exportedAt: nowFn().toISOString(),
          redactPii: redactPii(),
          overview: overview(),
          quotas: quotas(),
        }
    const json = exportUsageToJson(payload, {
      redactPii: redactPii(),
    })
    downloadUsageBlob(json, `usage-${stamp}.json`, 'application/json;charset=utf-8')
    showInfoToast(`Exported filtered usage to usage-${stamp}.json`)
  }

  // SelectMenu option lists
  const providerOptions = createMemo<SelectMenuOption[]>(() => [
    { value: ALL_VALUE, label: `All agents (${PROVIDER_DISPLAY_ORDER.length})` },
    ...PROVIDER_DISPLAY_ORDER.map(p => ({
      value: String(p),
      label: agentProviderLabel(p),
    })),
  ])

  const workerOptions = createMemo<SelectMenuOption[]>(() => [
    { value: ALL_VALUE, label: `All Workers (${allWorkers().length})` },
    ...allWorkers().map(w => ({
      value: w.id,
      label: w.name,
      detail: {
        text: () => (w.online ? 'online' : 'offline'),
      },
    })),
  ])

  const accountOptions = createMemo<SelectMenuOption[]>(() => {
    const accounts = overview()?.accounts ?? []
    return [
      { value: ALL_VALUE, label: `All accounts (${accounts.length})` },
      ...accounts.map((a) => {
        const prov = agentProviderLabel(a.agentProvider)
        const name = redactPii()
          ? `${prov} · [redacted]`
          : `${prov} · ${a.displayLabel || a.emailRedacted || a.effectiveIdentityKey}`
        const filterKey = `${a.agentProvider}:${a.effectiveIdentityKey}`
        return {
          value: filterKey,
          label: name,
          ...(a.planTier
            ? {
                detail: {
                  text: () => a.planTier,
                },
              }
            : {}),
        }
      }),
    ]
  })

  const modelOptions = createMemo<SelectMenuOption[]>(() => {
    const models = overview()?.byModel ?? []
    const seen = new Set<string>()
    const opts: SelectMenuOption[] = [
      { value: ALL_VALUE, label: 'All models' },
    ]
    for (const m of models) {
      if (!m.filterValue || seen.has(m.filterValue))
        continue
      seen.add(m.filterValue)
      opts.push({
        value: m.filterValue,
        label: m.label,
      })
    }
    return opts
  })

  const workspaceOptions = createMemo<SelectMenuOption[]>(() => {
    const workspaces = overview()?.byWorkspace ?? []
    const seen = new Set<string>()
    let hasUnassigned = false
    const opts: SelectMenuOption[] = [
      { value: ALL_VALUE, label: 'All workspaces' },
    ]
    for (const ws of workspaces) {
      if (!ws.filterValue) {
        hasUnassigned = true
        continue
      }
      if (seen.has(ws.filterValue))
        continue
      seen.add(ws.filterValue)
      opts.push({
        value: ws.filterValue,
        label: redactPii()
          ? '[redacted workspace]'
          : ws.label,
      })
    }
    if (hasUnassigned) {
      opts.push({
        value: UNASSIGNED_WORKSPACE_FILTER,
        label: UNASSIGNED_WORKSPACE_LABEL,
      })
    }
    return opts
  })

  const cachedAtByWorker = createMemo(() => {
    const map = new Map<string, string>()
    for (const st of overview()?.workerStatuses ?? []) {
      if (st.cachedAt)
        map.set(st.workerId, st.cachedAt)
    }
    for (const [id, rec] of Object.entries(store().quotaByWorker)) {
      if (rec?.cachedAt && !map.has(id))
        map.set(id, rec.cachedAt)
    }
    return map
  })

  const toggleSeries = (series: UsageSeriesKey) => {
    setHiddenSeries((prev) => {
      const next = new Set(prev)
      if (next.has(series))
        next.delete(series)
      else
        next.add(series)
      return next
    })
  }

  return (
    <div class={styles.usageRoot} data-testid="usage-tab-view" data-mode={mode()}>
      <div class={styles.scrollBody}>
        {/* Top Header */}
        <div class={styles.topRow}>
          <div class={styles.titleBlock}>
            <h1 class={styles.viewTitle}>Usage</h1>
            <span class={styles.rangeCaption} data-testid="usage-range-caption">
              {dateWindow().caption}
            </span>
          </div>

          <div class={styles.topActions}>
            <PillGroup
              label="Dashboard mode"
              options={MODE_OPTIONS}
              selectedKey={mode()}
              onSelect={setMode}
              small
            />
            <Show when={mode() !== 'limits'}>
              <PillGroup
                label="Time range"
                options={RANGE_OPTIONS}
                selectedKey={range()}
                onSelect={setRange}
                small
              />
              <PillGroup
                label="Primary metric"
                options={METRIC_OPTIONS}
                selectedKey={metric()}
                onSelect={setMetric}
                small
              />
            </Show>
          </div>
        </div>

        {/* First-Open Local CLI History Scan Consent Banner */}
        <UsageScanConsentBanner
          pendingWorkers={pendingConsentWorkers()}
          onApplyConsent={handleApplyConsent}
        />

        {/* Custom Date Range Inline Bar */}
        <Show when={mode() !== 'limits' && range() === 'custom'}>
          <div class={styles.inlineBanner} data-testid="usage-custom-range-bar">
            <div class={styles.bannerRow}>
              <strong>Custom range:</strong>
              <input
                type="text"
                class={styles.dateInput}
                aria-label="Start date"
                value={customStart()}
                onInput={e => setCustomStart(e.currentTarget.value)}
                data-testid="usage-custom-start"
              />
              <span class={styles.mutedText}>to</span>
              <input
                type="text"
                class={styles.dateInput}
                aria-label="End date"
                value={customEnd()}
                onInput={e => setCustomEnd(e.currentTarget.value)}
                data-testid="usage-custom-end"
              />
              <span class={`${styles.tag} ${styles.tabular}`}>
                {dateWindow().days}
                {' '}
                {dateWindow().days === 1
                  ? 'day'
                  : 'days'}
                {' · '}
                {dateWindow().granularity === 'hour'
                  ? 'Per hour'
                  : 'Per day'}
              </span>
            </div>
            <button
              type="button"
              class={styles.outlineToggle}
              onClick={handleAlignBillingCycle}
              data-testid="usage-align-billing-cycle"
            >
              Align to Billing Cycle
            </button>
          </div>
        </Show>

        {/* Multi-Dimensional Filter Row */}
        <div class={styles.filterRow} data-testid="usage-filter-row">
          <SelectMenu
            variant="chip"
            ariaLabel="Filter by agent"
            options={providerOptions()}
            value={providerFilter()}
            onChange={setProviderFilter}
            emptyLabel="No agents"
            customized={providerFilter() !== ALL_VALUE}
            triggerTestId="usage-filter-provider"
          />
          <SelectMenu
            variant="chip"
            ariaLabel="Filter by Worker"
            options={workerOptions()}
            value={workerFilter()}
            onChange={setWorkerFilter}
            emptyLabel="No Workers"
            customized={workerFilter() !== ALL_VALUE}
            triggerTestId="usage-filter-worker"
          />
          <SelectMenu
            variant="chip"
            ariaLabel="Filter by account"
            options={accountOptions()}
            value={accountFilter()}
            onChange={setAccountFilter}
            emptyLabel="No accounts"
            customized={accountFilter() !== ALL_VALUE}
            triggerTestId="usage-filter-account"
          />
          <SelectMenu
            variant="chip"
            ariaLabel="Filter by model"
            options={modelOptions()}
            value={modelFilter()}
            onChange={setModelFilter}
            emptyLabel="No models"
            customized={modelFilter() !== ALL_VALUE}
            triggerTestId="usage-filter-model"
          />
          <SelectMenu
            variant="chip"
            ariaLabel="Filter by workspace"
            options={workspaceOptions()}
            value={workspaceFilter()}
            onChange={setWorkspaceFilter}
            emptyLabel="No workspaces"
            customized={workspaceFilter() !== ALL_VALUE}
            triggerTestId="usage-filter-workspace"
          />

          <button
            type="button"
            class={scopeLeapMuxOnly()
              ? `${styles.outlineToggle} ${styles.outlineToggleActive}`
              : styles.outlineToggle}
            aria-pressed={scopeLeapMuxOnly()}
            onClick={() => setScopeLeapMuxOnly(v => !v)}
            data-testid="usage-scope-toggle"
          >
            {scopeLeapMuxOnly()
              ? 'Scope: LeapMux Only'
              : 'Scope: All Activity'}
          </button>

          <button
            type="button"
            class={redactPii()
              ? `${styles.outlineToggle} ${styles.outlineToggleActive}`
              : styles.outlineToggle}
            aria-pressed={redactPii()}
            onClick={() => setRedactPii(!redactPii())}
            data-testid="usage-redact-toggle"
          >
            <Icon
              icon={redactPii()
                ? EyeOff
                : Eye}
              size="xs"
            />
            {redactPii()
              ? 'Redact PII: On'
              : 'Redact PII'}
          </button>

          <DropdownMenu
            aria-label="Export Usage Data"
            data-testid="usage-export-menu"
            trigger={triggerProps => (
              <button
                {...triggerProps}
                type="button"
                class={styles.outlineToggle}
                data-testid="usage-export-trigger"
              >
                <Icon icon={Download} size="xs" />
                <span>Export</span>
                <Icon icon={ChevronDown} size="xs" />
              </button>
            )}
          >
            <button type="button" role="menuitem" onClick={handleExportCsv} data-testid="usage-export-csv">
              Export CSV
            </button>
            <button type="button" role="menuitem" onClick={handleExportJson} data-testid="usage-export-json">
              Export JSON
            </button>
          </DropdownMenu>

          {/* Worker Online / Offline Health Pills */}
          <Show when={allWorkers().length > 0}>
            <span class={styles.workerHealth} data-testid="usage-worker-health">
              <For each={allWorkers()}>
                {(w) => {
                  const isExcluded = () => excludedOfflineIds().has(w.id)
                  const cachedAge = () => formatRelativeAge(cachedAtByWorker().get(w.id), nowFn().getTime())
                  return (
                    <Show
                      when={!w.online}
                      fallback={(
                        <span class={styles.workerPill} data-worker-pill={w.id} data-online="true">
                          <span class={`${styles.dot} ${styles.dotOk}`} />
                          <span>{w.name}</span>
                        </span>
                      )}
                    >
                      <Tooltip text={isExcluded()
                        ? `Include cached offline data from ${w.name}`
                        : `Exclude cached offline data from ${w.name}`}
                      >
                        <button
                          type="button"
                          class={isExcluded()
                            ? `${styles.workerPillButton} ${styles.workerPillExcluded}`
                            : styles.workerPillButton}
                          aria-pressed={!isExcluded()}
                          onClick={() => handleToggleOfflineWorker(w.id)}
                          data-worker-pill={w.id}
                          data-online="false"
                          data-excluded={isExcluded()
                            ? 'true'
                            : 'false'}
                        >
                          <span class={`${styles.dot} ${styles.dotMuted}`} />
                          <span>
                            {w.name}
                            <Show when={cachedAge()}>
                              {age => ` (${age()})`}
                            </Show>
                          </span>
                        </button>
                      </Tooltip>
                    </Show>
                  )
                }}
              </For>
            </span>
          </Show>
        </div>

        {/* Mode Panes */}
        <Show when={mode() === 'overview'}>
          <UsageOverviewPane
            overview={overview()}
            quotas={quotas()}
            metric={metric()}
            granularity={dateWindow().granularity}
            rangeDays={dateWindow().days}
            rangeStartDayKey={dateWindow().startDayKey}
            selectedProvider={providerFilter() !== ALL_VALUE
              ? Number(providerFilter()) as AgentProvider
              : null}
            scopeLeapMuxOnly={scopeLeapMuxOnly()}
            redactPii={redactPii()}
            paceMode={paceMode()}
            loading={overviewLoading()}
            now={nowFn()}
            hiddenSeries={hiddenSeries()}
            onToggleSeries={toggleSeries}
            onSelectProvider={p => setProviderFilter(p === null
              ? ALL_VALUE
              : String(p))}
            onJumpToLimits={() => setMode('limits')}
            onOpenPriceOverride={m => void handleOpenPriceOverride(m)}
          />
        </Show>

        <Show when={mode() === 'limits'}>
          <UsageLimitsPane
            quotas={quotas()}
            burningTabs={burningTabs()}
            scheduledRetries={scheduledRetries()}
            paceMode={paceMode()}
            redactPii={redactPii()}
            refreshing={refreshingQuotas()}
            refreshNotice={refreshNotice()}
            now={nowFn()}
            onTogglePaceMode={() => setPaceMode(paceMode() === 'workday'
              ? 'continuous'
              : 'workday')}
            onRefreshQuotas={handleRefreshQuotas}
            onFocusTab={props.onFocusTab}
            onInterruptAgent={props.onInterruptAgent}
            onCancelRetry={props.onCancelRetry}
          />
        </Show>

        <Show when={mode() === 'sessions'}>
          <UsageSessionsPane
            sessions={sessions()}
            loading={sessionsLoading()}
            loadingMore={sessionsLoadingMore()}
            hasMore={sessionsHasMore()}
            searchQuery={sessionSearch()}
            redactPii={redactPii()}
            store={store()}
            onSearchChange={setSessionSearch}
            onLoadMore={() => void handleLoadMoreSessions()}
            onFocusTab={props.onFocusTab}
            onJumpToAgentTurn={props.onJumpToAgentTurn}
          />
        </Show>
      </div>

      <Show when={priceOverrideModal()}>
        {modal => (
          <UsagePriceOverrideDialog
            initialModelPattern={modal().modelPattern}
            existingOverride={modal().existing}
            workers={allWorkers()}
            store={store()}
            onSaved={() => setRefreshVersion(v => v + 1)}
            onPricesUpdated={() => setRefreshVersion(v => v + 1)}
            onClose={() => setPriceOverrideModal(null)}
          />
        )}
      </Show>
    </div>
  )
}
