import type {
  AgentLaunchEnvironment,
  AgentProvider,
} from '~/generated/proto/leapmux/v1/agent_pb'
import type { AgentCheckEntry } from '~/lib/agentReadiness'
import Check from 'lucide-solid/icons/check'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import { batch, createEffect, createMemo, createSignal, For, Match, onCleanup, onMount, Show, Switch, untrack } from 'solid-js'
import { workerAgent } from '~/api/workerRpc'
import { Alert } from '~/components/common/Alert'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { StatusDot } from '~/components/common/StatusDot'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { clearPreferencesTarget, preferencesTarget } from '~/components/shell/UserMenuState'
import { useAuth } from '~/context/AuthContext'
import { PROVIDER_DISPLAY_ORDER } from '~/generated/contracts/providers'
import { AgentProviderReadiness } from '~/generated/proto/leapmux/v1/agent_pb'
import { agentAlertVariant, isAgentFault } from '~/lib/agentReadiness'
import { formatErrorMessage, isAbortError } from '~/lib/errors'
import { listAllWorkers } from '~/lib/listAllWorkers'
import { formatMachineOS } from '~/lib/machineOs'
import { mapWithConcurrency } from '~/lib/mapWithConcurrency'
import { pluralize } from '~/lib/plural'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { statusDotDanger, statusDotSuccess } from '~/styles/statusDot.css'
import { AgentDiagnosticPanel } from './AgentDiagnosticPanel'
import * as styles from './Agents.css'

interface WorkerAgentRow {
  id: string
  online: boolean
  installedCount: number | undefined
  listLoading: boolean
  listError: string | undefined
  checked: boolean
  checking: boolean
  environment: AgentLaunchEnvironment | undefined
  diagnostics: ReadonlyMap<AgentProvider, AgentCheckEntry>
}

interface WorkerSummary {
  readyCount: number
  problemCount: number
  hasDanger: boolean
  checkingCount: number
}

function summarizeWorkerDiagnostics(diagnostics: ReadonlyMap<AgentProvider, AgentCheckEntry>): WorkerSummary {
  let readyCount = 0
  let problemCount = 0
  let hasDanger = false
  let checkingCount = 0
  for (const entry of diagnostics.values()) {
    if (entry.status === 'checking') {
      checkingCount++
      continue
    }
    if (isAgentFault(entry)) {
      problemCount++
      if (agentAlertVariant(entry) === 'danger')
        hasDanger = true
      continue
    }
    if (entry.status === 'done' && entry.diagnostic.readiness === AgentProviderReadiness.READY)
      readyCount++
  }
  return { readyCount, problemCount, hasDanger, checkingCount }
}

function workerLabel(workerId: string): string {
  const info = workerInfoStore.workerInfo(workerId)
  return info?.name.trim() || workerInfoStore.getName(workerId).trim() || workerId
}

