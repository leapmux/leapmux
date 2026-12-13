import type { Accessor, Component } from 'solid-js'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { LoadingMenuOption } from '~/components/common/LoadingMenu'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Monitor from 'lucide-solid/icons/monitor'
import { createMemo, createSignal, createUniqueId, For, onCleanup, Show } from 'solid-js'
import { Portal } from 'solid-js/web'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { LabeledField } from '~/components/common/LabeledField'
import { LoadingMenu } from '~/components/common/LoadingMenu'
import { RefreshButton } from '~/components/common/RefreshButton'
import { Spinner } from '~/components/common/Spinner'
import { Tooltip } from '~/components/common/Tooltip'
import { createSshConnectController } from '~/components/workers/createSshConnectController'
import { SshHostDialog } from '~/components/workers/SshHostDialog'
import {
  formatSshProgress,
  isSshInProgress,
  sshHostDisplayName,
} from '~/components/workers/sshHostFormat'
import { SshConnectKeyDialog } from '~/components/workers/SshHostKeyDialog'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { formatErrorMessage } from '~/lib/errors'
import { createIdentityCache } from '~/lib/identityCache'
import {
  buildSshHostByWorkerId,
  deriveCurrentSshGatewayWorkers,
  hasMultipleSshGateways,
  managedSshHostKey,
  resolveGatewayName,
} from '~/lib/sshGateways'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import * as contextCss from './LauncherContextBar.css'

const SSH_CONNECT_NEW = '__ssh_connect_new__'
export const SSH_CONNECT_PREFIX = '__ssh_connect__:'

export function encodeManagedSshHostMenuValue(gatewayWorkerId: string, hostId: string): string {
  return `${SSH_CONNECT_PREFIX}${managedSshHostKey(gatewayWorkerId, hostId)}`
}

export function decodeManagedSshHostMenuValue(value: string): { gatewayWorkerId: string, hostId: string } | null {
  if (!value.startsWith(SSH_CONNECT_PREFIX))
    return null
  const rest = value.slice(SSH_CONNECT_PREFIX.length)
  const sep = rest.indexOf(':')
  if (sep <= 0 || sep === rest.length - 1)
    return null
  try {
    return {
      gatewayWorkerId: decodeURIComponent(rest.slice(0, sep)),
      hostId: decodeURIComponent(rest.slice(sep + 1)),
    }
  }
  catch {
    return null
  }
}

/**
 * Narrow slice of `WorkerDialogContext` that `WorkerSelector` actually
 * reads. Defined here so adding a field to the parent state doesn't
 * silently reach into this component, and so unit tests can pass a
 * stub matching just this shape. Worker metadata is read from the
 * module-scope {@link workerInfoStore} singleton rather than threaded
 * via this slice — see workerInfo.store.ts for the rationale.
 *
 * All SSH-specific fields are optional with safe defaults so minimal
 * unit-test stubs stay compatible without modification.
 */
export interface WorkerSelectorState {
  workerId: Accessor<string>
  setWorkerId: (id: string) => void
  workers: Accessor<Worker[]>
  /** All known Hub Workers (online and offline) for SSH warm-reconnect detection. */
  allWorkers?: Accessor<Worker[]>
  workersLoaded?: Accessor<boolean>
  workersRefreshing: Accessor<boolean>
  refreshWorkers: () => Promise<void> | void
  prefetchOnlineWorkerInfos: () => void
  sshHosts?: Accessor<ManagedSshHost[]>
  sshGatewayWorkers?: Accessor<SshGatewayWorker[]>
  sshAvailable?: Accessor<boolean>
  onSshWorkerConnected?: (workerId: string) => Promise<void> | void
}

interface WorkerSelectorProps {
  state: WorkerSelectorState
  variant?: 'field' | 'chip'
  onClose?: () => void
}

