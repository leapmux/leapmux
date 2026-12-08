import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Setter } from 'solid-js'
import type { SetupMachine } from '~/api/developerTools'
import type {
  SetDeveloperToolsRequestSchema,
  SetupCapabilityStatus,
  SetupNote,
  SetupSkillDiff,
} from '~/generated/proto/leapmux/v1/setup_pb'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Laptop from 'lucide-solid/icons/laptop'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import Server from 'lucide-solid/icons/server'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import { createEffect, createMemo, createSignal, For, Match, onCleanup, onMount, Show, Switch, untrack } from 'solid-js'
import { developerToolsClient, inspectMachines } from '~/api/developerTools'
import { Alert } from '~/components/common/Alert'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { StatusDot } from '~/components/common/StatusDot'
import { clearDeveloperToolsTarget, developerToolsTarget } from '~/components/shell/UserMenuState'
import { useAuth } from '~/context/AuthContext'
import { SetupCapabilityState } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage, isAbortError } from '~/lib/errors'
import { pluralize } from '~/lib/plural'
import { CommandSnippet } from './CommandSnippet'
import * as styles from './DeveloperTools.css'
import { MachineDetailPanel } from './MachineDetailPanel'

type CapabilityKey = 'terminal' | 'agents'

function scopedKey(route: string, suffix: string): string {
  return `${route}:${suffix}`
}

function capabilityStatusOf(machine: SetupMachine, cap: CapabilityKey): SetupCapabilityStatus | undefined {
  return cap === 'terminal'
    ? machine.status?.terminal
    : machine.status?.agents
}

function isToggleable(machine: SetupMachine, cap: CapabilityKey): boolean {
  if (!machine.online || machine.loading || machine.error)
    return false
  const st = capabilityStatusOf(machine, cap)
  if (!st)
    return false
  return st.state !== SetupCapabilityState.UNAVAILABLE
}

function isCapabilityOn(machine: SetupMachine, cap: CapabilityKey): boolean {
  return capabilityStatusOf(machine, cap)?.state === SetupCapabilityState.ON
}

function findMachineByRouteOrAlias(list: readonly SetupMachine[], route: string): SetupMachine | undefined {
  return list.find(m =>
    m.route === route
    || m.status?.workerId === route
    || (m.aliasWorkerIds?.includes(route) ?? false),
  )
}

function createLinkedController(parentSignals: readonly (AbortSignal | undefined)[]): {
  controller: AbortController
  cleanup: () => void
} {
  const controller = new AbortController()
  const cleanups: (() => void)[] = []
  for (const sig of parentSignals) {
    if (!sig)
      continue
    if (sig.aborted) {
      controller.abort()
      break
    }
    const onAbort = () => controller.abort()
    sig.addEventListener('abort', onAbort, { once: true })
    cleanups.push(() => sig.removeEventListener('abort', onAbort))
  }
  return {
    controller,
    cleanup: () => {
      for (const fn of cleanups)
        fn()
    },
  }
}

