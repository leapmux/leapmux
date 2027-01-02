import type { Accessor } from 'solid-js'
import type { LocalWorkerStatus } from '~/api/platformBridge'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { SshHostActions } from '~/components/workers/sshHostActions'
import type { BrowserState } from '~/generated/proto/leapmux/v1/browser_pb'
import type { BuildInfo } from '~/generated/proto/leapmux/v1/build_info_pb'
import type { ComputerState } from '~/generated/proto/leapmux/v1/computer_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { GetWorkerSystemInfoResponse, ReviewWorkerLifecycleResponse, SshWorkerLifecycleTarget } from '~/generated/proto/leapmux/v1/worker_system_pb'
import type { LocalWorkerController } from '~/hooks/createLocalWorkerController'
import type { WorkerKeyPinSnapshot } from '~/lib/keyPinStore'
import type { RenderedTab } from '~/lib/layout/project'
import type { LayoutState } from '~/lib/layout/state'
import type { WorkerTrustScope } from '~/lib/workerTrustScope'
import type { Tab } from '~/stores/tab.types'
import { clone, create, equals } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { createComputed, createMemo, createRoot, createSignal, on } from 'solid-js'
import { getCapabilities, platformBridge } from '~/api/platformBridge'
import { workerSshHost, workerSystem } from '~/api/workerRpc'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { AgentActivityState, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { BrowserSessionStatus } from '~/generated/proto/leapmux/v1/browser_pb'
import { BuildInfoSchema } from '~/generated/proto/leapmux/v1/build_info_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ComputerSessionStatus } from '~/generated/proto/leapmux/v1/computer_pb'
import { SshBinarySource, SshErrorCode, SshHostConfigSchema, SshHostSchema, SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { WorkerLifecycleAction as Action, WorkerLaunchKind as Kind, WorkerLifecycleOutcome as Outcome, SshWorkerLifecycleTargetSchema } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { ChannelError, isKeyPinRejectedError } from '~/lib/channelError'
import { readWorkerKeyPin, requireMatchingPin } from '~/lib/keyPinStore'
import { sleep } from '~/lib/sleep'
import { waitWithAbort } from '~/lib/waitWithAbort'

type Verb = 'restart' | 'stop'
interface Availability { restart: string, stop: string, verifyKey?: () => void }
export interface WorkerLifecycleRow {
  observe: (visible: boolean) => void
  availability: Accessor<Availability>
  open: (verb: Verb) => void
}
export interface WorkerLifecycleMenu {
  row: (id: string, focus: () => HTMLElement | null | undefined) => WorkerLifecycleRow | undefined
}
interface Dependencies {
  account: () => WorkerTrustScope
  workers: () => readonly Worker[]
  online: (id: string) => boolean
  verifyWorkerKey: (id: string, scope: WorkerTrustScope) => void
  sshHosts: () => readonly ManagedSshHost[]
  sshActions: Pick<SshHostActions, 'onReconnect' | 'onVerifyKey'>
  local: Pick<LocalWorkerController, 'stopReviewed' | 'status' | 'error' | 'pending'>
  localId: () => string | undefined
  tabs: () => readonly Tab[]
  browserSession: (tabId: string) => BrowserState | undefined
  computerSession: (tabId: string) => ComputerState | undefined
  layoutState: () => Pick<LayoutState, 'tabs'> | null | undefined
  renderedTabs: () => readonly RenderedTab[]
  tabLabel: (tab: Tab) => string
  workspaces: () => readonly { id: string, title: string }[]
  workerName: (id: string) => string
  wake: (id: string) => void
}

interface Route {
  id: string
  pin: WorkerKeyPinSnapshot
  channel: AbortSignal
  info: GetWorkerSystemInfoResponse
}

interface SshRoute {
  gateway: Route
  entry: ManagedSshHost
  target: SshWorkerLifecycleTarget
}

export type WorkerLifecycleTarget = Route & { scope: WorkerTrustScope } & (
  | { ssh: SshRoute, desktop?: never }
  | { desktop: LocalWorkerStatus, ssh?: never }
  | { desktop?: never, ssh?: never }
)

type LifecycleAction = Action.STOP | Action.RESTART | Action.REFRESH_AND_RESTART

export interface AffectedTab {
  key: string
  workspace: string
  workspaceId: string
  label: string
  type: TabType
  live: boolean
  activity: AgentActivityState
  tasks: number
  processes: number
  placement: string
}

export interface WorkerLifecycleReview {
  receipt: ReviewWorkerLifecycleResponse
  tabs: AffectedTab[]
  expires: number
}

interface Stage {
  id: string
  sent: boolean
  handedOff: boolean
  cleanup?: Promise<void>
  build?: BuildInfo
}

type Phase = 'checking' | 'staging' | 'review' | 'stale' | 'submitting' | 'waiting' | 'unconfirmed' | 'result' | 'auth' | 'key' | 'worker-key'

interface Selection {
  id: string
  name: string
  scope: WorkerTrustScope
  action: LifecycleAction
  controller: AbortController
  focus: () => HTMLElement | null | undefined
  target?: WorkerLifecycleTarget
  stage?: Stage
  review?: WorkerLifecycleReview
  timer?: ReturnType<typeof setTimeout>
  sent: boolean
  replacement?: string
  keyWorkerId?: string
}

interface ReviewedSelection extends Selection {
  target: WorkerLifecycleTarget
  review: WorkerLifecycleReview
}

export type WorkerLifecycleView
  = | { phase: 'review', selection: ReviewedSelection, message: string }
    | { phase: Exclude<Phase, 'review'>, selection: Selection, message: string }

const stageSequences = new WeakMap<AbortSignal, bigint>()
const changed = 'The Worker or its activity changed. Check again before confirming.'
const offline = 'This Worker is offline. Check its status on the host.'
const unavailableGateway = 'Connect and verify the SSH gateway before reviewing this Worker.'
const noKey = 'Verify the Worker key separately before reviewing this action.'
const unavailable = 'Worker controls are unavailable. Check the Worker on its host.'
const idPattern = /^[0-9a-f]{32}$/
const blocked = (reason: string): Availability => ({ restart: reason, stop: reason })
const sshPreDispatchCodes: ReadonlySet<number> = new Set([
  Code.PermissionDenied,
  Code.InvalidArgument,
  Code.NotFound,
  Code.FailedPrecondition,
])

class WorkerKeyReviewRequiredError extends Error {
  override readonly name = 'WorkerKeyReviewRequiredError'

  constructor(readonly workerId: string) {
    super(noKey)
  }
}

function stageId(channel: AbortSignal) {
  const sequence = (stageSequences.get(channel) ?? 0n) + 1n
  if (sequence > 0xFFFFFFFFFFFFFFFFn)
    throw new Error(changed)
  stageSequences.set(channel, sequence)
  const suffix = Array.from(crypto.getRandomValues(new Uint8Array(8)), n => n.toString(16).padStart(2, '0')).join('')
  return sequence.toString(16).padStart(16, '0') + suffix
}

export function lifecycleAvailability(info: Pick<GetWorkerSystemInfoResponse, 'launchKind' | 'reviewableLifecycleActions'>, local: boolean): Availability {
  const supported = (action: LifecycleAction) => info.reviewableLifecycleActions.includes(action)
    ? ''
    : unavailable
  switch (info.launchKind) {
    case Kind.LOGIN:
    case Kind.BOOT:
    case Kind.FOREGROUND:
    case Kind.SSH:
      return {
        restart: supported(Action.RESTART),
        stop: supported(Action.STOP),
      }
    case Kind.CONTAINER:
      return {
        restart: supported(Action.RESTART),
        stop: 'Use the container manager to stop it.',
      }
    case Kind.DESKTOP:
      return {
        restart: 'Restart LeapMux Desktop to replace this Worker.',
        stop: local
          ? supported(Action.STOP)
          : 'Stop this Worker on its own device.',
      }
    case Kind.COMBINED:
      return blocked('This Worker shares a process with its Hub. Use the combined instance controls.')
    case Kind.PRIVILEGED:
      return blocked('This Worker runs with administrator rights. Use the host controls.')
    case Kind.EPHEMERAL:
      return blocked('The SSH session controls this temporary Worker.')
    default:
      return blocked(unavailable)
  }
}

function onChannel(route: Route, signal: AbortSignal, check: () => void = () => {}) {
  return {
    signal,
    requiredPin: route.pin,
    requiredChannel: route.channel,
    existingOnly: true,
    retryUnavailable: false,
    assertBeforeSend(lifetime: AbortSignal) {
      signal.throwIfAborted()
      if (lifetime !== route.channel || lifetime.aborted)
        throw new Error(changed)
      check()
    },
  }
}

function sameHost(ssh: SshRoute, entry: ManagedSshHost | undefined) {
  const target = ssh.target
  const host = entry?.host
  return !!host && !!host.config && !!target.config && entry.gatewayWorkerId === ssh.gateway.id && host.id === target.hostId
    && host.workerId === target.workerId && host.status?.state === SshHostState.CONNECTED
    && host.status.generation === target.generation && host.status.runtimeId === target.runtimeId
    && equals(SshHostConfigSchema, host.config, target.config)
}

/** Whether this client knows that a process or a session of a tab runs. A receipt that omits such a tab is out of date. */
function sessionRuns(deps: Dependencies, type: TabType, tabId: string, tab: Tab | undefined): boolean {
  switch (type) {
    case TabType.AGENT:
      return tab?.type === TabType.AGENT && tab.agentStatus === AgentStatus.ACTIVE
    case TabType.TERMINAL:
      return tab?.type === TabType.TERMINAL && tab.status === TerminalStatus.READY
    case TabType.BROWSER: {
      const status = deps.browserSession(tabId)?.status
      return status === BrowserSessionStatus.READY || status === BrowserSessionStatus.STARTING
    }
    case TabType.COMPUTER: {
      const status = deps.computerSession(tabId)?.status
      return status === ComputerSessionStatus.ACTIVE || status === ComputerSessionStatus.READY
    }
    case TabType.UNSPECIFIED:
    case TabType.FILE:
    case TabType.IMAGE:
    case TabType.ARTIFACT:
    case TabType.ARTIFACT_GROUP:
    case TabType.ARTIFACTS:
    case TabType.USAGE:
    case TabType.SIDE_CHATS:
    case TabType.MEMORY:
    case TabType.AUTOMATION:
    case TabType.PREVIOUS_ATTEMPT:
    case TabType.OVERVIEW:
    case TabType.SEARCH:
      return false
  }
}

function impact(deps: Dependencies, id: string, receipt: ReviewWorkerLifecycleResponse): AffectedTab[] {
  const titles = new Map(deps.workspaces().map(ws => [ws.id, ws.title]))
  const local = new Map(deps.tabs().filter(tab => tab.workerId === id).map(tab => [tab.id, tab]))
  const rendered = new Map(deps.renderedTabs().map(row => [row.tabId, row]))
  const layout = deps.layoutState()?.tabs
  const seen = new Set<string>()
  const rows = receipt.tabs.map((row): AffectedTab => {
    const tabId = row.tab?.tabId
    const type = row.tab?.tabType
    const key = `${type}:${tabId}`
    if (!type || !TabType[type] || !tabId?.trim() || seen.has(key)
      || !Number.isSafeInteger(row.activeTasks) || row.activeTasks < 0 || row.activeTasks > 0xFFFFFFFF
      || !Number.isSafeInteger(row.terminalProcesses) || row.terminalProcesses < 0 || row.terminalProcesses > 0xFFFFFFFF
      || (type === TabType.AGENT
        ? !row.activity || !AgentActivityState[row.activity]
        : row.activity !== AgentActivityState.UNSPECIFIED || !!row.activeTasks)
      || (type !== TabType.TERMINAL && row.terminalProcesses > 0)) {
      throw new Error(changed)
    }
    seen.add(key)
    const tab = local.get(tabId)
    const projected = rendered.get(tabId)
    const record = layout?.[tabId]
    if ((tab && tab.type !== type) || [projected, record].some(r => r && (
      r.workerId !== id || r.tabType !== type
      || (tab && (r.workspaceId !== tab.workspaceId || r.tileId !== tab.tileId || (r.parentTabId ?? '') !== (tab.parentTabId ?? '')))
    ))) {
      throw new Error(changed)
    }
    const browser = type === TabType.BROWSER
      ? deps.browserSession(tabId)
      : undefined
    const browserTab = tab?.type === TabType.BROWSER
      ? tab
      : undefined
    const computer = type === TabType.COMPUTER
      ? deps.computerSession(tabId)
      : undefined
    const computerTab = tab?.type === TabType.COMPUTER
      ? tab
      : undefined
    const workspaceId = tab?.workspaceId ?? ''
    return {
      key,
      type,
      workspaceId,
      workspace: workspaceId
        ? titles.get(workspaceId) ?? workspaceId
        : 'Other activity on this Worker',
      label: tab
        ? deps.tabLabel(tab) || tabId
        : tabId,
      placement: JSON.stringify([
        tab?.workspaceId,
        [projected, record].map(r => r && [
          r.workspaceId,
          r.tileId,
          r.parentTabId,
          r.parentRev.toString(),
          r.nativeRootAgentId,
          r.position,
        ]),
        tab?.tileId,
        tab?.parentTabId,
        tab?.position,
        tab?.nativeRootAgentId,
        tab?.type === TabType.AGENT
          ? [tab.agentActivityState, tab.agentStatus, tab.agentSessionId]
          : tab?.type === TabType.TERMINAL
            ? tab.status
            : null,
        browserTab && [
          browserTab.url,
          browserTab.ownerTabId,
          browserTab.boundAgentId,
          browserTab.networkWorkerId,
          browserTab.offline,
        ],
        browser && [browser.status, browser.restartId],
        computerTab && [
          computerTab.mode,
          computerTab.displayId,
          computerTab.ownerTabId,
          computerTab.boundAgentId,
        ],
        computer && [computer.status, computer.sessionGeneration.toString()],
      ]),
      live: row.live,
      activity: row.activity,
      tasks: row.activeTasks,
      processes: row.terminalProcesses,
    }
  })
  const placed = new Map<string, { type: TabType, tabId: string }>()
  const place = (type: TabType, tabId: string) => placed.set(`${type}:${tabId}`, { type, tabId })
  for (const row of [
    ...rendered.values(),
    ...Object.values(layout ?? {}),
  ]) {
    if (row.workerId === id)
      place(row.tabType, row.tabId)
  }
  for (const tab of local.values())
    place(tab.type, tab.id)
  for (const [key, { type, tabId }] of placed) {
    if (!seen.has(key) && sessionRuns(deps, type, tabId, local.get(tabId)))
      throw new Error(changed)
  }
  return rows.sort((a, b) => a.workspace.localeCompare(b.workspace) || a.workspaceId.localeCompare(b.workspaceId) || a.key.localeCompare(b.key))
}

export function createWorkerLifecycle(deps: Dependencies) {
  const [result, setResult] = createSignal<WorkerLifecycleView>()
  const [hint, setHint] = createSignal<{ id: string, scope: WorkerTrustScope, target?: WorkerLifecycleTarget, reason?: string, keyWorkerId?: string }>()
  const [operations, setOperations] = createSignal<ReadonlyMap<string, ReviewedSelection>>(new Map())
  let observation: AbortController | undefined
  let stopObserving: (() => void) | undefined
  let notifications = new AbortController()
  const owned = (id: string, scope: WorkerTrustScope) => !scope.signal.aborted && !!scope.userId && deps.account() === scope
    && deps.workers().some(w => w.id === id && w.registeredBy === scope.userId)
  const linked = (id: string) => deps.sshHosts().filter(entry => entry.host.workerId === id)
  const current = (s: Selection) => owned(s.id, s.scope) && !s.controller.signal.aborted
    && (result()?.selection === s || operations().get(s.id) === s)
  function publish(s: Selection, phase: Exclude<Phase, 'review'>, message = '') {
    if (!current(s))
      return
    if (result()?.selection === s) {
      setResult({ selection: s, phase, message })
    }
    else if (phase !== 'waiting') {
      showInfoToast(`${s.name} · ${message}`, {
        label: 'View Results',
        run: () => {
          if (!result() && owned(s.id, s.scope))
            setResult({ selection: s, phase, message })
        },
      }, { signal: notifications.signal })
    }
  }

  async function checkWorkerKey<T>(id: string, check: () => Promise<T>) {
    try {
      return await check()
    }
    catch (error) {
      if (isKeyPinRejectedError(error))
        throw new WorkerKeyReviewRequiredError(id)
      throw error
    }
  }

  async function inspect(id: string, scope: WorkerTrustScope, signal: AbortSignal, expected?: WorkerKeyPinSnapshot): Promise<Route> {
    if (!owned(id, scope) || !scope.storageAccount)
      throw new Error(changed)
    const pin = expected ?? await readWorkerKeyPin(id, { accountId: scope.storageAccount, signal })
    if (!pin.pin)
      throw new WorkerKeyReviewRequiredError(id)
    let channel: AbortSignal | undefined
    const info = await checkWorkerKey(id, () => workerSystem.getWorkerSystemInfo(id, {}, {
      signal,
      requiredPin: pin,
      retryUnavailable: false,
      assertBeforeSend(lifetime) {
        if (signal.aborted || lifetime.aborted || !owned(id, scope))
          throw new Error(changed)
        channel = lifetime
      },
    }))
    if (!channel || channel.aborted || signal.aborted || !owned(id, scope))
      throw new Error(changed)
    return { id, pin, channel, info }
  }

  async function checkHost(ssh: SshRoute, signal: AbortSignal) {
    const { hosts } = await checkWorkerKey(ssh.gateway.id, () => workerSshHost.listSshHosts(ssh.gateway.id, {}, onChannel(ssh.gateway, signal)))
    const links = hosts.filter(host => host.workerId === ssh.target.workerId)
    const host = links[0]
    if (!host || links.length !== 1 || !sameHost(ssh, { gatewayWorkerId: ssh.gateway.id, host }))
      throw new Error('The SSH host changed. Reconnect and check again.')
  }

  async function resolve(id: string, scope: WorkerTrustScope, signal: AbortSignal): Promise<WorkerLifecycleTarget> {
    if (!deps.online(id))
      throw new Error(offline)
    const route = await inspect(id, scope, signal)
    const { info } = route
    const target = { ...route, scope }
    const hosts = linked(id)
    if (info.launchKind === Kind.DESKTOP) {
      if (hosts.length)
        throw new Error(changed)
      const caps = getCapabilities()
      if (caps.localWorker && caps.mode === 'tauri-desktop-distributed') {
        const status = await platformBridge.getLocalWorkerStatus(scope)
        if (status.workerId === id && status.enabled && status.state === 'connected' && status.instanceId === info.attemptId && status.resetEpoch > 0)
          return { ...target, desktop: status }
      }
      return target
    }
    if (id === deps.localId())
      throw new Error(changed)
    if (info.launchKind === Kind.SSH) {
      const linkedHost = hosts[0]
      if (!info.sshManaged || hosts.length !== 1 || !linkedHost || id === linkedHost.gatewayWorkerId || !deps.online(linkedHost.gatewayWorkerId))
        throw new Error(unavailableGateway)

      // Keep the displayed host and the submitted configuration together across asynchronous checks.
      const entry = {
        gatewayWorkerId: linkedHost.gatewayWorkerId,
        host: clone(SshHostSchema, linkedHost.host),
      }
      const { config, status } = entry.host
      if (!config || status?.state !== SshHostState.CONNECTED || status.generation <= 0n || !status.runtimeId)
        throw new Error(unavailableGateway)
      const gateway = await inspect(entry.gatewayWorkerId, scope, signal)
      if (!gateway.info.sshHostsEnabled || !gateway.info.sshAvailable)
        throw new Error('SSH is unavailable on this gateway.')
      const host = create(SshWorkerLifecycleTargetSchema, {
        config,
        hostId: entry.host.id,
        workerId: id,
        attemptId: info.attemptId,
        runtimeId: status.runtimeId,
        generation: status.generation,
      })
      const ssh = { gateway, entry, target: host }
      await checkHost(ssh, signal)
      return { ...target, ssh }
    }
    else if (hosts.length || (info.sshManaged && info.launchKind !== Kind.EPHEMERAL && info.launchKind !== Kind.PRIVILEGED)) {
      throw new Error(changed)
    }
    return target
  }

  function availability(id: string): Availability {
    const h = hint()
    if (operations().has(id))
      return blocked('A Worker operation is in progress.')
    if (!deps.online(id))
      return blocked(offline)
    if (h?.id !== id || !owned(id, h.scope))
      return blocked('Check availability…')
    if (!h.target) {
      const reason = blocked(h.reason || 'Check availability…')
      const keyWorkerId = h.keyWorkerId
      if (keyWorkerId && owned(keyWorkerId, h.scope)) {
        reason.verifyKey = () => {
          if (owned(id, h.scope) && owned(keyWorkerId, h.scope))
            deps.verifyWorkerKey(keyWorkerId, h.scope)
        }
      }
      return reason
    }
    if (h.target.channel.aborted || h.target.ssh?.gateway.channel.aborted)
      return blocked(changed)
    return lifecycleAvailability(h.target.info, !!h.target.desktop)
  }

  /** What `resolve` reads about the connection of a Worker, and of its gateway for an SSH Worker. */
  function connectionOf(id: string): string {
    return JSON.stringify([
      deps.online(id),
      ...linked(id).map(({ gatewayWorkerId, host }) => [
        deps.online(gatewayWorkerId),
        host.status?.state,
        String(host.status?.generation),
      ]),
    ])
  }

  /**
   * Checks the actions of a Worker while its menu is open, and again on each change of
   * the connection. A menu can open while the Worker reconnects, so the first answer can
   * be out of date a moment later.
   */
  function observe(id: string, visible: boolean) {
    if (!visible && hint()?.id !== id)
      return
    endObservation()
    if (!visible)
      return
    stopObserving = createRoot((dispose) => {
      const connection = createMemo(() => connectionOf(id))
      createComputed(on(connection, () => checkAvailability(id)))
      return dispose
    })
  }

  function endObservation() {
    stopObserving?.()
    stopObserving = undefined
    observation?.abort()
    setHint(undefined)
  }

  function checkAvailability(id: string) {
    observation?.abort()
    const scope = deps.account()
    const ctrl = new AbortController()
    observation = ctrl
    const signal = AbortSignal.any([scope.signal, ctrl.signal])
    setHint({ id, scope })
    void resolve(id, scope, signal).then((target) => {
      if (!signal.aborted && owned(id, scope))
        setHint({ id, scope, target })
    }).catch((error: unknown) => {
      if (!signal.aborted && owned(id, scope)) {
        setHint({
          id,
          scope,
          reason: reasonFor(error),
          ...(error instanceof WorkerKeyReviewRequiredError
            ? { keyWorkerId: error.workerId }
            : {}),
        })
      }
    })
  }

  function reasonFor(error: unknown) {
    return error instanceof Error && [
      offline,
      changed,
      noKey,
      unavailable,
      unavailableGateway,
      'SSH is unavailable on this gateway.',
    ].includes(error.message)
      ? error.message
      : unavailable
  }

  function validTarget(s: Selection) {
    const target = s.target
    if (!target || !current(s) || !deps.online(s.id) || target.channel.aborted)
      return false
    const entries = linked(s.id)
    if (target.ssh) {
      const { gateway } = target.ssh
      return entries.length === 1 && sameHost(target.ssh, entries[0]) && owned(gateway.id, s.scope)
        && deps.online(gateway.id) && !gateway.channel.aborted
    }
    if (entries.length !== 0)
      return false
    const desktop = target.desktop
    if (desktop) {
      const status = deps.local.status()
      return status?.instanceId === desktop.instanceId && status?.resetEpoch === desktop.resetEpoch
        && status.workerId === s.id && status.enabled && status.state === 'connected'
    }
    return deps.localId() !== s.id
  }

  function assertTarget(s: Selection) {
    if (!validTarget(s))
      throw new Error(changed)
  }

  function discard(s: Selection) {
    const ssh = s.target?.ssh
    const stage = s.stage
    if (!stage?.sent || stage.handedOff || !ssh)
      return
    stage.cleanup ??= discardStage(s, ssh, stage.id)
    return stage.cleanup
  }

  async function discardStage(s: Selection, ssh: SshRoute, id: string) {
    const notificationSignal = notifications.signal
    const cleanup = new AbortController()
    const timeout = setTimeout(() => cleanup.abort(), 20000)
    try {
      if (ssh.gateway.channel.aborted || !owned(ssh.gateway.id, s.scope))
        throw new Error(changed)
      await workerSystem.discardSshWorkerRefresh(ssh.gateway.id, {
        hostId: ssh.target.hostId,
        stageId: id,
      }, {
        ...onChannel(ssh.gateway, AbortSignal.any([s.scope.signal, cleanup.signal])),
        waitWhileConnected: true,
      })
    }
    catch {
      if (deps.account() === s.scope && !s.scope.signal.aborted)
        showWarnToast(`Cleanup unconfirmed. Temporary files may remain on the SSH host ${s.name}.`, undefined, { signal: notificationSignal })
    }
    finally {
      clearTimeout(timeout)
    }
  }

  function reject(s: Selection, error: unknown) {
    clearTimeout(s.timer)
    void discard(s)
    if (error instanceof WorkerKeyReviewRequiredError) {
      s.keyWorkerId = error.workerId
      publish(s, 'worker-key', noKey)
    }
    else if (error === SshErrorCode.AUTH_FAILED || error === SshErrorCode.AUTH_REQUIRED) {
      publish(s, 'auth', 'Sign in separately to reconnect the SSH host. This can interrupt the current bridge. Then open a new review.')
    }
    else if (error === SshErrorCode.HOST_KEY_CHANGED || error === SshErrorCode.HOST_KEY_UNKNOWN) {
      publish(s, 'key', 'Verify the SSH host key separately. Then open a new review.')
    }
    else {
      publish(s, 'stale', reasonFor(error))
    }
  }

  async function prepareRefresh(s: Selection, ssh: SshRoute) {
    if (ssh.target.config?.binarySource === SshBinarySource.EXISTING)
      throw new Error(unavailable)
    const stage: Stage = {
      id: stageId(ssh.gateway.channel),
      handedOff: false,
      sent: false,
    }
    s.stage = stage
    publish(s, 'staging', 'Preparing the replacement… Work continues during the transfer.')
    const transfer = new AbortController()
    const deadline = setTimeout(() => transfer.abort(), 11 * 60000)
    try {
      const signal = AbortSignal.any([transfer.signal, s.controller.signal, s.scope.signal])
      const reply = await checkWorkerKey(ssh.gateway.id, () => workerSystem.stageSshWorkerRefresh(ssh.gateway.id, {
        target: ssh.target,
        stageId: stage.id,
      }, {
        ...onChannel(ssh.gateway, signal, () => {
          assertTarget(s)
          if (stage.sent)
            throw new Error(changed)
          stage.sent = true
        }),
        waitWhileConnected: true,
      }))
      signal.throwIfAborted()
      assertTarget(s)
      if (reply.sshError)
        throw reply.sshError
      if (!stage.sent || !reply.build)
        throw new Error(unavailable)
      stage.build = reply.build
      await checkHost(ssh, signal)
    }
    finally {
      clearTimeout(deadline)
    }
  }

  async function check(s: Selection) {
    const signal = AbortSignal.any([s.scope.signal, s.controller.signal])
    const target = await resolve(s.id, s.scope, signal)
    if (!current(s))
      return
    s.target = target
    const reason = lifecycleAvailability(target.info, !!target.desktop)[s.action === Action.STOP
      ? 'stop'
      : 'restart']
    if (reason || !target.info.reviewableLifecycleActions.includes(s.action)) {
      publish(s, 'result', reason || unavailable)
      return
    }
    assertTarget(s)
    if (s.action === Action.REFRESH_AND_RESTART) {
      if (!target.ssh)
        throw new Error(changed)
      await prepareRefresh(s, target.ssh)
      assertTarget(s)
    }
    publish(s, 'checking', 'Checking affected tabs…')
    const expires = Date.now() + 60000
    const receipt = await checkWorkerKey(s.id, () => workerSystem.reviewWorkerLifecycle(s.id, {
      attemptId: target.info.attemptId,
      action: s.action,
      stageId: s.stage?.id ?? '',
    }, onChannel(target, signal, () => assertTarget(s))))
    assertTarget(s)
    if (!idPattern.test(receipt.reviewId) || !idPattern.test(receipt.operationId) || receipt.operationId === receipt.reviewId
      || !target.info.attemptId || receipt.attemptId !== target.info.attemptId || receipt.validForSeconds !== 60
      || !Number.isSafeInteger(receipt.bridgeCount) || receipt.bridgeCount < 0 || receipt.bridgeCount > 0xFFFFFFFF || Date.now() >= expires) {
      throw new Error(changed)
    }
    const review = {
      receipt,
      tabs: impact(deps, s.id, receipt),
      expires,
    }
    s.timer = setTimeout(() => {
      if (current(s) && !s.sent) {
        void discard(s)
        publish(s, 'stale', 'The 60-second review expired. Check again before confirming.')
      }
    }, expires - Date.now())
    const retired = () => {
      if (current(s) && !s.sent)
        reject(s, new Error(changed))
    }
    target.channel.addEventListener('abort', retired, { once: true, signal })
    target.ssh?.gateway.channel.addEventListener('abort', retired, { once: true, signal })
    if (current(s)) {
      setResult({
        selection: Object.assign(s, { target, review }),
        phase: 'review',
        message: '',
      })
    }
  }

  function abandon(s: Selection) {
    clearTimeout(s.timer)
    s.controller.abort()
    return discard(s)
  }

  function open(id: string, action: LifecycleAction, focus: Selection['focus'] = () => undefined) {
    const scope = deps.account()
    if (!owned(id, scope) || operations().has(id))
      return
    const previous = result()?.selection
    const cleanup = previous && !operations().has(previous.id)
      ? abandon(previous)
      : undefined
    const s: Selection = {
      id,
      scope,
      name: deps.workerName(id) || id,
      action,
      focus,
      sent: false,
      controller: new AbortController(),
    }
    setResult({ selection: s, phase: 'checking', message: 'Checking availability…' })
    void Promise.resolve(cleanup).then(() => current(s)
      ? check(s)
      : undefined).catch((error: unknown) => reject(s, error))
  }

  function checkAgain(refresh?: boolean) {
    const s = result()?.selection
    if (!s || (s.sent && result()?.phase !== 'stale'))
      return
    const action = refresh === undefined || s.action === Action.STOP
      ? s.action
      : refresh ? Action.REFRESH_AND_RESTART : Action.RESTART
    open(s.id, action, s.focus)
  }

  function assertReview(s: Selection, review: WorkerLifecycleReview) {
    assertTarget(s)
    if (s.sent || Date.now() >= review.expires || s.stage?.cleanup || s.stage?.handedOff || JSON.stringify(impact(deps, s.id, review.receipt)) !== JSON.stringify(review.tabs))
      throw new Error(changed)
  }

  async function submit(s: Selection, route: WorkerLifecycleTarget, review: WorkerLifecycleReview, signal: AbortSignal) {
    const { reviewId } = review.receipt
    const beforeSend = () => {
      signal.throwIfAborted()
      assertReview(s, review)
      s.sent = true
      clearTimeout(s.timer)
    }
    assertReview(s, review)
    const info = await checkWorkerKey(s.id, () => workerSystem.getWorkerSystemInfo(s.id, {}, onChannel(route, signal)))
    if (!info.reviewableLifecycleActions.includes(s.action) || info.attemptId !== route.info.attemptId || info.launchKind !== route.info.launchKind || info.sshManaged !== route.info.sshManaged
      || !info.build || !route.info.build || !equals(BuildInfoSchema, info.build, route.info.build)) {
      throw new Error(changed)
    }
    if (route.desktop) {
      if (deps.local.pending())
        throw new Error(changed)
      beforeSend()
      const stopped = await deps.local.stopReviewed({
        resetEpoch: route.desktop.resetEpoch,
        stopReview: { workerId: s.id, instanceId: route.desktop.instanceId, reviewId },
      })
      if (!stopped) {
        publish(s, 'unconfirmed', deps.local.error() || 'Check the Worker setting in Preferences → Desktop.')
        return
      }
      publish(s, 'result', 'Worker stopped. Run local Worker on this device is off for this account.')
      return
    }
    let outcome: Outcome
    if (route.ssh) {
      const { gateway, target } = route.ssh
      await checkHost(route.ssh, signal)
      await checkWorkerKey(s.id, async () => {
        requireMatchingPin(route.pin, await readWorkerKeyPin(s.id, { accountId: s.scope.storageAccount, signal }))
      })
      const response = await checkWorkerKey(gateway.id, () => workerSystem.applySshWorkerLifecycle(gateway.id, {
        target,
        reviewId,
        action: s.action,
        ...(s.stage?.build
          ? { refreshBuild: s.stage.build, stageId: s.stage.id }
          : {}),
      }, {
        ...onChannel(gateway, signal, beforeSend),
        waitWhileConnected: true,
      }))
      if (response.sshError) {
        reject(s, response.sshError)
        return
      }
      if (response.replacementAttemptId)
        s.replacement = response.replacementAttemptId
      outcome = response.outcome
    }
    else {
      const response = await checkWorkerKey(s.id, () => workerSystem.applyWorkerLifecycle(s.id, { reviewId }, {
        ...onChannel(route, signal, beforeSend),
        waitWhileConnected: true,
      }))
      outcome = response.outcome
    }
    if (!current(s) || !s.sent)
      return
    if (outcome === Outcome.STALE || outcome === Outcome.BUSY || outcome === Outcome.UNAVAILABLE) {
      void discard(s)
      publish(s, outcome === Outcome.STALE
        ? 'stale'
        : 'result', outcome === Outcome.STALE
        ? changed
        : 'The Worker refused the operation. No work stopped.')
      return
    }
    if (s.stage && (outcome === Outcome.ACCEPTED || outcome === Outcome.START_FAILED))
      s.stage.handedOff = true
    if (outcome === Outcome.START_FAILED) {
      publish(s, 'result', 'The Worker stopped. The replacement could not start. Check the remote logs before choosing Connect SSH.')
      return
    }
    if (s.action === Action.STOP) {
      if (route.ssh && outcome === Outcome.STOPPED) {
        publish(s, 'result', 'Worker stopped. Choose Connect SSH to resume automatic starts.')
      }
      else if (!route.ssh && outcome === Outcome.ACCEPTED) {
        await observeStop(s, route, signal)
      }
      else {
        publish(s, 'unconfirmed', 'Stop unconfirmed. Check the Worker on its host.')
      }
      return
    }
    if (outcome !== Outcome.ACCEPTED && outcome !== Outcome.UNCONFIRMED)
      throw new Error(changed)
    await observeReplacement(s, route, review, signal)
  }

  function watchPresence(s: Selection, route: Route, onChange: (hubOnline?: boolean, canConnect?: boolean) => void) {
    const dispose = createRoot((dispose) => {
      createComputed(() => {
        const hubOnline = deps.workers().find(worker => worker.id === s.id)?.online
        onChange(hubOnline, deps.online(s.id))
      })
      return dispose
    })
    const retire = () => onChange(deps.workers().find(worker => worker.id === s.id)?.online)
    route.channel.addEventListener('abort', retire, { once: true })
    return () => {
      dispose()
      route.channel.removeEventListener('abort', retire)
    }
  }

  async function observeStop(s: Selection, route: Route, signal: AbortSignal) {
    const accepted = 'Stop accepted. Check its status on the host to confirm shutdown.'
    publish(s, 'result', accepted)
    let stopWatch: (() => void) | undefined
    const presenceChange = new Promise<void>((resolve) => {
      stopWatch = watchPresence(s, route, (hubOnline) => {
        if (hubOnline === false)
          resolve()
      })
    })
    try {
      await waitWithAbort(presenceChange, signal)
      publish(s, 'result', `${accepted} The Worker went offline.`)
    }
    catch {
      // The host status remains the source of shutdown confirmation.
    }
    finally {
      stopWatch?.()
    }
  }

  function completeRestart(s: Selection, route: Route, review: WorkerLifecycleReview, fresh: Route | undefined) {
    if (!fresh || !current(s) || !route.channel.aborted || fresh.channel === route.channel || fresh.channel.aborted
      || !fresh.info.attemptId || fresh.info.attemptId === route.info.attemptId
      || fresh.info.restartOperationId !== review.receipt.operationId
      || (s.replacement && s.replacement !== fresh.info.attemptId)) {
      return false
    }
    if (s.stage)
      s.stage.handedOff = true
    deps.wake(s.id)
    publish(s, 'result', 'Worker restarted. The replacement reconnected with the same registration.')
    return true
  }

  async function observeReplacement(s: Selection, route: WorkerLifecycleTarget, review: WorkerLifecycleReview, signal: AbortSignal) {
    publish(s, 'waiting', 'Waiting for the replacement Worker to connect…')
    let notification = new AbortController()
    const stopWatch = watchPresence(s, route, () => notification.abort())
    try {
      while (current(s) && !signal.aborted) {
        notification = new AbortController()
        if (route.channel.aborted && owned(s.id, s.scope)) {
          const fresh = await inspect(s.id, s.scope, signal, route.pin).catch(() => undefined)
          if (completeRestart(s, route, review, fresh))
            return
        }
        await sleep(1000, AbortSignal.any([signal, notification.signal])).catch(() => signal.throwIfAborted())
      }
    }
    finally {
      stopWatch()
    }
    throw new Error(changed)
  }

  async function confirm() {
    const state = result()
    if (state?.phase !== 'review')
      return
    const s = state.selection
    if (s.sent || operations().has(s.id))
      return
    const { target, review } = s
    setOperations(previous => new Map(previous).set(s.id, s))
    publish(s, 'submitting', 'Checking the reviewed Worker before shutdown…')
    const deadline = new AbortController()
    const timeout = setTimeout(() => deadline.abort(), 4 * 60000)
    const signal = AbortSignal.any([deadline.signal, s.controller.signal, s.scope.signal])
    try {
      await submit(s, target, review, signal)
    }
    catch (error) {
      if (!s.sent) {
        reject(s, error)
      }
      else if (error instanceof ChannelError && error.source === 'rpc' && sshPreDispatchCodes.has(error.code) && target.ssh) {
        reject(s, error)
      }
      else if (current(s)) {
        if (s.action !== Action.STOP && !signal.aborted) {
          try {
            await observeReplacement(s, target, review, signal)
            return
          }
          catch {}
        }
        publish(s, 'unconfirmed', 'The result is unconfirmed. Check the Worker on its host before trying again. LeapMux will not repeat the request.')
      }
    }
    finally {
      clearTimeout(timeout)
      void discard(s)
      setOperations((previous) => {
        if (previous.get(s.id) !== s)
          return previous
        const next = new Map(previous)
        next.delete(s.id)
        return next
      })
    }
  }

  function dismiss() {
    const s = result()?.selection
    setResult(undefined)
    if (!s)
      return
    if (!s.sent || !operations().has(s.id))
      void abandon(s)
    queueMicrotask(() => s.focus()?.focus())
  }

  async function separate() {
    const state = result()
    const s = state?.selection
    if (state?.phase === 'worker-key' && s?.keyWorkerId && current(s) && owned(s.keyWorkerId, s.scope)) {
      dismiss()
      deps.verifyWorkerKey(s.keyWorkerId, s.scope)
      return
    }
    const ssh = s?.target?.ssh
    if (!s || !ssh || !validTarget(s))
      return
    if (state?.phase === 'auth') {
      dismiss()
      await deps.sshActions.onReconnect(ssh.entry)
    }
    else if (state?.phase === 'key') {
      try {
        const { result: key } = await workerSshHost.trustSshHostKey(ssh.gateway.id, { config: ssh.target.config!, trust: false }, onChannel(ssh.gateway, s.scope.signal))
        if (!key?.hostKey?.fingerprint || !validTarget(s))
          throw new Error(changed)
        const entry = ssh.entry
        if (!entry.host.status)
          throw new Error(changed)
        const host = create(SshHostSchema, {
          ...entry.host,
          status: { ...entry.host.status, hostKey: key.hostKey, errorCode: key.errorCode },
        })
        dismiss()
        deps.sshActions.onVerifyKey({ gatewayWorkerId: ssh.gateway.id, host })
      }
      catch {
        publish(s, 'result', 'Could not verify the SSH host key. Check the host separately.')
      }
    }
  }

  async function checkStatus() {
    const s = result()?.selection
    if (!s?.target || !current(s))
      return
    const fresh = await inspect(s.id, s.scope, s.scope.signal, s.target.pin).catch(() => undefined)
    if (!current(s))
      return
    if (s.action !== Action.STOP && s.review && completeRestart(s, s.target, s.review, fresh))
      return
    publish(s, 'unconfirmed', fresh ? 'The Worker is online. The requested result could not be verified.' : 'The Worker did not answer. Check its status on the host.')
  }

  function reset() {
    endObservation()
    const s = result()?.selection
    if (s)
      void abandon(s)
    for (const op of operations().values())
      void abandon(op)
    setOperations(new Map())
    notifications.abort()
    notifications = new AbortController()
    setResult(undefined)
  }

  function row(id: string, focus: Selection['focus']): WorkerLifecycleRow | undefined {
    const scope = deps.account()
    if (!owned(id, scope))
      return undefined
    return {
      observe: visible => observe(id, visible),
      availability: () => availability(id),
      open(verb) {
        if (owned(id, scope) && !availability(id)[verb]) {
          open(id, verb === 'stop'
            ? Action.STOP
            : Action.RESTART, focus)
        }
      },
    }
  }

  const inspectLaunch = async (id: string, signal: AbortSignal) => (await inspect(id, deps.account(), signal)).info
  return {
    row,
    availability,
    open,
    checkAgain,
    confirm,
    dismiss,
    result,
    reset,
    checkStatus,
    separate,
    inspectLaunch,
  }
}

export type WorkerLifecycleController = ReturnType<typeof createWorkerLifecycle>