export const WorkerSelector: Component<WorkerSelectorProps> = (props) => {
  const registry = useWorkerRegistry()
  const sshErrorId = createUniqueId()
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  const [showSshDialog, setShowSshDialog] = createSignal(false)
  const [sshError, setSshError] = createSignal<string | null>(null)
  const workersLoaded = () => (props.state.workersLoaded
    ? props.state.workersLoaded()
    : true)

  const sshHosts = () => (props.state.sshHosts
    ? props.state.sshHosts()
    : sshHostsStore.hosts())

  const gatewayWorkers = createMemo<SshGatewayWorker[]>(() => {
    if (props.state.sshGatewayWorkers)
      return props.state.sshGatewayWorkers()
    return deriveCurrentSshGatewayWorkers(props.state.workers())
  })

  const sshAvailable = () => (props.state.sshAvailable
    ? props.state.sshAvailable()
    : gatewayWorkers().length > 0)

  const showGatewayLabel = createMemo(() =>
    hasMultipleSshGateways(gatewayWorkers().map(gw => gw.id), sshHosts()),
  )

  const sshHostByWorkerId = createMemo(() => buildSshHostByWorkerId(sshHosts()))

  const knownHubWorkers = () => props.state.allWorkers?.() ?? props.state.workers()

  function findManagedSshHost(gatewayWorkerId: string, hostId: string): ManagedSshHost | undefined {
    const match = sshHosts().find(
      e => e.gatewayWorkerId === gatewayWorkerId && e.host.id === hostId,
    )
    if (match)
      return match
    const host = sshHostsStore.hostById(gatewayWorkerId, hostId)
    return host
      ? { gatewayWorkerId, host }
      : undefined
  }

  async function selectConnectedWorker(workerId: string): Promise<void> {
    if (disposed || !workerId)
      return
    try {
      if (props.state.onSshWorkerConnected) {
        await props.state.onSshWorkerConnected(workerId)
        return
      }
      await props.state.refreshWorkers()
      if (!disposed)
        props.state.setWorkerId(workerId)
    }
    catch (err) {
      if (!disposed)
        setSshError(formatErrorMessage(err, 'Failed to select connected SSH Worker.'))
    }
  }

  const sshConnect = createSshConnectController({
    resolveHost: (gatewayWorkerId, hostId) => findManagedSshHost(gatewayWorkerId, hostId)?.host,
    workers: knownHubWorkers,
    onConnected: (_entry, workerId) => {
      setSshError(null)
      return selectConnectedWorker(workerId)
    },
    onConnectError: (_entry, message) => {
      setSshError(message)
    },
    onRequestError: (err) => {
      setSshError(formatErrorMessage(err, 'Failed to connect SSH host.'))
    },
  })

  // Stabilize option object identity across `workerInfoStore` and `SshHostsChanged`
  // progress ticks so `LoadingMenu`'s `<For>` does not tear down unchanged rows
  // or drop focus/hover while the menu is open.
  const optionIdentity = createIdentityCache<LoadingMenuOption>({
    keyOf: o => o.value,
    equals: (cached, fresh) =>
      cached.label === fresh.label
      && cached.group === fresh.group
      && cached.pinned === fresh.pinned
      && Boolean(cached.detail) === Boolean(fresh.detail),
  })

  // Warm the per-worker metadata when the menu OPENS.
  //
  // The `<select>` this replaced prefetched on `focus` and `pointerDown`;
  // `onOpen` is the menu's equivalent, and it is deliberately not keyed on the
  // worker list arriving. The prefetch fans out one E2EE handshake per online
  // worker, so firing it whenever the list changes would turn a lazy warm-up
  // into a storm on every refresh.
  //
  // The TRIGGER's own label does not depend on this: `createWorkerDialogContext`
  // fetches the selected worker's info from its own effect, so only the other
  // rows wait for the fan-out.
  // MEMOIZED, for the reason `BranchSelect` states. `workerInfo` reads the
  // whole-map signal, so ONE worker's metadata arriving notifies every reader --
  // and `onOpen` fans out a prefetch per online worker, so replies land
  // continuously while the menu is open. A plain `.map` hands `<For>` a fresh
  // array of fresh objects each time, and `<For>` reconciles by reference, so
  // every row was torn down and rebuilt on each reply: the row under the pointer
  // moved, and a focused row lost focus with the node it sat on.
  const options = createMemo((): LoadingMenuOption[] => {
    const online = props.state.workers()
    const onlineIds = new Set(online.map(w => w.id))
    const byWorker = sshHostByWorkerId()

    const list: LoadingMenuOption[] = online.map((b) => {
      const info = workerInfoStore.workerInfo(b.id)
      const sshEntry = byWorker.get(b.id)
      const sshHost = sshEntry?.host
      let label: string
      if (info) {
        const displayName = sshHost?.config?.displayName || info.name
        const details = [info.version, info.os, info.arch].filter(Boolean).join(', ')
        label = details
          ? `${displayName} (${details})`
          : displayName
      }
      else {
        label = sshHost?.config?.displayName || sshHost?.config?.target || b.id
      }
      return {
        value: b.id,
        label,
        ...(sshHost
          ? {
              detail: {
                text: () => 'SSH',
              },
            }
          : {}),
      }
    })

    const savedOffline = sshHosts().filter(entry => !entry.host.workerId || !onlineIds.has(entry.host.workerId))
    const disambiguateGateway = showGatewayLabel()
    for (const entry of savedOffline) {
      const { gatewayWorkerId } = entry
      const hostId = entry.host.id
      const baseLabel = sshHostDisplayName(entry.host)
      const hostLabel = disambiguateGateway
        ? `${baseLabel} \u00B7 via ${resolveGatewayName(gatewayWorkerId, workerInfoStore.workerInfo)}`
        : baseLabel
      const isBusy = () => {
        const starting = sshConnect.startingHost()
        const connecting = sshConnect.connectingHost()
        if (
          (starting?.gatewayWorkerId === gatewayWorkerId && starting.hostId === hostId)
          || (connecting?.gatewayWorkerId === gatewayWorkerId && connecting.hostId === hostId)
        ) {
          return true
        }
        const live = findManagedSshHost(gatewayWorkerId, hostId)
        return live !== undefined && isSshInProgress(live.host)
      }
      list.push({
        value: encodeManagedSshHostMenuValue(gatewayWorkerId, hostId),
        label: hostLabel,
        group: 'SAVED SSH HOSTS',
        detail: {
          text: () => (isBusy()
            ? 'Connecting...'
            : 'Connect'),
        },
      })
    }

    if (sshAvailable()) {
      list.push({
        value: SSH_CONNECT_NEW,
        label: '+ Connect SSH host...',
        group: 'SSH',
        pinned: true,
      })
    }

    return optionIdentity.stabilize(list)
  }, [], {
    equals: (prev, next) => prev.length === next.length && prev.every((opt, i) => opt === next[i]),
  })

  const connectingEntry = createMemo(() => {
    const target = sshConnect.connectingHost() ?? sshConnect.startingHost()
    if (!target)
      return undefined
    return findManagedSshHost(target.gatewayWorkerId, target.hostId)
  })

  function handleChange(value: string) {
    if (value === SSH_CONNECT_NEW) {
      setShowSshDialog(true)
      return
    }
    const decoded = decodeManagedSshHostMenuValue(value)
    if (decoded) {
      const entry = findManagedSshHost(decoded.gatewayWorkerId, decoded.hostId)
      if (entry) {
        setSshError(null)
        void sshConnect.connect(entry)
      }
      return
    }
    props.state.setWorkerId(value)
  }

  let chipMenuEl: HTMLElement | undefined

  const chipLabel = createMemo(() => {
    if (!workersLoaded())
      return 'Loading workers…'
    const id = props.state.workerId()
    if (!id) {
      return props.state.workers().length === 0
        ? 'No workers online'
        : 'Select a worker'
    }
    const info = workerInfoStore.workerInfo(id)
    const sshHost = sshHostByWorkerId().get(id)?.host
    return sshHost?.config?.displayName || info?.name || sshHost?.config?.target || id
  })

  const groupedChipOptions = createMemo(() => {
    const groups: { name: string | undefined, items: LoadingMenuOption[] }[] = []
    for (const opt of options()) {
      const last = groups[groups.length - 1]
      if (last && last.name === opt.group) {
        last.items.push(opt)
      }
      else {
        groups.push({
          name: opt.group,
          items: [opt],
        })
      }
    }
    return groups
  })

  return (
    <>
      <Show
        when={props.variant === 'chip'}
        fallback={(
          <LabeledField
            label="Worker"
            actions={<RefreshButton onClick={props.state.refreshWorkers} disabled={props.state.workersRefreshing()} title="Refresh workers" />}
            error={sshError()}
            errorId={sshErrorId}
          >
            <LoadingMenu
              ariaLabel="Worker"
              value={props.state.workerId()}
              onChange={handleChange}
              {...(!workersLoaded()
                ? { loadingLabel: 'Loading workers...' }
                : {})}
              emptyLabel="No workers online"
              placeholder="Select a worker"
              options={options()}
              onOpen={() => props.state.prefetchOnlineWorkerInfos()}
              data-testid="worker-select-menu"
            />
            <Show when={connectingEntry()}>
              {entry => (
                <div data-testid="worker-selector-ssh-connecting">
                  <Spinner size="xs" />
                  {' '}
                  {sshConnect.waitingHubOnline()
                    ? 'Waiting for remote Worker to come online...'
                    : formatSshProgress(entry().host, `Connecting to ${sshHostDisplayName(entry().host)}...`)}
                </div>
              )}
            </Show>
          </LabeledField>
        )}
      >
        <div class={contextCss.chipSection}>
          <div class={contextCss.chipItem}>
            <DropdownMenu
              as="div"
              class={contextCss.chipMenu}
              data-testid="worker-select-menu"
              popoverRef={(el) => { chipMenuEl = el }}
              onToggle={(open) => {
                if (open)
                  props.state.prefetchOnlineWorkerInfos()
                else
                  props.onClose?.()
              }}
              trigger={triggerProps => (
                <Tooltip text={`Worker: ${chipLabel()}`}>
                  <button
                    type="button"
                    class={contextCss.chip}
                    aria-label="Worker"
                    aria-expanded={triggerProps['aria-expanded']}
                    aria-invalid={sshError()
                      ? 'true'
                      : undefined}
                    aria-describedby={sshError()
                      ? sshErrorId
                      : undefined}
                    data-testid="worker-select-menu-trigger"
                    data-value={props.state.workerId()}
                    data-error={sshError()
                      ? 'true'
                      : undefined}
                    ref={triggerProps.ref}
                    onPointerDown={triggerProps.onPointerDown}
                    onClick={triggerProps.onClick}
                  >
                    <Icon icon={Monitor} size="xs" class={contextCss.chipIcon} />
                    <span class={contextCss.chipLabel}>{chipLabel()}</span>
                    <Icon icon={ChevronDown} size="xs" class={contextCss.chipChevron} />
                  </button>
                </Tooltip>
              )}
            >
              <div class={contextCss.chipMenuHeader}>
                <span>Worker</span>
                <RefreshButton
                  onClick={props.state.refreshWorkers}
                  disabled={props.state.workersRefreshing()}
                  title="Refresh workers"
                />
              </div>
              <div role="menu" aria-label="Worker" class={contextCss.chipMenuList}>
                <Show
                  when={options().length > 0}
                  fallback={(
                    <div class={contextCss.chipMenuEmpty}>
                      {workersLoaded()
                        ? 'No workers online'
                        : 'Loading workers…'}
                    </div>
                  )}
                >
                  <For each={groupedChipOptions()}>
                    {group => (
                      <>
                        <Show when={group.name}>
                          {name => <div class={contextCss.chipMenuGroup}>{name()}</div>}
                        </Show>
                        <For each={group.items}>
                          {opt => (
                            <DropdownMenuCheckableItem
                              kind="radio"
                              label={opt.label}
                              checked={opt.value === props.state.workerId()}
                              data-testid={`loading-menu-option-${opt.value}`}
                              {...(opt.detail
                                ? {
                                    detail: () => opt.detail!.render
                                      ? opt.detail!.render()
                                      : opt.detail!.text(),
                                  }
                                : {})}
                              onSelect={() => {
                                handleChange(opt.value)
                                chipMenuEl?.hidePopover()
                              }}
                            />
                          )}
                        </For>
                      </>
                    )}
                  </For>
                </Show>
              </div>
            </DropdownMenu>
          </div>
          <Show when={connectingEntry()}>
            {entry => (
              <div class={contextCss.inlineStatusChip} data-testid="worker-selector-ssh-connecting">
                <Spinner size="xs" />
                <span>
                  {sshConnect.waitingHubOnline()
                    ? 'Waiting for remote Worker to come online...'
                    : formatSshProgress(entry().host, `Connecting to ${sshHostDisplayName(entry().host)}...`)}
                </span>
              </div>
            )}
          </Show>
          <Show when={sshError()}>
            {message => (
              <p id={sshErrorId} role="alert" class={contextCss.attachedBanner}>
                {message()}
              </p>
            )}
          </Show>
        </div>
      </Show>

      {/* Portal both dialogs outside the surrounding form so
          submitting SshHostDialog never bubbles into or nests inside the outer form. */}
      <Show when={showSshDialog()}>
        <Portal>
          <SshHostDialog
            gatewayWorkers={gatewayWorkers()}
            workers={knownHubWorkers()}
            workersLoaded={workersLoaded()}
            onRefreshWorkers={props.state.refreshWorkers}
            {...(registry
              ? {
                  onRegisterWorker: () => {
                    setShowSshDialog(false)
                    registry.openRegisterWorker({ returnToSsh: true })
                  },
                }
              : {})}
            onConnected={(_entry, workerId) => {
              setSshError(null)
              void selectConnectedWorker(workerId).catch((err: unknown) => {
                if (!disposed)
                  setSshError(formatErrorMessage(err, 'Failed to select connected SSH Worker.'))
              })
            }}
            onClose={() => setShowSshDialog(false)}
          />
        </Portal>
      </Show>

      <SshConnectKeyDialog
        controller={sshConnect}
        gatewayNameOf={id => props.state.sshGatewayWorkers?.().find(gw => gw.id === id)?.name}
        portal
      />
    </>
  )
}
