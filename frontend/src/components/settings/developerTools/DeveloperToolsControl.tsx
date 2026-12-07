import type { SetupMachine } from '~/api/developerTools'
import type { SetupCapabilityStatus, SetupNote, SetupSkillDiff } from '~/generated/proto/leapmux/v1/setup_pb'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Laptop from 'lucide-solid/icons/laptop'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import Server from 'lucide-solid/icons/server'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import { createEffect, createMemo, createSignal, For, Match, onCleanup, onMount, Show, Switch } from 'solid-js'
import { developerToolsClient, inspectMachines } from '~/api/developerTools'
import { Alert } from '~/components/common/Alert'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { StatusDot } from '~/components/common/StatusDot'
import { clearDeveloperToolsTarget, developerToolsTarget } from '~/components/shell/UserMenuState'
import { useAuth } from '~/context/AuthContext'
import { SetupCapabilityState } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage } from '~/lib/errors'
import { CommandSnippet } from './CommandSnippet'
import * as styles from './DeveloperTools.css'
import { MachineDetailPanel } from './MachineDetailPanel'

type CapabilityKey = 'terminal' | 'agents'

function isAbortError(err: unknown): boolean {
  return err instanceof DOMException && err.name === 'AbortError'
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

function DeveloperToolsSession() {
  const [machines, setMachines] = createSignal<SetupMachine[]>([])
  const [loading, setLoading] = createSignal(true)
  const [listingError, setListingError] = createSignal<string | undefined>(undefined)
  const [selectedRoute, setSelectedRoute] = createSignal<string | null>(null)
  const [savingCells, setSavingCells] = createSignal<Record<string, boolean>>({})
  const [resolvingNote, setResolvingNote] = createSignal<{ route: string, noteId: string } | null>(null)
  const [actionError, setActionError] = createSignal<string | undefined>(undefined)

  let refreshController: AbortController | null = null
  const mutationControllers = new Set<AbortController>()
  // Monotonic per-machine sequence counters so stale inspect/mutation replies
  // never overwrite a newer mutation on the same machine.
  const seqByRoute = new Map<string, number>()

  function nextSeq(route: string): number {
    const next = (seqByRoute.get(route) ?? 0) + 1
    seqByRoute.set(route, next)
    return next
  }

  function currentSeq(route: string): number {
    return seqByRoute.get(route) ?? 0
  }

  onCleanup(() => {
    refreshController?.abort()
    for (const c of mutationControllers)
      c.abort()
    mutationControllers.clear()
  })

  function mergeDiscoveredMachines(incoming: SetupMachine[], capturedSeqs: Map<string, number>) {
    setMachines((prev) => {
      const prevByRoute = new Map(prev.map(m => [m.route, m]))
      return incoming.map((m) => {
        const captured = capturedSeqs.get(m.route) ?? 0
        if (currentSeq(m.route) > captured) {
          const existing = prevByRoute.get(m.route)
          if (existing)
            return existing
        }
        return m
      })
    })
  }

  async function refresh() {
    refreshController?.abort()
    const controller = new AbortController()
    refreshController = controller
    setLoading(true)
    setListingError(undefined)
    const capturedSeqs = new Map<string, number>()
    for (const m of machines())
      capturedSeqs.set(m.route, currentSeq(m.route))

    try {
      const result = await inspectMachines(controller.signal, (partial) => {
        if (controller.signal.aborted)
          return
        mergeDiscoveredMachines(partial.machines, capturedSeqs)
        setListingError(partial.listingError)
      })
      if (controller.signal.aborted)
        return
      mergeDiscoveredMachines(result.machines, capturedSeqs)
      setListingError(result.listingError)
    }
    catch (err) {
      if (!controller.signal.aborted && !isAbortError(err))
        setListingError(formatErrorMessage(err))
    }
    finally {
      if (refreshController === controller)
        setLoading(false)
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
    const list = machines()
    const matched = list.find(m =>
      m.route === target
      || m.status?.workerId === target
      || (m.aliasWorkerIds?.includes(target) ?? false),
    )
    if (matched) {
      setSelectedRoute(matched.route)
      clearDeveloperToolsTarget()
    }
    else if (!loading()) {
      clearDeveloperToolsTarget()
    }
  })

  function cellKey(route: string, cap: CapabilityKey): string {
    return `${route}:${cap}`
  }

  function isCellSaving(route: string, cap: CapabilityKey): boolean {
    return Boolean(savingCells()[cellKey(route, cap)])
  }

  async function toggleCapability(machine: SetupMachine, cap: CapabilityKey) {
    const key = cellKey(machine.route, cap)
    if (savingCells()[key])
      return
    const nextValue = !isCapabilityOn(machine, cap)
    const seq = nextSeq(machine.route)
    const controller = new AbortController()
    mutationControllers.add(controller)
    setActionError(undefined)
    setSavingCells(prev => ({ ...prev, [key]: true }))

    try {
      const req = cap === 'terminal'
        ? { terminal: nextValue }
        : { agents: nextValue }
      const resp = await developerToolsClient(machine.workerId).set(req, { signal: controller.signal })
      if (controller.signal.aborted || currentSeq(machine.route) !== seq)
        return
      if (resp.status) {
        setMachines(prev => prev.map(m =>
          m.route === machine.route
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
      if (!controller.signal.aborted && !isAbortError(err) && currentSeq(machine.route) === seq)
        setActionError(`${machine.label}: ${formatErrorMessage(err)}`)
    }
    finally {
      mutationControllers.delete(controller)
      setSavingCells(prev => ({ ...prev, [key]: false }))
    }
  }

  async function turnOnForAll(cap: CapabilityKey) {
    const targets = machines().filter(m => isToggleable(m, cap) && !isCapabilityOn(m, cap))
    await Promise.all(targets.map(m => toggleCapability(m, cap)))
  }

  async function resolveNote(machine: SetupMachine, noteId: string) {
    const seq = nextSeq(machine.route)
    const controller = new AbortController()
    mutationControllers.add(controller)
    setActionError(undefined)
    setResolvingNote({ route: machine.route, noteId })
    try {
      const resp = await developerToolsClient(machine.workerId).set(
        {
          resolveNoteIds: [noteId],
        },
        { signal: controller.signal },
      )
      if (controller.signal.aborted || currentSeq(machine.route) !== seq)
        return
      if (resp.status) {
        setMachines(prev => prev.map(m =>
          m.route === machine.route
            ? { ...m, status: resp.status, error: undefined }
            : m,
        ))
      }
    }
    catch (err) {
      if (!controller.signal.aborted && !isAbortError(err) && currentSeq(machine.route) === seq)
        setActionError(`${machine.label}: ${formatErrorMessage(err)}`)
    }
    finally {
      mutationControllers.delete(controller)
      setResolvingNote(prev => (prev?.route === machine.route && prev.noteId === noteId
        ? null
        : prev))
    }
  }

  async function loadDiff(machine: SetupMachine, note: SetupNote): Promise<SetupSkillDiff[]> {
    const resp = await developerToolsClient(machine.workerId).diffSkills({
      skillNames: note.skillName
        ? [note.skillName]
        : [],
      targets: note.skillTarget
        ? [note.skillTarget]
        : [],
      includeMissing: false,
    })
    return resp.results
  }

  const showTurnOnAllTerminal = createMemo(() => {
    const toggleable = machines().filter(m => isToggleable(m, 'terminal'))
    return toggleable.length >= 2 && toggleable.some(m => !isCapabilityOn(m, 'terminal'))
  })

  const showTurnOnAllAgents = createMemo(() => {
    const toggleable = machines().filter(m => isToggleable(m, 'agents'))
    return toggleable.length >= 2 && toggleable.some(m => !isCapabilityOn(m, 'agents'))
  })

  const machineRoutes = createMemo(
    () => machines().map(m => m.route),
    [] as string[],
    {
      equals: (a, b) => a.length === b.length && a.every((v, i) => v === b[i]),
    },
  )

  const selectedMachine = createMemo(() => {
    const route = selectedRoute()
    if (!route)
      return null
    return machines().find(m => m.route === route) ?? null
  })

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
          <button
            type="button"
            role="switch"
            aria-checked={on()}
            aria-label={`${getMachine().label} ${capLabel}`}
            class={styles.switchButton}
            disabled={saving()}
            onClick={() => void toggleCapability(getMachine(), cap)}
          >
            <span class={styles.switchThumb} />
          </button>
          <Show when={saving()}>
            <Spinner size="xs" />
          </Show>
          <Show when={!saving() && noteCount() > 0}>
            <span class={styles.noteBadge}>
              <Icon icon={TriangleExclamationPoint} size="xs" aria-hidden="true" />
              {noteCount()}
              {' '}
              {noteCount() === 1
                ? 'note'
                : 'notes'}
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
          <h2 class={styles.title}>Developer tools</h2>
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
            <thead>
              <tr>
                <th scope="col" class={styles.tableHeadCell}>Machine</th>
                <th scope="col" class={styles.tableHeadCell}>Terminal</th>
                <th scope="col" class={styles.tableHeadCell}>Coding agents</th>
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
                                aria-hidden="true"
                              />
                              <Icon
                                icon={route === 'desktop'
                                  ? Laptop
                                  : Server}
                                size="xs"
                                aria-hidden="true"
                              />
                              <span>{m().label}</span>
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

      <Show when={selectedMachine()}>
        {machine => (
          <MachineDetailPanel
            machine={machine()}
            resolvingNoteId={resolvingNote()?.route === machine().route
              ? (resolvingNote()?.noteId ?? null)
              : null}
            onResolveNote={noteId => void resolveNote(machine(), noteId)}
            onLoadDiff={note => loadDiff(machine(), note)}
          />
        )}
      </Show>
    </div>
  )
}

export function DeveloperToolsControl() {
  const auth = useAuth()
  return (
    <Show keyed when={auth.workerTrustScope()}>
      <DeveloperToolsSession />
    </Show>
  )
}