function DeveloperToolsSession(props: { scopeSignal: AbortSignal }) {
  const [machines, setMachines] = createSignal<SetupMachine[]>([])
  const [loading, setLoading] = createSignal(true)
  const [listingError, setListingError] = createSignal<string | undefined>(undefined)
  const [selectedRoute, setSelectedRoute] = createSignal<string | null>(null)
  const [savingCells, setSavingCells] = createSignal<Record<string, boolean>>({})
  const [resolvingNotes, setResolvingNotes] = createSignal<Record<string, boolean>>({})
  const [actionError, setActionError] = createSignal<string | undefined>(undefined)
  const [actionWarnings, setActionWarnings] = createSignal<string[]>([])

  let mounted = true
  let refreshController: AbortController | null = null
  const activeControllers = new Set<AbortController>()
  // Monotonic per-machine committed mutation version so stale refresh replies
  // never overwrite a newer mutation on the same machine.
  const committedVersion = new Map<string, number>()
  const routeQueues = new Map<string, Promise<void>>()

  function versionOf(route: string): number {
    return committedVersion.get(route) ?? 0
  }

  const scopeSignal = untrack(() => props.scopeSignal)

  function abortAllInFlight() {
    refreshController?.abort()
    refreshController = null
    for (const c of activeControllers)
      c.abort()
    activeControllers.clear()
  }

  const onScopeAbort = () => abortAllInFlight()
  scopeSignal.addEventListener('abort', onScopeAbort, { once: true })

  onCleanup(() => {
    mounted = false
    scopeSignal.removeEventListener('abort', onScopeAbort)
    abortAllInFlight()
  })

  function mergeDiscoveredMachines(incoming: SetupMachine[], capturedVersions: Map<string, number>) {
    setMachines((prev) => {
      const prevByRoute = new Map(prev.map(m => [m.route, m]))
      return incoming.map((m) => {
        const captured = capturedVersions.get(m.route) ?? 0
        if (versionOf(m.route) > captured || routeQueues.has(m.route)) {
          const existing = prevByRoute.get(m.route)
          if (existing)
            return existing
        }
        return m
      })
    })
  }

  async function refresh() {
    if (scopeSignal.aborted)
      return
    refreshController?.abort()
    const { controller, cleanup } = createLinkedController([scopeSignal])
    refreshController = controller
    setLoading(true)
    setListingError(undefined)
    const capturedVersions = new Map<string, number>()
    for (const m of machines())
      capturedVersions.set(m.route, versionOf(m.route))

    try {
      const result = await inspectMachines(controller.signal, (partial) => {
        if (controller.signal.aborted)
          return
        mergeDiscoveredMachines(partial.machines, capturedVersions)
        setListingError(partial.listingError)
      })
      if (controller.signal.aborted)
        return
      mergeDiscoveredMachines(result.machines, capturedVersions)
      setListingError(result.listingError)
    }
    catch (err) {
      if (!controller.signal.aborted && !isAbortError(err))
        setListingError(formatErrorMessage(err))
    }
    finally {
      cleanup()
      if (refreshController === controller) {
        refreshController = null
        setLoading(false)
      }
    }
  }

  onMount(() => {
    void refresh()
  })

  // Deep-link target matching: match against route, status.workerId, and aliasWorkerIds.
  // Clear target only once matched OR once inspectMachines finishes loading.
  createEffect(() => {
    const target = developerToolsTarget()
    if (!target)
      return
    const matched = findMachineByRouteOrAlias(machines(), target)
    if (matched) {
      setSelectedRoute(matched.route)
      clearDeveloperToolsTarget()
    }
    else if (!loading()) {
      clearDeveloperToolsTarget()
    }
  })

  // If a selected remote Worker later deduplicates into the Desktop row via
  // aliasWorkerIds, keep the detail panel attached to the canonical route.
  createEffect(() => {
    const current = selectedRoute()
    if (!current)
      return
    const matched = findMachineByRouteOrAlias(machines(), current)
    if (matched && matched.route !== current)
      setSelectedRoute(matched.route)
  })

  function isCellSaving(route: string, cap: CapabilityKey): boolean {
    return Boolean(savingCells()[scopedKey(route, cap)])
  }

  function enqueueRouteMutation(route: string, task: () => Promise<void>): Promise<void> {
    const previous = routeQueues.get(route) ?? Promise.resolve()
    const run = previous.then(async () => {
      if (!mounted || scopeSignal.aborted)
        return
      await task()
    })
    const settled = run.then(() => undefined, () => undefined)
    routeQueues.set(route, settled)
    void settled.then(() => {
      if (routeQueues.get(route) === settled)
        routeQueues.delete(route)
    })
    return run
  }

  async function runMachineMutation(
    machine: SetupMachine,
    busyKey: string,
    isBusy: boolean,
    setBusyMap: Setter<Record<string, boolean>>,
    buildRequest: (current: SetupMachine) => MessageInitShape<typeof SetDeveloperToolsRequestSchema> | null,
  ) {
    if (isBusy || scopeSignal.aborted)
      return
    setActionError(undefined)
    setActionWarnings([])
    setBusyMap(prev => ({ ...prev, [busyKey]: true }))

    try {
      await enqueueRouteMutation(machine.route, async () => {
        const current = untrack(machines).find(m => m.route === machine.route) ?? machine
        const req = buildRequest(current)
        if (!req) {
          setBusyMap(prev => ({ ...prev, [busyKey]: false }))
          return
        }
        const { controller, cleanup } = createLinkedController([scopeSignal])
        activeControllers.add(controller)
        try {
          const resp = await developerToolsClient(current.workerId).set(req, { signal: controller.signal })
          if (controller.signal.aborted)
            return
          if (resp.warnings.length > 0)
            setActionWarnings(resp.warnings.map(w => `${current.label}: ${w}`))
          if (resp.status) {
            committedVersion.set(current.route, versionOf(current.route) + 1)
            setMachines(prev => prev.map(m =>
              m.route === current.route
                ? {
                    ...m,
                    status: resp.status,
                    os: resp.status?.os || m.os,
                    error: undefined,
                    loading: false,
                  }
                : m,
            ))
          }
        }
        catch (err) {
          if (!controller.signal.aborted && !isAbortError(err))
            setActionError(`${current.label}: ${formatErrorMessage(err)}`)
        }
        finally {
          cleanup()
          activeControllers.delete(controller)
          setBusyMap(prev => ({ ...prev, [busyKey]: false }))
        }
      })
    }
    catch {
      setBusyMap(prev => ({ ...prev, [busyKey]: false }))
    }
  }

  async function toggleCapability(machine: SetupMachine, cap: CapabilityKey, desiredValue?: boolean) {
    const key = scopedKey(machine.route, cap)
    await runMachineMutation(
      machine,
      key,
      Boolean(savingCells()[key]),
      setSavingCells,
      (current) => {
        if (desiredValue !== undefined && isCapabilityOn(current, cap) === desiredValue)
          return null
        const nextValue = desiredValue ?? !isCapabilityOn(current, cap)
        return cap === 'terminal'
          ? { terminal: nextValue }
          : { agents: nextValue }
      },
    )
  }

  async function turnOnForAll(cap: CapabilityKey) {
    const targets = machines().filter(m => isToggleable(m, cap) && !isCapabilityOn(m, cap))
    await Promise.all(targets.map(m => toggleCapability(m, cap, true)))
  }

  async function resolveNote(machine: SetupMachine, noteId: string) {
    const key = scopedKey(machine.route, noteId)
    await runMachineMutation(
      machine,
      key,
      Boolean(resolvingNotes()[key]),
      setResolvingNotes,
      () => ({
        resolveNoteIds: [noteId],
      }),
    )
  }

  async function loadDiff(machine: SetupMachine, note: SetupNote, signal: AbortSignal): Promise<SetupSkillDiff[]> {
    const { controller, cleanup } = createLinkedController([scopeSignal, signal])
    activeControllers.add(controller)
    try {
      const resp = await developerToolsClient(machine.workerId).diffSkills(
        {
          skillNames: note.skillName
            ? [note.skillName]
            : [],
          targets: note.skillTarget
            ? [note.skillTarget]
            : [],
          includeMissing: false,
        },
        { signal: controller.signal },
      )
      return resp.results
    }
    finally {
      cleanup()
      activeControllers.delete(controller)
    }
  }

  function canTurnOnAll(cap: CapabilityKey): boolean {
    const toggleable = machines().filter(m => isToggleable(m, cap))
    return toggleable.length >= 2 && toggleable.some(m => !isCapabilityOn(m, cap))
  }

  const showTurnOnAllTerminal = createMemo(() => canTurnOnAll('terminal'))
  const showTurnOnAllAgents = createMemo(() => canTurnOnAll('agents'))

  const machineRoutes = createMemo(
    () => machines().map(m => m.route),
    [] as string[],
    {
      equals: (a, b) => a.length === b.length && a.every((v, i) => v === b[i]),
    },
  )

  function renderCapabilityCell(getMachine: () => SetupMachine, cap: CapabilityKey) {
    const capLabel = cap === 'terminal'
      ? 'Terminal'
      : 'Coding agents'
    const status = () => capabilityStatusOf(getMachine(), cap)
    const on = () => status()?.state === SetupCapabilityState.ON
    const saving = () => isCellSaving(getMachine().route, cap)
    const noteCount = () => status()?.notes.length ?? 0

    return (
      <Switch fallback={(
        <div class={styles.switchCell}>
          <input
            type="checkbox"
            role="switch"
            aria-label={`${getMachine().label} ${capLabel}`}
            checked={on()}
            disabled={saving()}
            onChange={(e) => {
              const input = e.currentTarget
              const desired = input.checked
              // Keep the checkbox controlled by server state until the RPC commits.
              input.checked = on()
              void toggleCapability(getMachine(), cap, desired)
            }}
          />
          <Show when={saving()}>
            <Spinner size="xs" />
          </Show>
          <Show when={!saving() && noteCount() > 0}>
            <span class={styles.noteBadge}>
              <Icon icon={TriangleExclamationPoint} size="xs" aria-hidden="true" />
              {pluralize(noteCount(), 'note')}
            </span>
          </Show>
          <Show when={!saving() && noteCount() === 0 && on()}>
            <span class={styles.okBadge} aria-label={`${capLabel} configured`}>✓</span>
          </Show>
        </div>
      )}
      >
        <Match when={!getMachine().online}>
          <span class={styles.mutedState}>Offline</span>
        </Match>
        <Match when={getMachine().loading}>
          <Spinner size="xs" />
        </Match>
        <Match when={Boolean(getMachine().error)}>
          <span class={styles.mutedState}>Unavailable</span>
        </Match>
        <Match when={!status() || status()?.state === SetupCapabilityState.UNAVAILABLE}>
          <span class={styles.mutedState}>Unavailable</span>
        </Match>
      </Switch>
    )
  }

  return (
    <div class={styles.panel} data-testid="developer-tools">
      <div class={styles.header}>
        <div class={styles.headerText}>
          <p class={styles.subtitle}>Already available inside LeapMux tabs. Turn on to use them elsewhere.</p>
        </div>
        <button
          type="button"
          class="outline"
          disabled={loading()}
          onClick={() => void refresh()}
        >
          <Icon icon={RefreshCw} size="xs" aria-hidden="true" />
          {' '}
          Refresh
        </button>
      </div>

      <Show when={listingError()}>
        {err => <Alert variant="warning" label="Could not list all Workers:">{err()}</Alert>}
      </Show>

      <Show when={actionError()}>
        {err => <Alert variant="error">{err()}</Alert>}
      </Show>

      <For each={actionWarnings()}>
        {warning => <Alert variant="warning">{warning}</Alert>}
      </For>

      <Show
        when={machines().length > 0 || loading()}
        fallback={(
          <div class={styles.emptyCard} data-testid="developer-tools-empty">
            <p class={styles.subtitle}>
              No Workers are connected yet. Run this command on any machine where LeapMux is installed:
            </p>
            <CommandSnippet command="leapmux setup" />
          </div>
        )}
      >
        <div class={styles.tableWrap}>
          <table class={styles.fleetTable}>
            <colgroup>
              <col />
              <col class={styles.capabilityCol} />
              <col class={styles.capabilityCol} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col" class={styles.tableHeadCell}>Machine</th>
                <th scope="col" class={styles.tableHeadCell}>
                  Terminal
                  <span class={styles.tableHeadSub}>leapmux, lmx, and tab completion</span>
                </th>
                <th scope="col" class={styles.tableHeadCell}>
                  Coding agents
                  <span class={styles.tableHeadSub}>Bundled skills for Claude, Codex, Cursor…</span>
                </th>
              </tr>
            </thead>
            <tbody>
              <For each={machineRoutes()}>
                {(route) => {
                  const machine = createMemo(() => machines().find(m => m.route === route))
                  const selected = () => selectedRoute() === route
                  return (
                    <Show when={machine()}>
                      {m => (
                        <tr
                          class={selected()
                            ? `${styles.tableRow} ${styles.tableRowSelected}`
                            : styles.tableRow}
                          data-testid={`developer-tools-row-${route}`}
                        >
                          <td class={styles.tableCell}>
                            <button
                              type="button"
                              class={styles.machineButton}
                              aria-expanded={selected()}
                              onClick={() => setSelectedRoute(prev => (prev === route
                                ? null
                                : route))}
                            >
                              <Icon
                                icon={selected()
                                  ? ChevronDown
                                  : ChevronRight}
                                size="xs"
                                class={styles.machineIcon}
                                aria-hidden="true"
                              />
                              <Icon
                                icon={route === 'desktop'
                                  ? Laptop
                                  : Server}
                                size="xs"
                                class={styles.machineIcon}
                                aria-hidden="true"
                              />
                              <span class={styles.machineLabel}>{m().label}</span>
                            </button>
                            <div class={styles.machineMeta}>
                              <StatusDot
                                status={m().online
                                  ? 'connected'
                                  : 'disconnected'}
                                label={m().online
                                  ? 'Online'
                                  : 'Offline'}
                              />
                              <span>
                                {m().online
                                  ? (m().os || 'Online')
                                  : 'Offline'}
                              </span>
                            </div>
                          </td>
                          <td class={styles.tableCell}>
                            {renderCapabilityCell(m, 'terminal')}
                          </td>
                          <td class={styles.tableCell}>
                            {renderCapabilityCell(m, 'agents')}
                          </td>
                        </tr>
                      )}
                    </Show>
                  )
                }}
              </For>
            </tbody>
            <Show when={showTurnOnAllTerminal() || showTurnOnAllAgents()}>
              <tfoot>
                <tr class={styles.footerRow}>
                  <td class={styles.tableCell}>
                    <span class={styles.mutedState}>Fleet actions</span>
                  </td>
                  <td class={styles.tableCell}>
                    <Show when={showTurnOnAllTerminal()}>
                      <button
                        type="button"
                        class="outline"
                        onClick={() => void turnOnForAll('terminal')}
                      >
                        Turn on for all
                      </button>
                    </Show>
                  </td>
                  <td class={styles.tableCell}>
                    <Show when={showTurnOnAllAgents()}>
                      <button
                        type="button"
                        class="outline"
                        onClick={() => void turnOnForAll('agents')}
                      >
                        Turn on for all
                      </button>
                    </Show>
                  </td>
                </tr>
              </tfoot>
            </Show>
          </table>
        </div>
      </Show>

      <Show keyed when={selectedRoute()}>
        {(route) => {
          const panelMachine = createMemo(() => findMachineByRouteOrAlias(machines(), route))
          return (
            <Show when={panelMachine()}>
              {machine => (
                <MachineDetailPanel
                  machine={machine()}
                  isNoteResolving={noteId => Boolean(resolvingNotes()[scopedKey(machine().route, noteId)])}
                  onResolveNote={noteId => void resolveNote(machine(), noteId)}
                  onLoadDiff={(note, signal) => loadDiff(machine(), note, signal)}
                  onClose={() => setSelectedRoute(null)}
                />
              )}
            </Show>
          )
        }}
      </Show>
    </div>
  )
}

export function DeveloperToolsControl() {
  const auth = useAuth()
  const activeScope = () => {
    const scope = auth.workerTrustScope()
    return scope && scope.userId && !scope.signal.aborted
      ? scope
      : undefined
  }
  return (
    <Show keyed when={activeScope()}>
      {scope => <DeveloperToolsSession scopeSignal={scope.signal} />}
    </Show>
  )
}
