import type { NotificationToastContent } from '~/components/common/Toast'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { UserCrdtState } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import type { NotificationDestination } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { CheckoutPinsStore } from '~/stores/checkoutPins.store'
import type { QuakeTerminalStore } from '~/stores/quakeTerminal.store'
import type { SshHostsStore } from '~/stores/sshHosts.store'
import type { Tab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabStatusStore } from '~/stores/tabStatus.store'
import type { TabTunnelStore } from '~/stores/tabTunnel.store'
import type { TabView } from '~/stores/tabView'
import { createEffect, createMemo, onCleanup, untrack } from 'solid-js'
import { invalidateArtifactHistory } from '~/components/artifacts/artifactHistory'
import { dismissNotificationToast } from '~/components/common/Toast'
import { QuakePanelAction } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { storageAccountUserId } from '~/lib/browserStorage'
import { hlcIsZero } from '~/lib/crdt'
import { sameKeys } from '~/lib/sameKeys'
import { deliverTabCloseOutcome, pendingTabCloseWorkers } from '~/lib/tabCloseOutcomes'
import { tabPayloadTypeForView } from '~/lib/tabPayload'
import { showUserNotification } from '~/lib/userNotification'
import { openWorkerPrivateEventStream } from '~/lib/workerPrivateEvents'
import { createWorkerRetryWaits } from '~/lib/workerRetryWaits'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { tabPayloadMetadata } from '~/stores/tabMetadata.store'
import { workerInfoStore } from '~/stores/workerInfo.store'

/**
 * Open one `WatchWorkerPrivateEvents` subscription per WORKER that hosts a tab
 * -- across EVERY workspace, not just the one on screen.
 *
 * The worker emits a bootstrap reply (one TabPayloadRegistered per
 * `worker_tab_payloads` row the caller owns) before going live; subsequent
 * TabPayload* and TabRenamed events populate the local caches.
 *
 * ONE STREAM PER WORKER, not per (workspace, worker) pair. The worker stores
 * no workspace id, so there is nothing to key a narrower subscription on --
 * and the pair shape was the bug, not just redundancy: the pair set was
 * derived from tabs that already exist, so a workspace with no tabs yet had no
 * stream, and the first tab opened in it (by the `leapmux control` CLI, or by
 * another session) delivered no events until something else forced a re-open.
 *
 * ACCOUNT-WIDE ON PURPOSE. This used to gate on the active workspace, which
 * put it out of step with everything it feeds: the projection spans the
 * account, `tabMetadata` is one flat map, and the sidebar renders every
 * workspace's tabs. Live TabRenamed events keep AGENT and TERMINAL titles
 * current between full Worker reads. Scoping the stream to the active workspace
 * left offscreen titles stale until another full read. Payload bootstrap also
 * supplies FILE paths and IMAGE titles across the account.
 *
 * The fan-out is subscriptions, not sockets: `openWorkerPrivateEventStream`
 * multiplexes over the one E2EE channel per worker (`getOrOpenChannel`).
 *
 * The effect's reactive deps are gated through `workerSnapshot` so a rename or
 * position bump on an unrelated tab doesn't tear down and reopen every stream.
 * Worker membership controls stream changes within an account. An account
 * generation change closes and replaces every stream.
 *
 * The stream also carries what the Control CLI asks of every open window: a
 * notification (`leapmux control notify`), a reveal (`tab reveal`), and the
 * status of a tab (`tab status`). It carries the tunnel sessions that the
 * processes of the Worker's tabs hold open too. The statuses and the tunnel
 * sessions are the two parts with state: a stream's close drops both for its
 * Worker, and a new stream drops them again before its bootstrap replays what
 * is still set.
 */