function AgentsSession(props: { scopeSignal: AbortSignal }) {
  const [rows, setRows] = createSignal<WorkerAgentRow[]>([])
  const rowsById = createMemo(() => new Map(rows().map(r => [r.id, r])))
  const rowIds = createMemo(
    () => rows().map(r => r.id),
    [] as string[],
    {
      equals: (a, b) => a.length === b.length && a.every((v, i) => v === b[i]),
    },
  )
  const [loading, setLoading] = createSignal(true)
  const [listingError, setListingError] = createSignal<string | undefined>(undefined)
  const [expandedWorkerId, setExpandedWorkerId] = createSignal<string | null>(null)
  const [checkingAll, setCheckingAll] = createSignal(false)

  const unmountController = new AbortController()
  let listController: AbortController | null = null
  const workerControllers = new Map<string, AbortController>()
  const agentControllers = new Map<string, AbortController>()

  let observationVersion = 0
  const listVersions = new Map<string, number>()
  const workerVersions = new Map<string, number>()
  const agentVersions = new Map<string, number>()

  const scopeSignal = untrack(() => props.scopeSignal)
  const sessionSignal = AbortSignal.any([scopeSignal, unmountController.signal])

  function abortAllChecks() {
    listController?.abort()
    listController = null
    for (const c of workerControllers.values())
      c.abort()
    workerControllers.clear()
    for (const c of agentControllers.values())
      c.abort()
    agentControllers.clear()
  }

  const onScopeAbort = () => {
    abortAllChecks()
    setCheckingAll(false)
    setListingError(undefined)
    setExpandedWorkerId(null)
    setRows([])
  }
  scopeSignal.addEventListener('abort', onScopeAbort, { once: true })

  onCleanup(() => {
    scopeSignal.removeEventListener('abort', onScopeAbort)
    abortAllChecks()
    unmountController.abort()
  })

  function updateRow(workerId: string, updater: (row: WorkerAgentRow) => WorkerAgentRow) {
    setRows(prev => prev.map(row => row.id === workerId
      ? updater(row)
      : row))
  }

  async function loadWorkerProviderCount(workerId: string, signal: AbortSignal) {
    const version = ++observationVersion
    listVersions.set(workerId, version)
    updateRow(workerId, row => ({
      ...row,
      listLoading: true,
      listError: undefined,
    }))
    try {
      const resp = await workerAgent.listAvailableProviders(workerId, {}, { signal })
      if (signal.aborted || listVersions.get(workerId) !== version)
        return
      updateRow(workerId, row => ({
        ...row,
        installedCount: resp.providers.length,
        listLoading: false,
        listError: undefined,
      }))
    }
    catch (err) {
      if (signal.aborted || isAbortError(err) || listVersions.get(workerId) !== version)
        return
      updateRow(workerId, row => ({
        ...row,
        listLoading: false,
        listError: formatErrorMessage(err),
      }))
    }
  }

  async function loadWorkers() {
    if (sessionSignal.aborted)
      return
    listController?.abort()
    const controller = new AbortController()
    listController = controller
    const signal = AbortSignal.any([sessionSignal, controller.signal])
    setLoading(true)
    setListingError(undefined)
    try {
      const workers = await listAllWorkers(signal)
      if (signal.aborted)
        return
      const nextRows: WorkerAgentRow[] = workers.map(w => ({
        id: w.id,
        online: w.online,
        installedCount: undefined,
        listLoading: w.online,
        listError: undefined,
        checked: false,
        checking: false,
        environment: undefined,
        diagnostics: new Map(),
      }))
      batch(() => {
        setRows(nextRows)
        setLoading(false)
      })

      const onlineWorkers = nextRows.filter(w => w.online)
      for (const w of onlineWorkers)
        void workerInfoStore.fetchWorkerInfo(w.id)
      await mapWithConcurrency(onlineWorkers, 4, w => loadWorkerProviderCount(w.id, signal))
    }
    catch (err) {
      if (signal.aborted || isAbortError(err))
        return
      setListingError(formatErrorMessage(err))
      setLoading(false)
    }
    finally {
      if (listController === controller)
        listController = null
    }
  }

  async function diagnoseProvider(opts: {
    workerId: string
    provider: AgentProvider
    refresh: boolean
    signal: AbortSignal
    isStale: () => boolean
    selectEnvironment: (current: AgentLaunchEnvironment | undefined, incoming: AgentLaunchEnvironment | undefined) => AgentLaunchEnvironment | undefined
  }) {
    try {
      const resp = await workerAgent.diagnoseAgentProvider(
        opts.workerId,
        { provider: opts.provider, refresh: opts.refresh },
        { signal: opts.signal, waitWhileConnected: true, retryUnavailable: false },
      )
      if (opts.signal.aborted || opts.isStale())
        return
      updateRow(opts.workerId, (row) => {
        const nextMap = new Map(row.diagnostics)
        if (resp.diagnostic) {
          nextMap.set(opts.provider, { status: 'done', diagnostic: resp.diagnostic })
        }
        else {
          nextMap.set(opts.provider, { status: 'error', error: 'Empty diagnostic response.' })
        }
        return {
          ...row,
          environment: opts.selectEnvironment(row.environment, resp.environment),
          diagnostics: nextMap,
        }
      })
    }
    catch (err) {
      if (opts.signal.aborted || isAbortError(err) || opts.isStale())
        return
      updateRow(opts.workerId, (row) => {
        const nextMap = new Map(row.diagnostics)
        nextMap.set(opts.provider, { status: 'error', error: formatErrorMessage(err) })
        return {
          ...row,
          diagnostics: nextMap,
        }
      })
    }
  }

  async function checkWorker(workerId: string, refresh: boolean) {
    if (sessionSignal.aborted)
      return
    const current = untrack(() => rows().find(r => r.id === workerId))
    if (!current?.online)
      return

    workerControllers.get(workerId)?.abort()
    const controller = new AbortController()
    workerControllers.set(workerId, controller)
    const signal = AbortSignal.any([sessionSignal, controller.signal])
    const version = ++observationVersion
    workerVersions.set(workerId, version)

    const initialDiagnostics = new Map<AgentProvider, AgentCheckEntry>()
    for (const provider of PROVIDER_DISPLAY_ORDER) {
      agentControllers.get(`${workerId}:${provider}`)?.abort()
      agentControllers.delete(`${workerId}:${provider}`)
      agentVersions.set(`${workerId}:${provider}`, version)
      initialDiagnostics.set(provider, { status: 'checking' })
    }

    updateRow(workerId, row => ({
      ...row,
      checked: true,
      checking: true,
      diagnostics: initialDiagnostics,
    }))

    // Track whether this sweep has already received an environment, preferring
    // error-free replies over transient errors from concurrent siblings while
    // still replacing stale environment data from an earlier sweep.
    let sweepEnvSeen = false
    let sweepHasGoodEnv = false

    try {
      await mapWithConcurrency(PROVIDER_DISPLAY_ORDER, 4, async (provider) => {
        if (signal.aborted)
          return
        const agentKey = `${workerId}:${provider}`
        await diagnoseProvider({
          workerId,
          provider,
          refresh,
          signal,
          isStale: () => workerVersions.get(workerId) !== version || agentVersions.get(agentKey) !== version,
          selectEnvironment: (prev, incoming) => {
            if (!incoming)
              return prev
            if (!sweepEnvSeen) {
              sweepEnvSeen = true
              sweepHasGoodEnv = !incoming.error
              return incoming
            }
            if (sweepHasGoodEnv && incoming.error)
              return prev
            if (!incoming.error)
              sweepHasGoodEnv = true
            return incoming
          },
        })
      })
    }
    finally {
      if (workerControllers.get(workerId) === controller)
        workerControllers.delete(workerId)
      if (!signal.aborted && workerVersions.get(workerId) === version) {
        updateRow(workerId, row => ({
          ...row,
          checking: false,
        }))
      }
    }
  }

  async function checkSingleAgent(workerId: string, provider: AgentProvider) {
    if (sessionSignal.aborted)
      return
    const current = untrack(() => rows().find(r => r.id === workerId))
    if (!current?.online)
      return

    const agentKey = `${workerId}:${provider}`
    agentControllers.get(agentKey)?.abort()
    const controller = new AbortController()
    agentControllers.set(agentKey, controller)
    const signal = AbortSignal.any([sessionSignal, controller.signal])
    const version = ++observationVersion
    agentVersions.set(agentKey, version)

    updateRow(workerId, (row) => {
      const nextMap = new Map(row.diagnostics)
      nextMap.set(provider, { status: 'checking' })
      return {
        ...row,
        checked: true,
        diagnostics: nextMap,
      }
    })

    try {
      await diagnoseProvider({
        workerId,
        provider,
        refresh: true,
        signal,
        isStale: () => agentVersions.get(agentKey) !== version || (workerVersions.get(workerId) ?? 0) > version,
        selectEnvironment: (prev, incoming) => incoming ?? prev,
      })
    }
    finally {
      if (agentControllers.get(agentKey) === controller)
        agentControllers.delete(agentKey)
    }
  }

  async function checkAll() {
    if (sessionSignal.aborted || checkingAll())
      return
    const onlineWorkers = untrack(() => rows().filter(r => r.online))
    if (onlineWorkers.length === 0)
      return
    setCheckingAll(true)
    try {
      await mapWithConcurrency(onlineWorkers, 2, w => checkWorker(w.id, true))
    }
    finally {
      if (!sessionSignal.aborted)
        setCheckingAll(false)
    }
  }

  function toggleWorker(row: WorkerAgentRow) {
    if (expandedWorkerId() === row.id) {
      setExpandedWorkerId(null)
      return
    }
    setExpandedWorkerId(row.id)
    if (row.online && !row.checked && !row.checking)
      void checkWorker(row.id, false)
  }

  onMount(() => {
    void loadWorkers()
  })

  createEffect(() => {
    const target = preferencesTarget('agents')
    if (!target || loading() || listingError())
      return
    const matched = rows().find(r => r.id === target)
    if (matched) {
      setExpandedWorkerId(matched.id)
      if (matched.online && !matched.checked && !matched.checking)
        void checkWorker(matched.id, false)
    }
    clearPreferencesTarget()
  })

  const hasOnlineWorkers = createMemo(() => rows().some(r => r.online))

  return (
    <div class={styles.panel} data-testid="agents-diagnostics">
      <div class={styles.header}>
        <button
          type="button"
          class="outline"
          disabled={loading() || checkingAll() || !hasOnlineWorkers()}
          aria-busy={checkingAll()}
          onClick={() => void checkAll()}
        >
          <Show when={checkingAll()} fallback={<Icon icon={RefreshCw} size="xs" aria-hidden="true" />}>
            <Spinner size="xs" />
          </Show>
          {' '}
          Check All
        </button>
      </div>

      <Show when={listingError()}>
        {err => (
          <Alert variant="warning" label="Could not list all Workers:" class={styles.alertBlock}>
            <span class={styles.inlineError}>
              <span>{err()}</span>
              <button type="button" class="outline" onClick={() => void loadWorkers()}>Retry</button>
            </span>
          </Alert>
        )}
      </Show>

      <Show when={!loading() && rows().length === 0 && !listingError()}>
        <div class={styles.emptyCard}>
          <p class={styles.helpText}>No Workers are registered yet.</p>
        </div>
      </Show>

      <Show when={rows().length > 0 || loading()}>
        <div class={styles.tableWrap}>
          <table class={styles.fleetTable} aria-busy={loading()} role="table">
            <colgroup>
              <col class={styles.workerCol} />
              <col />
            </colgroup>
            <thead role="rowgroup">
              <tr role="row">
                <th scope="col" class={styles.tableHeadCell}>Worker</th>
                <th scope="col" class={styles.tableHeadCell}>Agents</th>
              </tr>
            </thead>
            <tbody role="rowgroup">
              <Show when={loading() && rows().length === 0}>
                <tr role="row">
                  <td role="cell" class={styles.tableCell} colSpan={2}>Loading Workers…</td>
                </tr>
              </Show>
              <For each={rowIds()}>
                {(workerId) => {
                  const row = createMemo(() => rowsById().get(workerId))
                  const selected = () => expandedWorkerId() === workerId
                  const name = () => workerLabel(workerId)
                  const os = () => workerInfoStore.workerInfo(workerId)?.os || workerInfoStore.getOs(workerId) || ''
                  const version = () => workerInfoStore.workerInfo(workerId)?.version
                  const summary = createMemo(() => {
                    const current = row()
                    return current
                      ? summarizeWorkerDiagnostics(current.diagnostics)
                      : { readyCount: 0, problemCount: 0, hasDanger: false, checkingCount: 0 }
                  })
                  return (
                    <Show when={row()}>
                      {current => (
                        <>
                          <tr
                            role="row"
                            data-worker-id={workerId}
                            class={styles.tableRow}
                            classList={{
                              [styles.tableRowSelected]: selected(),
                            }}
                            data-testid={`agents-worker-row-${workerId}`}
                          >
                            <td role="cell" class={styles.tableCell}>
                              <button
                                type="button"
                                class={styles.machineButton}
                                aria-expanded={selected()}
                                aria-controls={`agents-worker-detail-${workerId}`}
                                onClick={() => toggleWorker(current())}
                              >
                                <Icon
                                  icon={selected()
                                    ? ChevronDown
                                    : ChevronRight}
                                  size="xs"
                                  class={styles.machineIcon}
                                  aria-hidden="true"
                                />
                                <WorkerIcon workerId={workerId} os={os()} size="xs" class={styles.machineIcon} />
                                <span class={styles.machineLabel}>{name()}</span>
                              </button>
                              <div class={styles.machineMeta}>
                                <StatusDot
                                  status={current().online
                                    ? 'connected'
                                    : 'disconnected'}
                                  label={current().online
                                    ? 'Online'
                                    : 'Offline'}
                                  class={current().online
                                    ? statusDotSuccess
                                    : statusDotDanger}
                                />
                                <Show when={!current().online}>
                                  <span aria-hidden="true">Offline</span>
                                </Show>
                                {formatMachineOS(os())}
                              </div>
                            </td>
                            <td role="cell" class={styles.tableCell}>
                              <div class={styles.statusCell}>
                                <Switch>
                                  <Match when={!current().online}>
                                    <span class={styles.helpText}>Bring this Worker online to check its agents.</span>
                                  </Match>
                                  <Match when={current().checked}>
                                    <Show when={summary().readyCount > 0}>
                                      <span class="badge compact" data-variant="success">
                                        <Icon icon={Check} size="xs" aria-hidden="true" />
                                        {`${summary().readyCount} ready`}
                                      </span>
                                    </Show>
                                    <Show when={summary().problemCount > 0}>
                                      <span
                                        class="badge compact"
                                        data-variant={summary().hasDanger
                                          ? 'danger'
                                          : 'warning'}
                                      >
                                        {pluralize(summary().problemCount, 'problem')}
                                      </span>
                                    </Show>
                                    <Show when={summary().checkingCount > 0}>
                                      <span class={styles.checkingInline}>
                                        <Spinner size="xs" />
                                        Checking…
                                      </span>
                                    </Show>
                                    <Show when={summary().readyCount === 0 && summary().problemCount === 0 && summary().checkingCount === 0}>
                                      <span class={styles.mutedState}>No agents installed</span>
                                    </Show>
                                  </Match>
                                  <Match when={current().listLoading}>
                                    <span class={styles.checkingInline}>
                                      <Spinner size="xs" />
                                      Loading…
                                    </span>
                                  </Match>
                                  <Match when={current().listError}>
                                    <span class={styles.inlineError}>
                                      <span>Check failed</span>
                                      <button
                                        type="button"
                                        class="outline"
                                        onClick={() => void loadWorkerProviderCount(workerId, sessionSignal)}
                                      >
                                        Retry
                                      </button>
                                    </span>
                                  </Match>
                                  <Match when={current().installedCount !== undefined}>
                                    <span>{`${pluralize(current().installedCount ?? 0, 'agent')} found`}</span>
                                    <span class="badge compact" data-variant="secondary">Not checked</span>
                                  </Match>
                                </Switch>
                              </div>
                            </td>
                          </tr>
                          <Show when={selected()}>
                            <tr role="row" id={`agents-worker-detail-${workerId}`}>
                              <td role="cell" class={styles.tableCell} colSpan={2}>
                                <Show
                                  when={current().online}
                                  fallback={(
                                    <div class={styles.detailPanel}>
                                      <p class={styles.helpText}>Bring this Worker online to check its agents.</p>
                                    </div>
                                  )}
                                >
                                  <AgentDiagnosticPanel
                                    workerId={workerId}
                                    workerName={name()}
                                    workerVersion={version()}
                                    workerOs={os()}
                                    environment={current().environment}
                                    diagnostics={current().diagnostics}
                                    checking={current().checking}
                                    onCheckWorker={() => void checkWorker(workerId, true)}
                                    onCheckAgent={provider => void checkSingleAgent(workerId, provider)}
                                  />
                                </Show>
                              </td>
                            </tr>
                          </Show>
                        </>
                      )}
                    </Show>
                  )
                }}
              </For>
            </tbody>
          </table>
        </div>
      </Show>
    </div>
  )
}

export function AgentsControl() {
  const { workerTrustScope } = useAuth()
  const activeScope = () => {
    const scope = workerTrustScope()
    return scope && scope.userId && !scope.signal.aborted
      ? scope
      : undefined
  }
  return (
    <Show when={activeScope()} keyed>
      {scope => <AgentsSession scopeSignal={scope.signal} />}
    </Show>
  )
}
