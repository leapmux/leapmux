import type { MessageInitShape } from '@bufbuild/protobuf'
import type { CapabilityKey, DestinationIdentity } from './repair'
import type { SetupMachine } from '~/api/devtools'
import type {
  DevtoolsStatus,
  SetDevtoolsRequestSchema,
  SetDevtoolsResponse,
  SetupCapabilityStatus,
  SetupNote,
  SetupSkillDiff,
} from '~/generated/proto/leapmux/v1/setup_pb'
import Check from 'lucide-solid/icons/check'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Laptop from 'lucide-solid/icons/laptop'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import Server from 'lucide-solid/icons/server'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import { batch, createEffect, createMemo, createSignal, createUniqueId, For, Match, onCleanup, onMount, Show, Switch, untrack } from 'solid-js'
import { devtoolsClient, inspectMachine, inspectMachines } from '~/api/devtools'
import { Alert } from '~/components/common/Alert'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { StatusDot } from '~/components/common/StatusDot'
import { clearDevtoolsTarget, devtoolsTarget } from '~/components/shell/UserMenuState'
import { statusConnected, statusDisconnected } from '~/components/workers/workerSection.css'
import { useAuth } from '~/context/AuthContext'
import { SetupCapabilityState } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatErrorMessage, isAbortError } from '~/lib/errors'
import { mapWithConcurrency } from '~/lib/mapWithConcurrency'
import { pluralize } from '~/lib/plural'
import { devtoolsAttention } from '~/stores/devtoolsAttention'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { CommandSnippet } from './CommandSnippet'
import * as styles from './Devtools.css'
import { MachineDetailPanel, RepairButton } from './MachineDetailPanel'
import { assembleMachines, capabilityLabels, formatMachineOS, issueCount, repairPlan, sameDestination, selectionKey, verifiedMachine, VERIFY_MACHINE } from './repair'

type VerifiedResult = SetDevtoolsResponse & { status: DevtoolsStatus }

interface RepairInitiator {
  button: HTMLButtonElement
  routes: string[]
}

interface RouteLifetime {
  workerId: string | undefined
  destination: DestinationIdentity | undefined
  writeVersion: number
}

function machinePresentation(machine: SetupMachine): SetupMachine {
  const info = machine.workerId
    ? workerInfoStore.workerInfo(machine.workerId)
    : undefined
  const hostname = machine.status?.hostname
  const identity = [machine.status?.account, hostname].filter(Boolean).join('@')
  const name = machine.route === 'desktop'
    ? machine.label
    : info?.name.trim() || machine.workerName
  const label = [
    name === hostname
      ? undefined
      : name,
    identity,
  ].filter(Boolean).join(' · ') || machine.label
  return { ...machine, label, os: machine.status?.os || info?.os || machine.os }
}

function ResultView(props: { result: VerifiedResult }) {
  const [open, setOpen] = createSignal(false)
  const detailsId = createUniqueId()
  const result = () => props.result
  return (
    <div class={styles.detailSection}>
      <For each={result().restoreFailures}>
        {failure => (
          <Alert variant="error">
            {failure.instruction}
            <Show when={failure.sourcePath}><CommandSnippet command={failure.sourcePath} copyLabel="Copy backup path" /></Show>
            <CommandSnippet command={failure.destinationPath} copyLabel="Copy path" />
          </Alert>
        )}
      </For>
      <Show when={result().changes.length}>
        <div>
          <button type="button" class="outline" aria-expanded={open()} aria-controls={detailsId} onClick={() => setOpen(!open())}>
            {`Changes (${result().changes.length})`}
          </button>
        </div>
        <Show when={open()}>
          <div id={detailsId} class={styles.detailSection}>
            <Show when={result().terminalConfigured}>Open a new terminal to use lmx.</Show>
            <For each={result().changes}>
              {change => (
                <div class={styles.detailSection}>
                  <strong>{change.summary}</strong>
                  <For each={change.paths}>{path => <CommandSnippet command={path} copyLabel="Copy path" />}</For>
                  <Show when={change.backupPath}><CommandSnippet command={change.backupPath} copyLabel="Copy backup path" /></Show>
                </div>
              )}
            </For>
          </div>
        </Show>
      </Show>
    </div>
  )
}

function scopedKey(route: string, suffix: string): string {
  return `${route}:${suffix}`
}

function capabilityStatusOf(machine: SetupMachine, cap: CapabilityKey): SetupCapabilityStatus | undefined {
  return cap === 'terminal'
    ? machine.status?.terminal
    : machine.status?.agents
}