export interface UseWorkerPrivateStreamsOpts {
  pins?: Pick<CheckoutPinsStore, 'workerIds' | 'disconnectWorker' | 'reconnectWorker'>
  acceptsEarlyMetadata: (tabId: string, type: TabType, workerId: string) => boolean
  state: () => UserCrdtState | null
  view: TabView
  metadata: TabMetadataStore
  quakeStore: QuakeTerminalStore
  tabStatuses: TabStatusStore
  tabTunnels: TabTunnelStore
  /** Online Workers with `sshHostsEnabled === true` whose SSH hosts this client watches. */
  sshGatewayWorkerIds?: () => ReadonlySet<string>
  /** Multi-gateway SSH hosts store updated from `SshHostsChanged` events. */
  sshHosts?: Pick<SshHostsStore, 'setGatewayHosts' | 'removeGateway'>
  /**
   * Show one tab: switch to its workspace, and activate its tile and the tab,
   * as a click on the tab in the sidebar does.
   */
  revealTab: (tab: Tab) => void
  revealWorkspace: (workspaceId: string) => void
}

/**
 * The placed tab `tabId` that `workerId` hosts, or undefined when this client
 * does not know it.
 *
 * A notification's source and a reveal give a tab id alone, with no type, so
 * this scans the joined tabs rather than asking `getById` once per type. It
 * runs once per notification or reveal, which a person or a script sends by
 * hand. A tab on ANOTHER worker with the same id is not the one the event
 * means: a FILE tab id is unique only within a user.
 */
function placedTabOnWorker(view: TabView, workerId: string, tabId: string): Tab | undefined {
  return view.all().find(tab => tab.id === tabId && tab.workerId === workerId)
}

interface PrivateStreamEntry {
  reconnectNow: () => void
  close: () => void
  /**
   * Latest `SshHostsChanged` snapshot received on this open stream before
   * `sshGatewayWorkerIds` confirmed this Worker (startup hydration lag or
   * post-reconnect bootstrap arriving before the Hub refreshes worker lists).
   */
  bufferedSshHosts: readonly SshHost[] | undefined
  /**
   * True when this Worker left `sshGatewayWorkerIds` while the stream remained
   * open and has not since re-subscribed (`onSubscribed`). Stale frames are
   * dropped while true, and re-entry reopens the stream for a fresh bootstrap.
   */
  departedWhileOpen: boolean
}

export function useWorkerPrivateStreams(opts: UseWorkerPrivateStreamsOpts) {
  const { isWaiting, setWaiting } = createWorkerRetryWaits()

  const privateStreams = new Map<string, PrivateStreamEntry>()

  let streamOwner: string | null = null
  let streamGeneration = -1
  let prevGatewayWorkerIds = new Set<string>()

  // Drop the two parts with state that one worker's stream reported: the tab
  // statuses and the tab tunnel sessions. Deliberately excludes `sshHosts`:
  // `onSubscribed` calls this on reconnect, and dropping SSH hosts there would
  // cause sidebar flicker before the bootstrap `SshHostsChanged` arrives.
  const forgetWorkerState = (workerId: string) => {
    opts.tabStatuses.forgetWorker(workerId)
    opts.tabTunnels.forgetWorker(workerId)
  }

  const closeAllStreams = () => {
    for (const entry of privateStreams.values())
      entry.close()
    privateStreams.clear()
  }

  const clearTrackedGateways = () => {
    for (const gatewayId of prevGatewayWorkerIds)
      opts.sshHosts?.removeGateway(gatewayId)
    prevGatewayWorkerIds = new Set()
  }

  // Tear down on owner-component dispose (HMR, route teardown). Without
  // this the WebSocket streams outlive the AppShell that created them.
  onCleanup(() => {
    closeAllStreams()
    clearTrackedGateways()
  })

  const gatewaySnapshot = createMemo<Set<string>>(() => {
    const ids = opts.sshGatewayWorkerIds?.()
    return ids
      ? new Set(ids)
      : new Set()
  }, new Set(), { equals: sameKeys })

  // Compared on the Set's members, not on a sorted joined string: the join paid
  // an O(n log n) sort plus a string allocation per tick, and a separator that
  // appears in a worker id would make two different sets compare equal.
  // `sameKeys` reads a Set's members directly.
  // A Worker that holds a waiter for the outcome of a tab close keeps its
  // stream, because that stream delivers the outcome: the close of a Worker's
  // last tab would otherwise close it.
  const pendingCloseWorkers = pendingTabCloseWorkers()
  const workerSnapshot = createMemo<Set<string>>(() => {
    const workers = new Set<string>(gatewaySnapshot())
    for (const id of opts.pins?.workerIds() ?? [])
      workers.add(id)
    for (const tab of opts.view.all()) {
      if (!tab.workerId || !tab.tileId)
        continue
      workers.add(tab.workerId)
    }
    for (const workerId of pendingCloseWorkers())
      workers.add(workerId)
    return workers
  }, new Set(), { equals: sameKeys })

  createEffect(() => {
    const workers = workerSnapshot()
    const gateways = gatewaySnapshot()
    const owner = opts.metadata.state.userId
    // The CRDT state identifies its tenant by the raw Hub user ID, while `owner` is the
    // composed STORAGE account the metadata rows live under. The two must be
    // narrowed to one domain before they can be compared: `owner` stays the
    // account identity for "has the metadata account moved?", `ownerTenant` is
    // the tenant identity for "does the CRDT state belong to these rows?".
    const ownerTenant = storageAccountUserId(owner)
    const generation = opts.metadata.state.accountGeneration
    const canonicalOwner = opts.state()?.userId
    if (owner !== streamOwner || generation !== streamGeneration || canonicalOwner !== ownerTenant) {
      closeAllStreams()
      clearTrackedGateways()
      streamOwner = owner
      streamGeneration = generation
    }
    if (!owner || canonicalOwner !== ownerTenant)
      return

    // Diff gateway membership BEFORE the `workers.size === 0` early return so
    // the last zero-tab gateway going offline still removes its hosts.
    //
    // A healthy tab stream opened before `sshGatewayWorkerIds` hydrates (or
    // re-subscribed via `onSubscribed`) buffers its bootstrap `SshHostsChanged`
    // and flushes it on hydration without tearing down the stream or wiping
    // tab statuses and tunnels. Only a departed gateway that stayed open without
    // re-subscribing reopens its stream on re-entry.
    const departedGateways: string[] = []
    for (const prevId of prevGatewayWorkerIds) {
      if (!gateways.has(prevId)) {
        departedGateways.push(prevId)
        const existing = privateStreams.get(prevId)
        if (existing) {
          existing.bufferedSshHosts = undefined
          existing.departedWhileOpen = true
        }
      }
    }
    const reenteredGateways: string[] = []
    const hydratedSnapshots: Array<readonly [string, readonly SshHost[]]> = []
    for (const id of gateways) {
      if (prevGatewayWorkerIds.has(id))
        continue
      const existing = privateStreams.get(id)
      if (!existing)
        continue
      if (existing.departedWhileOpen) {
        reenteredGateways.push(id)
      }
      else if (existing.bufferedSshHosts !== undefined) {
        hydratedSnapshots.push([id, existing.bufferedSshHosts])
        existing.bufferedSshHosts = undefined
      }
    }
    prevGatewayWorkerIds = new Set(gateways)
    for (const departedId of departedGateways)
      opts.sshHosts?.removeGateway(departedId)
    for (const [id, hosts] of hydratedSnapshots)
      opts.sshHosts?.setGatewayHosts(id, hosts)

    // No workers at all means no tab or SSH gateway anywhere is active -- logout,
    // or an empty account. That, not "no active workspace", is when the path
    // cache is dead: it is keyed by tab id and spans every workspace, so
    // clearing it on a workspace switch would have thrown away paths still on
    // screen elsewhere.
    if (workers.size === 0) {
      closeAllStreams()
      return
    }

    for (const workerId of reenteredGateways) {
      opts.pins?.disconnectWorker(workerId)
      privateStreams.get(workerId)?.close()
      privateStreams.delete(workerId)
    }

    for (const [workerId, entry] of privateStreams.entries()) {
      if (!workers.has(workerId)) {
        entry.close()
        privateStreams.delete(workerId)
      }
    }

    for (const workerId of workers) {
      if (privateStreams.has(workerId))
        continue
      let active = true
      const isCurrent = () => active && opts.metadata.state.userId === owner
        && opts.metadata.state.accountGeneration === generation && opts.state()?.userId === ownerTenant
      let subscription: ReturnType<typeof openWorkerPrivateEventStream>
      const streamEntry: PrivateStreamEntry = {
        reconnectNow: () => {
          if (isCurrent() && untrack(() => isWaiting(workerId)))
            subscription.reconnectNow()
        },
        close: () => {
          active = false
          setWaiting(workerId, false)
          subscription.close()
          // Nothing reports this Worker's statuses or tunnel sessions any more.
          // An account switch closes every stream through this same path.
          forgetWorkerState(workerId)
        },
        bufferedSshHosts: undefined,
        departedWhileOpen: false,
      }
      const acceptsMetadata = (tabId: string, type: TabType) => {
        if (!isCurrent())
          return false
        const record = opts.state()!.tabs[tabId]
        return record
          ? hlcIsZero(record.tombstoneAt) && record.tabType === type
          && (!record.workerId || record.workerId.value === workerId)
          : opts.acceptsEarlyMetadata(tabId, type, workerId)
      }
      // A status of a tab that this worker hosts, or of one this client does
      // not know yet: a script that opens a tab and sets its status at once can
      // beat the CRDT operation that adds the tab. A closed tab, or a tab of
      // another worker, takes none.
      const acceptsStatus = (tabId: string) => {
        if (!isCurrent())
          return false
        const record = opts.state()!.tabs[tabId]
        return !record
          || (hlcIsZero(record.tombstoneAt) && (!record.workerId || record.workerId.value === workerId))
      }
      const notificationAction = (destination: NotificationDestination | undefined): NotificationToastContent['destination'] => {
        const target = destination?.target
        if (target?.case === 'tab') {
          // The destination states the type of its tab, so a tab of another
          // type with the same id is not the destination.
          const findTab = () => {
            const tab = opts.view.getById(target.value.tabType, target.value.tabId)
            return tab?.workerId === workerId
              ? tab
              : undefined
          }
          const tab = findTab()
          return {
            label: tab
              ? `Open ${tabDisplayLabel(tab)}`
              : 'Open tab',
            run: () => {
              if (!isCurrent())
                return
              const current = findTab()
              if (current)
                opts.revealTab(current)
            },
          }
        }
        if (target?.case === 'workspaceId') {
          return {
            label: 'Open workspace',
            run: () => {
              if (!isCurrent())
                return
              if (opts.state()?.workspaces[target.value])
                opts.revealWorkspace(target.value)
            },
          }
        }
        return undefined
      }
      subscription = openWorkerPrivateEventStream({
        onRetryWaitChange: (waiting) => {
          if (isCurrent())
            setWaiting(workerId, waiting)
        },
        workerId,
        onTabCloseFinished: (evt) => {
          if (isCurrent())
            deliverTabCloseOutcome(workerId, evt.closeId, evt.outcome)
        },
        onSubscribed: () => {
          if (isCurrent()) {
            streamEntry.bufferedSshHosts = undefined
            streamEntry.departedWhileOpen = false
            forgetWorkerState(workerId)
            opts.pins?.reconnectWorker(workerId)
          }
        },
        onDisconnected: () => {
          if (isCurrent())
            opts.pins?.disconnectWorker(workerId)
        },
        onTabTunnelsChanged: (sessions) => {
          // The stream's Worker is the host of each session. The event does
          // not state it.
          if (isCurrent())
            opts.tabTunnels.apply(workerId, sessions)
        },
        onSshHostsChanged: (hosts) => {
          if (!isCurrent())
            return
          if (prevGatewayWorkerIds.has(workerId)) {
            opts.sshHosts?.setGatewayHosts(workerId, hosts)
          }
          else if (!streamEntry.departedWhileOpen) {
            streamEntry.bufferedSshHosts = hosts
          }
        },
        onWorkerRenamed: (evt) => {
          if (isCurrent() && evt.name)
            workerInfoStore.applyRenamed(workerId, evt.name)
        },
        onTabStatusChanged: (evt) => {
          // A clear applies to any tab: dropping a status is never wrong.
          if (evt.status === undefined) {
            if (isCurrent())
              opts.tabStatuses.apply(workerId, evt.tabId, undefined)
            return
          }
          if (acceptsStatus(evt.tabId))
            opts.tabStatuses.apply(workerId, evt.tabId, evt.status)
        },
        onUserNotification: (evt) => {
          if (!isCurrent())
            return
          // A source that this client does not know yet still shows the
          // notification, without the tab's title.
          const source = evt.sourceTabId
            ? placedTabOnWorker(opts.view, workerId, evt.sourceTabId)
            : undefined
          showUserNotification({
            id: evt.id,
            title: evt.title,
            body: evt.body,
            destination: notificationAction(evt.destination),
            sourceTabTitle: source === undefined
              ? undefined
              : tabDisplayLabel(source),
          })
        },
        onUserNotificationCleared: (id) => {
          if (isCurrent())
            dismissNotificationToast(id)
        },
        onTabRevealCommand: (evt) => {
          if (!isCurrent())
            return
          // A tab this client does not know is not an error: the command
          // reaches every window of the account, and this one may not have
          // received the tab yet.
          const tab = placedTabOnWorker(opts.view, workerId, evt.tabId)
          if (tab)
            opts.revealTab(tab)
        },
        onTabRenamed: (evt) => {
          if (!acceptsMetadata(evt.tabId, evt.tabType))
            return
          opts.metadata.patch(evt.tabId, { title: evt.title })
        },
        onTabPayloadRevoked: (evt) => {
          if (!isCurrent())
            return
          const record = opts.state()!.tabs[evt.tabId]
          if (!record || !hlcIsZero(record.tombstoneAt))
            opts.metadata.remove(evt.tabId)
        },
        onQuakePanelCommand: (evt) => {
          if (!isCurrent())
            return
          // The event carries a DIRECTORY, and the stream identifies the worker,
          // so together they are the whole address.
          //
          // A directory this client has no tab in is not an error: the command
          // reaches every frontend of the account, and another one may be on a
          // workspace this one does not display.
          const key = { workerId, workingDir: evt.workingDir }
          // CLOSE is answered BEFORE the tab lookup, because it needs only the
          // key. It is the one of the three that can act on a directory whose
          // tabs this client cannot see, and refusing it there left a panel
          // that covers the whole centre area with no way to dismiss it -- on a
          // phone there is no chord, and the CLI is the only other route.
          if (evt.action === QuakePanelAction.CLOSE) {
            opts.quakeStore.close(key)
            return
          }
          // OPEN and TOGGLE do need one: a cold open is refused in the tab's
          // workspace, and both take a tab for exactly that.
          const tab = opts.view.findTabInWorkingDir(workerId, evt.workingDir)
          if (!tab)
            return
          switch (evt.action) {
            case QuakePanelAction.OPEN:
              void opts.quakeStore.open(tab)
              break
            case QuakePanelAction.TOGGLE:
              opts.quakeStore.toggle(tab)
              break
            default:
              // An action a newer CLI knows and this build does not. Doing
              // nothing is the only honest answer -- guessing between show and
              // hide would be worse than ignoring it.
              break
          }
        },
        onArtifactHistoryChanged: (artifactId) => {
          if (isCurrent())
            invalidateArtifactHistory(workerId, artifactId)
        },
        onTabPayloadRegistered: (evt) => {
          if (!acceptsMetadata(evt.tabId, tabPayloadTypeForView(evt.payload)))
            return
          // Mirror onto the joined tab so existing file-tab rendering (which
          // reads `tab.filePath`) and the branch grouping (which reads
          // `tab.workingDir`) see what arrived on the private-event stream --
          // typically when another client opened the file, or when this client
          // joined after the open.
          //
          // Local pending creation accepts the Worker's normalized payload before
          // canonical publication. Unknown peer IDs wait for canonical publication
          // and the hydrator, so a lost revoke cannot leave unowned private data.
          // The shared mapper marks this complete Worker answer as hydrated.
          opts.metadata.patchPayload(evt.tabId, tabPayloadMetadata(evt.payload))
        },
      })
      privateStreams.set(workerId, streamEntry)
    }
  })

  return {
    reconnectNow: (workerId: string) => privateStreams.get(workerId)?.reconnectNow(),
    isWaiting,
  }
}