function isToggleable(machine: SetupMachine, cap: CapabilityKey): boolean {
  const state = machine.status?.[cap]?.state
  return verifiedMachine(machine) && (state === SetupCapabilityState.ON || state === SetupCapabilityState.OFF)
}

function isCapabilityOn(machine: SetupMachine, cap: CapabilityKey): boolean {
  return capabilityStatusOf(machine, cap)?.state === SetupCapabilityState.ON
}

function findMachineByRouteOrAlias(list: readonly SetupMachine[], route: string): SetupMachine | undefined {
  return list.find(m => m.route === route)
    ?? list.find(m => m.status?.workerId === route || m.aliasWorkerIds?.includes(route))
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

function DevtoolsSession(props: { scopeSignal: AbortSignal }) {
  const [machines, setMachines] = createSignal<SetupMachine[]>([])
  const [loading, setLoading] = createSignal(true)
  const [listingError, setListingError] = createSignal<string | undefined>(undefined)
  const [selectedRoute, setSelectedRoute] = createSignal<string | null>(null)
  const [savingCells, setSavingCells] = createSignal<Record<string, boolean>>({})
  const [resolvingNotes, setResolvingNotes] = createSignal<Record<string, boolean>>({})
  const [outcomes, setOutcomes] = createSignal<Record<string, VerifiedResult>>({})
  const buttons = new Map<string, HTMLButtonElement>()
  let refreshButton: HTMLButtonElement | undefined
  const lifetimes = new Map<string, RouteLifetime>()

  let mounted = true
  let refreshController: AbortController | null = null
  const activeControllers = new Set<AbortController>()
  // Fleet and row checks share a sequence. A Set advances its route's version when it settles.
  let observationVersion = 0
  const routeVersions = new Map<string, number>()
  const routeQueues = new Map<string, Promise<void>>()

  const scopeSignal = untrack(() => props.scopeSignal)

  function abortAllInFlight() {
    refreshController?.abort()
    refreshController = null
    for (const c of activeControllers)
      c.abort()
    activeControllers.clear()
  }

  const onScopeAbort = () => {
    abortAllInFlight()
    setOutcomes({})
    setListingError(undefined)
    setMachines([])
  }
  scopeSignal.addEventListener('abort', onScopeAbort, { once: true })

  onCleanup(() => {
    mounted = false
    scopeSignal.removeEventListener('abort', onScopeAbort)
    abortAllInFlight()
  })

  function replaceMachineRows(candidates: SetupMachine[], initiator?: RepairInitiator) {
    const previousRows = new Map(machines().map(row => [row.route, row]))
    const next = assembleMachines(candidates, previousRows.get('desktop'))
    const clearResults: string[] = []
    const results = outcomes()
    for (const row of next) {
      const { route, workerId, status } = row
      const previous = previousRows.get(route)
      previousRows.delete(route)
      const lifetime = lifetimes.get(route)
      const destination = status && { destinationId: status.destinationId, workerId: status.workerId }
      const changedDestination = destination && lifetime?.destination && !sameDestination(destination, lifetime.destination)
      if (!lifetime || lifetime.workerId !== workerId || changedDestination) {
        lifetimes.set(route, { workerId, destination, writeVersion: 0 })
        if (results[route])
          clearResults.push(route)
      }
      else {
        lifetime.destination ??= destination
        // A failed check invalidates queued writes. An active Set can still verify this destination.
        if (previous?.status && !status)
          lifetime.writeVersion++
      }
    }
    for (const route of previousRows.keys()) {
      lifetimes.delete(route)
      if (results[route])
        clearResults.push(route)
    }
    const focused = initiator && document.activeElement === initiator.button
    batch(() => {
      if (clearResults.length) {
        setOutcomes((previous) => {
          const results = { ...previous }
          for (const route of clearResults)
            delete results[route]
          return results
        })
      }
      setMachines(next)
      const selected = selectedRoute()
      if (selected)
        setSelectedRoute(findMachineByRouteOrAlias(next, selected)?.route ?? null)
    })
    if (focused && !initiator.button.isConnected) {
      const target = initiator.routes
        .map(route => findMachineByRouteOrAlias(next, route))
        .find(row => row !== undefined)
      const fallback = target
        ? buttons.get(target.route)
        : refreshButton
      fallback?.focus()
    }
    return next
  }

  function replaceMachineRow(row: SetupMachine, initiator?: RepairInitiator) {
    return replaceMachineRows(untrack(() => machines().map(m => m.route === row.route
      ? { ...row, localWorkerAliasIds: m.localWorkerAliasIds }
      : m)), initiator)
  }

  function mergeDiscoveredMachines(incoming: SetupMachine[], version: number, complete = false) {
    const previous = new Map(machines().map(m => [m.route, m]))
    const next: SetupMachine[] = []
    for (const row of incoming) {
      const existing = previous.get(row.route)
      previous.delete(row.route)
      const stale = (routeVersions.get(row.route) ?? 0) > version
      if (stale && !existing)
        continue
      if (existing && (stale || (row.loading && existing.status)
        || (routeQueues.has(row.route) && row.online && row.status && existing.status && sameDestination(existing.status, row.status)))) {
        next.push(row.localWorkerAliasIds
          ? { ...existing, localWorkerAliasIds: row.localWorkerAliasIds }
          : existing)
      }
      else {
        if (!row.loading)
          routeVersions.set(row.route, version)
        next.push(row)
      }
    }
    if (!complete)
      next.push(...previous.values())
    devtoolsAttention(scopeSignal).replace(replaceMachineRows(next), complete)
  }

  async function refreshMachine(row: SetupMachine) {
    if (scopeSignal.aborted || row.loading || (row.status && routeQueues.has(row.route)))
      return
    const { controller, cleanup } = createLinkedController([scopeSignal])
    activeControllers.add(controller)
    const version = ++observationVersion
    routeVersions.set(row.route, version)
    const lifetime = lifetimes.get(row.route)
    setMachines(prev => prev.map(m => m.route === row.route
      ? { ...m, loading: true }
      : m))
    try {
      const next = await inspectMachine(row, controller.signal)
      if (controller.signal.aborted || lifetime !== lifetimes.get(row.route) || routeVersions.get(row.route) !== version)
        return
      devtoolsAttention(scopeSignal).replace(replaceMachineRow(next), false)
    }
    catch (err) {
      if (!controller.signal.aborted && lifetime === lifetimes.get(row.route) && routeVersions.get(row.route) === version) {
        replaceMachineRow({
          ...row,
          loading: false,
          status: undefined,
          error: formatErrorMessage(err),
        })
      }
    }
    finally {
      activeControllers.delete(controller)
      cleanup()
    }
  }

  async function refresh() {
    if (scopeSignal.aborted)
      return
    refreshController?.abort()
    const { controller, cleanup } = createLinkedController([scopeSignal])
    refreshController = controller
    setLoading(true)
    setListingError(undefined)
    const version = ++observationVersion

    try {
      const result = await inspectMachines(controller.signal, (partial) => {
        if (controller.signal.aborted)
          return
        untrack(() => mergeDiscoveredMachines(partial.machines, version))
        setListingError(partial.listingError)
      })
      if (controller.signal.aborted)
        return
      mergeDiscoveredMachines(result.machines, version, !result.listingError)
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
    const target = devtoolsTarget()
    if (!target)
      return
    const matched = findMachineByRouteOrAlias(machines(), target)
    if (matched) {
      setSelectedRoute(matched.route)
      clearDevtoolsTarget()
    }
    else if (!loading()) {
      clearDevtoolsTarget()
    }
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
    caps: CapabilityKey[],
    ids: string[],
    buildRequest: (current: SetupMachine) => MessageInitShape<typeof SetDevtoolsRequestSchema> | null,
    initiator?: RepairInitiator,
  ) {
    const { route, workerId } = machine
    const inspected = machine.status
    const lifetime = lifetimes.get(route)
    if (!lifetime || !inspected?.destinationId || scopeSignal.aborted || caps.some(cap => isCellSaving(route, cap)) || ids.some(id => resolvingNotes()[scopedKey(route, id)]))
      return
    const mark = (busy: boolean) => {
      setSavingCells(prev => ({
        ...prev,
        ...Object.fromEntries(caps.map(cap => [
          scopedKey(route, cap),
          busy,
        ])),
      }))
      setResolvingNotes(prev => ({
        ...prev,
        ...Object.fromEntries(ids.map(id => [
          scopedKey(route, id),
          busy,
        ])),
      }))
    }
    const writeVersion = lifetime.writeVersion
    const currentRow = () => lifetime === lifetimes.get(route)
      ? untrack(() => machines().find(m => m.route === route))
      : undefined
    mark(true)
    try {
      await enqueueRouteMutation(route, () => untrack(async () => {
        const current = currentRow()
        if (!current?.status || !verifiedMachine(current) || !sameDestination(current.status, inspected) || writeVersion !== lifetime.writeVersion)
          return
        const req = buildRequest(current)
        if (!req)
          return
        const { controller, cleanup } = createLinkedController([scopeSignal])
        activeControllers.add(controller)
        try {
          const result = await devtoolsClient(workerId).set(req, { signal: controller.signal })
          const latest = currentRow()
          if (controller.signal.aborted || !latest)
            return
          const status = result.status
          if (!status || !sameDestination(status, inspected))
            throw new Error(VERIFY_MACHINE)
          routeVersions.set(route, ++observationVersion)
          const next = replaceMachineRow({
            ...latest,
            status,
            loading: false,
            error: undefined,
          }, initiator)
          devtoolsAttention(scopeSignal).replace(next, false)
          setOutcomes(prev => ({
            ...prev,
            [route]: { ...result, status },
          }))
        }
        catch (err) {
          const latest = currentRow()
          if (!controller.signal.aborted && latest) {
            routeVersions.set(route, ++observationVersion)
            const error = formatErrorMessage(err)
            replaceMachineRow({
              ...latest,
              status: undefined,
              loading: false,
              error: error === VERIFY_MACHINE
                ? error
                : `${machinePresentation(latest).label}: ${error}. Refresh to check again.`,
            }, initiator)
          }
        }
        finally {
          cleanup()
          activeControllers.delete(controller)
        }
      }))
    }
    finally {
      mark(false)
    }
  }

  function toggleCapability(machine: SetupMachine, cap: CapabilityKey, desired: boolean) {
    const expectedDestinationId = machine.status!.destinationId
    return runMachineMutation(machine, [cap], [], current => isToggleable(current, cap) && isCapabilityOn(current, cap) !== desired
      ? { [cap]: desired, expectedDestinationId }
      : null)
  }

  function turnOnForAll(cap: CapabilityKey) {
    const targets = machines().filter(m => isToggleable(m, cap) && !isCapabilityOn(m, cap))
    return mapWithConcurrency(targets, 4, m => untrack(() => toggleCapability(m, cap, true)))
  }

  function resolveNotes(machine: SetupMachine, notes: SetupNote[], initiator: RepairInitiator) {
    const ids = notes.map(n => n.id)
    return runMachineMutation(machine, [], ids, (current) => {
      const eligible = new Set(repairPlan(current).notes.map(n => n.id))
      return ids.every(id => eligible.has(id))
        ? { resolveNoteIds: ids }
        : null
    }, initiator)
  }

  async function loadDiff(machine: SetupMachine, note: SetupNote, signal: AbortSignal): Promise<SetupSkillDiff[]> {
    if (!note.canDiff || !note.skillName || !note.skillTarget)
      throw new Error('Refresh to check again.')
    const { controller, cleanup } = createLinkedController([scopeSignal, signal])
    activeControllers.add(controller)
    try {
      const resp = await devtoolsClient(machine.workerId).diffSkills(
        {
          skillNames: [note.skillName],
          targets: [note.skillTarget],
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
    const capLabel = capabilityLabels[cap]
    const status = () => capabilityStatusOf(getMachine(), cap)
    const on = () => status()?.state === SetupCapabilityState.ON
    const plan = () => repairPlan(getMachine(), cap)
    const saving = () => isCellSaving(getMachine().route, cap) || plan().notes.some(n => resolvingNotes()[scopedKey(getMachine().route, n.id)])
    const count = () => issueCount(status())
    const section = () => `setup-${getMachine().route}-${cap}`
    function reveal() {
      setSelectedRoute(getMachine().route)
      queueMicrotask(() => {
        const heading = document.getElementById(section())
        heading?.focus()
        heading?.scrollIntoView?.({ block: 'nearest' })
      })
    }
    return (
      <div class={styles.switchCell}>
        <span class={styles.mobileLabel}>{capLabel}</span>
        <Show when={isToggleable(getMachine(), cap)} fallback={<span class={styles.mutedState}>Unavailable</span>}>
          <input
            type="checkbox"
            role="switch"
            aria-label={`${getMachine().label} ${capLabel}`}
            checked={on()}
            disabled={saving()}
            onChange={(e) => {
              const desired = e.currentTarget.checked
              e.currentTarget.checked = on()
              void toggleCapability(getMachine(), cap, desired)
            }}
          />
          <Show when={saving()}><Spinner size="xs" /></Show>
          <Show when={count() > 0}>
            <button
              type="button"
              class={styles.noteBadge}
              onClick={reveal}
              aria-controls={section()}
              aria-expanded={selectedRoute() === getMachine().route}
              aria-label={`${pluralize(count(), 'issue')} for ${getMachine().label} ${capLabel}`}
            >
              <Icon icon={TriangleExclamationPoint} size="xs" aria-hidden="true" />
              {pluralize(count(), 'issue')}
            </button>
          </Show>
          <Show when={on() && !count() && !saving()}>
            <span class={styles.okBadge} role="img" aria-label={`${capLabel} configured`}><Icon icon={Check} size="sm" aria-hidden="true" /></span>
          </Show>
          <RepairButton
            notes={plan().notes}
            machine={getMachine()}
            disabled={saving()}
            onResolve={(notes, button) => void resolveNotes(getMachine(), notes, {
              button,
              routes: [getMachine().route],
            })}
          />
        </Show>
      </div>
    )
  }

  const fleet = createMemo(() => machines().map(machine => ({
    machine,
    ...repairPlan(machine),
  })).filter(item => item.notes.length))
  const fleetBusy = () => fleet().some(({ machine, notes }) => notes.some(n => resolvingNotes()[scopedKey(machine.route, n.id)])
    || isCellSaving(machine.route, 'terminal') || isCellSaving(machine.route, 'agents'))
  function fixAll(event: MouseEvent & { currentTarget: HTMLButtonElement }) {
    if (fleetBusy())
      return
    const selection = fleet()
    const initiator = {
      button: event.currentTarget,
      routes: selection.map(({ machine }) => machine.route),
    }
    void mapWithConcurrency(selection, 4, ({ machine, notes }) => untrack(() => resolveNotes(machine, notes, initiator)))
  }

  return (
    <div class={styles.panel} data-testid="devtools">
      <div class={styles.header}>
        <button ref={refreshButton} type="button" class="outline" disabled={loading()} aria-busy={loading()} onClick={() => void refresh()}>
          <Show when={loading()} fallback={<Icon icon={RefreshCw} size="xs" aria-hidden="true" />}><Spinner size="xs" /></Show>
          {' '}
          {listingError()
            ? 'Retry'
            : 'Refresh'}
        </button>
      </div>
      <Show when={listingError()}>{err => <Alert variant="warning" label="Could not list all Workers:">{err()}</Alert>}</Show>
      <Show when={machines().length || loading()}>
        <div class={styles.tableWrap}>
          <table class={styles.fleetTable} aria-busy={loading()} role="table">
            <colgroup>
              <col />
              <col class={styles.capabilityCol} />
              <col class={styles.capabilityCol} />
            </colgroup>
            <thead role="rowgroup">
              <tr role="row">
                <th scope="col" class={styles.tableHeadCell}>Machine</th>
                <th scope="col" class={styles.tableHeadCell}>
                  Terminal
                  <span class={styles.tableHeadSub}>leapmux, lmx, and tab completion</span>
                </th>
                <th scope="col" class={styles.tableHeadCell}>
                  Coding agents
                  <span class={styles.tableHeadSub}>Bundled skills for external agents</span>
                </th>
              </tr>
            </thead>
            <tbody role="rowgroup">
              <Show when={loading() && !machines().length}><tr><td class={styles.tableCell} colSpan={3}>Checking machines…</td></tr></Show>
              <For each={machineRoutes()}>
                {(route) => {
                  const machine = createMemo(() => machines().find(m => m.route === route))
                  const presentation = createMemo(() => {
                    const row = machine()
                    return row && machinePresentation(row)
                  })
                  const retry = () => {
                    const row = machine()
                    if (row)
                      void refreshMachine(row)
                  }
                  const selected = () => selectedRoute() === route
                  const outcome = () => outcomes()[route]
                  const close = () => {
                    setSelectedRoute(null)
                    buttons.get(route)?.focus()
                  }
                  onCleanup(() => buttons.delete(route))
                  return (
                    <Show when={presentation()}>
                      {m => (
                        <>
                          <tr
                            role="row"
                            class={styles.tableRow}
                            classList={{
                              [styles.tableRowSelected]: selected(),
                            }}
                            data-testid={`devtools-row-${route}`}
                          >
                            <td role="cell" class={styles.tableCell}>
                              <button
                                ref={el => buttons.set(route, el)}
                                type="button"
                                class={styles.machineButton}
                                aria-expanded={selected()}
                                aria-controls={`setup-${route}`}
                                onClick={() => setSelectedRoute(selected()
                                  ? null
                                  : route)}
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
                                  class={m().online
                                    ? statusConnected
                                    : statusDisconnected}
                                />
                                <Show when={!m().online}><span aria-hidden="true">Offline</span></Show>
                                {formatMachineOS(m().os)}
                              </div>
                              <div aria-live="polite" class={styles.resultMessages}>
                                <Show when={m().error}>
                                  {error => <div class={styles.resultError}>{error()}</div>}
                                </Show>
                                <Show when={outcome()?.applyError}>
                                  {error => <div class={styles.resultError}>{error()}</div>}
                                </Show>
                                <For each={outcome()?.warnings}>{warning => <div class={styles.resultWarning}>{warning}</div>}</For>
                              </div>
                            </td>
                            <Switch fallback={(
                              <>
                                <td role="cell" class={styles.tableCell}>{renderCapabilityCell(m, 'terminal')}</td>
                                <td role="cell" class={styles.tableCell}>{renderCapabilityCell(m, 'agents')}</td>
                              </>
                            )}
                            >
                              <Match when={!m().online}><td colSpan={2} /></Match>
                              <Match when={m().loading}>
                                <td colSpan={2} class={styles.tableCell}>
                                  <Spinner size="xs" />
                                  {' '}
                                  Checking…
                                </td>
                              </Match>
                              <Match when={m().error}>
                                <td colSpan={2} class={styles.tableCell}>
                                  Check failed
                                  {' '}
                                  <button type="button" class="outline" onClick={retry}>Retry</button>
                                </td>
                              </Match>
                            </Switch>
                          </tr>
                          <Show when={outcome()?.restoreFailures.length || outcome()?.changes.length}>
                            <Show when={outcome()} keyed>
                              {value => (
                                <tr><td class={styles.tableCell} colSpan={3}><ResultView result={value} /></td></tr>
                              )}
                            </Show>
                          </Show>
                          <Show when={selected()}>
                            <tr>
                              <td class={styles.tableCell} colSpan={3}>
                                <MachineDetailPanel
                                  machine={m()}
                                  onRefresh={retry}
                                  isNoteResolving={id => Boolean(resolvingNotes()[scopedKey(route, id)])}
                                  onResolveNotes={(notes, button) => void resolveNotes(m(), notes, {
                                    button,
                                    routes: [route],
                                  })}
                                  onLoadDiff={(note, signal) => loadDiff(m(), note, signal)}
                                  onClose={close}
                                />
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
            <Show when={fleet().length || showTurnOnAllTerminal() || showTurnOnAllAgents()}>
              <tfoot>
                <tr class={styles.footerRow}>
                  <td class={styles.tableCell}>
                    <Show keyed when={fleet().length && JSON.stringify(fleet().map(item => selectionKey(item.machine, item.notes)))}>
                      {_key => (
                        <Show when={fleet().some(item => item.replacements.length)} fallback={<button type="button" aria-disabled={fleetBusy()} onClick={fixAll}>Fix all</button>}>
                          <ConfirmButton confirmLabel="Confirm fix (saves backups)" aria-disabled={fleetBusy()} onClick={fixAll}>Fix all</ConfirmButton>
                        </Show>
                      )}
                    </Show>
                  </td>
                  <td class={styles.tableCell}>
                    <Show when={showTurnOnAllTerminal()}>
                      <button type="button" class="outline" onClick={() => void turnOnForAll('terminal')}>Turn on Terminal for all</button>
                    </Show>
                  </td>
                  <td class={styles.tableCell}>
                    <Show when={showTurnOnAllAgents()}>
                      <button type="button" class="outline" onClick={() => void turnOnForAll('agents')}>Turn on Coding agents for all</button>
                    </Show>
                  </td>
                </tr>
              </tfoot>
            </Show>
          </table>
        </div>
      </Show>
      <Show when={!loading() && !listingError() && !machines().some(m => m.online)}>
        <div class={styles.emptyCard} data-testid="devtools-empty">
          <p class={styles.subtitle}>No Workers are connected. To set up developer tools directly on a machine where LeapMux is installed, run:</p>
          <CommandSnippet command="leapmux setup" />
        </div>
      </Show>
    </div>
  )
}

export function DevtoolsControl() {
  const auth = useAuth()
  const activeScope = () => {
    const scope = auth.workerTrustScope()
    return scope && scope.userId && !scope.signal.aborted
      ? scope
      : undefined
  }
  return (
    <Show keyed when={activeScope()}>
      {scope => <DevtoolsSession scopeSignal={scope.signal} />}
    </Show>
  )
}
