import type { GatewayCheck, GatewayGroup, GatewayResult, GatewayRoute } from './hermesGatewayRestart'
import type { AgentInputProcessRecovery, AgentRestartConfirmation } from '~/generated/proto/leapmux/v1/agent_pb'
import type { RenderedTab } from '~/lib/layout/project'
import type { LayoutState } from '~/lib/layout/state'
import type { WorkerTrustScope } from '~/lib/workerTrustScope'
import type { InputRecoveryActions, InputRecoveryTarget, RecoveryGuard } from '~/models/agentInputRecovery'
import type { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import type { AgentRestartAction, AgentTab } from '~/stores/tab.types'
import type { TabView } from '~/stores/tabView'
import { clone, equals } from '@bufbuild/protobuf'
import { batch, createComputed, createEffect, createMemo, createRoot, createSignal, onCleanup } from 'solid-js'
import { workerAgent } from '~/api/workerRpc'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { AgentProvider, AgentRestartConfirmationSchema, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ordinaryTabRecord } from '~/lib/layout/tabHierarchy'
import { mapWithConcurrency } from '~/lib/mapWithConcurrency'
import { optionalProp } from '~/lib/optionalProp'
import { inputRecoveryTargetKey, sameRecovery, validRecovery } from '~/models/agentInputRecovery'
import { isSubagentTab } from '~/stores/tab.helpers'
import { isAgentTab } from '~/stores/tab.types'
import { replacementFailure, REQUEST_CONCURRENCY } from './agentInputRecoveryOperations'
import { gatewayCurrent, groupGatewayReviews, restartGateway, reviewGateways } from './hermesGatewayRestart'

interface Dependencies {
  account: () => Pick<WorkerTrustScope, 'signal' | 'userId'>
  view: Pick<TabView, 'all' | 'getAgentTab'>
  layoutState: () => Pick<LayoutState, 'tabs'> | null | undefined
  renderedTabs: () => readonly RenderedTab[]
  writable: (workspaceId: string) => boolean
  online: (workerId: string) => boolean
  owned: (workerId: string, userId: string) => boolean
  blocked: (tab: AgentTab) => boolean
  focused: () => string | undefined
  startupBannerVisible: (id: string) => boolean
  reveal: (tab: AgentTab) => void
  workerName: (id: string) => string
  workspaceName: (id: string) => string
  queues: Pick<ReturnType<typeof createAgentInputQueueStore>, 'get'>
  recovery: InputRecoveryActions
}

interface Placement {
  agentId: string
  title: string
  workerId: string
  workerName: string
  workspaceId: string
  workspaceName: string
  tileId: string
  parent: string
}

type Intent = { kind: 'process', origin: Placement, provider: AgentProvider }
  | { kind: 'login', origin: Placement, proposal: InputRecoveryTarget, provider: AgentProvider }
  | { kind: 'gateway', origin: Placement | undefined, workerId: string, provider: AgentProvider.HERMES }

export type RestartScope = 'tab' | 'worker' | 'all'

interface AgentTarget {
  key: string
  placement: Placement
  snapshot: AgentRestartConfirmation
}

export type RestartTarget = GatewayGroup | (AgentTarget & (
  { kind: 'process' } | { kind: 'login', proposal: InputRecoveryTarget }
))

export interface RestartResult {
  target: RestartTarget
  status: GatewayResult['status'] | 'restarted' | 'recovered' | 'failed'
  message: string
  pausedChildIds?: readonly string[]
  identityPending?: boolean
  reviewAgain?: boolean
  observedStartupFailure?: { error: string | undefined }
}

interface Discovery {
  targets: readonly RestartTarget[]
  errors: readonly string[]
  checking: boolean
  incomplete: boolean
  unsupported?: boolean
}

const loading: Discovery = {
  targets: [],
  errors: [],
  checking: true,
  incomplete: false,
}

function validObservation(snapshot: AgentRestartConfirmation | undefined, id: string): snapshot is AgentRestartConfirmation {
  if (!snapshot || snapshot.agentId !== id || !snapshot.agentProvider || !AgentProvider[snapshot.agentProvider]
    || snapshot.agentProvider === AgentProvider.HERMES || snapshot.turnSequence < 0n) {
    return false
  }
  return snapshot.stopped
    ? !snapshot.processInstanceId && !snapshot.sessionLifetimeId && snapshot.outputGeneration >= 0n
    && !snapshot.turnActive && snapshot.turnSequence === 0n && !snapshot.promptPending && !snapshot.backgroundWork && !snapshot.otherWork
    : !!snapshot.processInstanceId && !!snapshot.sessionLifetimeId && snapshot.outputGeneration > 0n
}

function matchesLogin(snapshot: AgentRestartConfirmation, proposal: AgentInputProcessRecovery) {
  return !snapshot.stopped && snapshot.agentProvider === proposal.agentProvider
    && snapshot.processInstanceId === proposal.processInstanceId && snapshot.outputGeneration === proposal.outputGeneration
    && snapshot.agentSessionId === proposal.agentSessionId
}

export function targetTitle(target: RestartTarget) {
  return target.kind === 'gateway'
    ? target.primary.workerName
    : target.placement.title
}

function targetOrder(origin: string, a: Placement, b: Placement) {
  return Number(b.agentId === origin) - Number(a.agentId === origin)
    || a.workerName.localeCompare(b.workerName) || a.workerId.localeCompare(b.workerId)
    || a.workspaceName.localeCompare(b.workspaceName) || a.title.localeCompare(b.title)
    || a.agentId.localeCompare(b.agentId)
}

export type AgentRestart = ReturnType<typeof createAgentRestart>
export type RestartReview = NonNullable<ReturnType<AgentRestart['review']>>

export function createAgentRestart(deps: Dependencies) {
  const rendered = createMemo(() => new Map(deps.renderedTabs().map(tab => [tab.tabId, tab])))
  const [review, setReview] = createSignal<ReturnType<typeof openReview>>()
  const [running, setRunning] = createSignal<ReturnType<typeof openReview>>()
  const [claims, setClaims] = createSignal(new Set<string>())
  const [progress, setProgress] = createSignal<{ target: RestartTarget, index: number, total: number }>()
  let notice: (() => void) | undefined
  let sequence = 0
  const clearNotice = () => {
    notice?.()
    notice = undefined
  }
  const showWarningNotice = (...args: Parameters<typeof showWarnToast>) => {
    clearNotice()
    notice = showWarnToast(...args)
  }
  const currentAccount = (signal: AbortSignal) => !signal.aborted && !!deps.account().userId && deps.account().signal === signal
  const owner = (workerId: string) => {
    const { userId, signal } = deps.account()
    return !!userId && !signal.aborted && deps.owned(workerId, userId)
  }

  // A rendered tab can retain its previous tile during an unresolved move.
  // Require the view, the canonical placement and the projection to agree.
  function currentRestartPlacement(tab: AgentTab, expected?: Placement): Placement | undefined {
    const id = tab.id
    const record = deps.layoutState()?.tabs[id]
    const projected = rendered().get(id)
    const { workspaceId, tileId, workerId } = tab
    const parent = tab.parentTabId ?? ''
    if (!workerId || !workspaceId || !tileId || !ordinaryTabRecord(record) || !projected || projected.nativeRootAgentId
      || isSubagentTab(tab) || !deps.writable(workspaceId)) {
      return
    }
    for (const row of [record, projected]) {
      if (row.tabId !== id || row.tabType !== TabType.AGENT || row.workerId !== workerId
        || row.workspaceId !== workspaceId || row.tileId !== tileId || (row.parentTabId ?? '') !== parent) {
        return
      }
    }
    if (expected && (expected.agentId !== id || expected.tileId !== tileId || expected.parent !== parent
      || expected.workspaceId !== workspaceId || expected.workerId !== workerId)) {
      return
    }
    return expected ?? {
      agentId: id,
      tileId,
      workerId,
      workspaceId,
      parent,
      title: tab.title || id,
      workerName: deps.workerName(workerId) || workerId,
      workspaceName: deps.workspaceName(workspaceId) || workspaceId,
    }
  }

  const available = (placement: Placement, provider: AgentProvider, kind: Intent['kind'], sending = true) => {
    const tab = deps.view.getAgentTab(placement.agentId)
    if (!tab || !currentRestartPlacement(tab, placement) || !deps.online(placement.workerId)
      || (tab.agentProvider && tab.agentProvider !== provider)) {
      return false
    }
    if (kind === 'gateway' && !owner(placement.workerId))
      return false
    if (kind === 'process' && tab.supportsAgentRestart === false)
      return false
    return !sending || (!deps.blocked(tab) && tab.agentStatus !== AgentStatus.STARTING)
  }
  const promptVisible = () => {
    const id = deps.focused()
    const tab = id && deps.view.getAgentTab(id)
    return !!tab && tab.agentStatus === AgentStatus.STARTING && !!tab.startupPrompt
  }
  const busy = () => !!running() || !!review() || promptVisible()

  function actionFor(tab: AgentTab): AgentRestartAction | undefined {
    const provider = tab.agentProvider
    const signal = deps.account().signal
    const placement = currentRestartPlacement(tab)
    const kind = provider === AgentProvider.HERMES
      ? 'gateway'
      : 'process'
    if (!provider || !AgentProvider[provider] || !placement || !currentAccount(signal)
      || (kind === 'process' && !tab.supportsAgentRestart) || !available(placement, provider, kind, false)) {
      return
    }
    const disabled = () => {
      const fresh = deps.view.getAgentTab(placement.agentId)
      return busy() || !currentAccount(signal) || !available(placement, provider, kind)
        || fresh?.agentProvider !== provider || (kind === 'process' && !fresh.supportsAgentRestart)
    }
    return {
      agentId: tab.id,
      kind,
      label: kind === 'gateway'
        ? 'Restart Hermes Gateway…'
        : 'Restart Agent…',
      get disabled() { return disabled() },
      run() {
        if (disabled())
          return
        if (kind === 'gateway')
          requestGatewayRestart(placement.workerId, placement)
        else
          requestRestart(placement, provider)
      },
    }
  }

  function requestRestart(origin: Placement, provider: AgentProvider) {
    begin({ kind: 'process', origin, provider })
  }

  function captureLoginRecovery(id: string) {
    const signal = deps.account().signal
    const tab = deps.view.getAgentTab(id)
    const origin = tab && currentRestartPlacement(tab)
    if (!origin || !currentAccount(signal))
      return

    return (proposal: AgentInputProcessRecovery) => {
      if (!currentAccount(signal) || busy() || !validRecovery(proposal)
        || !sameRecovery(deps.queues.get(id)?.processRecovery, proposal)
        || !available(origin, proposal.agentProvider, 'login')) {
        return
      }
      try {
        begin({
          kind: 'login',
          origin,
          provider: proposal.agentProvider,
          proposal: deps.recovery.captureTarget(id, proposal),
        })
      }
      catch (error) {
        showWarningNotice('Could not open login recovery', error)
      }
    }
  }

  function requestLoginRecovery(id: string, proposal: AgentInputProcessRecovery) {
    captureLoginRecovery(id)?.(proposal)
  }

  function requestGatewayRestart(workerId: string, origin?: Placement) {
    if (owner(workerId) && deps.online(workerId)) {
      begin({
        kind: 'gateway',
        workerId,
        origin,
        provider: AgentProvider.HERMES,
      })
    }
  }

  function invokingControl(): Element | null {
    const active = document.activeElement
    const menu = active?.closest('[popover]')
    if (!menu)
      return active
    // The menu item becomes inert as the dialog opens. Keep the control
    // outside the popover that can receive focus after dismissal.
    return menu.closest('ot-dropdown')?.querySelector('[data-dropdown-trigger]')
      ?? menu.closest('[data-tab-id]')?.querySelector('[role="tab"]')
      ?? null
  }

  function begin(intent: Intent, trigger = invokingControl()) {
    if (busy() || !currentAccount(deps.account().signal))
      return
    clearNotice()
    const next = openReview(intent, trigger)
    setReview(next)
    if (review() === next)
      next.discover()
  }

  function openReview(intent: Intent, trigger: Element | null) {
    const { origin, kind, provider } = intent
    const signal = deps.account().signal
    const workerId = intent.kind === 'gateway'
      ? intent.workerId
      : intent.origin.workerId
    const workerName = deps.workerName(workerId) || workerId
    const providerName = agentProviderLabel(provider)
    const reads = new AbortController()
    const readSignal = AbortSignal.any([signal, reads.signal])
    const [scope, setScope] = createSignal<RestartScope>(kind === 'gateway'
      ? 'worker'
      : 'tab')
    const [excluded, setExcluded] = createSignal(new Set<string>())
    const [phase, setPhase] = createSignal<'review' | 'pending' | 'results'>('review')
    const [completed, setCompleted] = createSignal(0)
    const [results, setResults] = createSignal<readonly RestartResult[]>([])
    const [checks, setChecks] = createSignal({ tab: loading, worker: loading, all: loading })
    const [frozen, setFrozen] = createSignal<readonly RestartTarget[]>([])
    const [expired, setExpired] = createSignal(new Set<string>())
    const placements = new Map<string, Placement>()
    const unavailable = new Map<string, Set<string>>()
    const warnings = (id: string) => {
      let group = unavailable.get(id)
      if (!group) {
        group = new Set()
        unavailable.set(id, group)
      }
      return group
    }
    const issues = (id?: string) => id
      ? Array.from(unavailable.get(id) ?? [])
      : Array.from(unavailable.values()).flatMap(group => [...group])
    const known = new Set<string>()
    for (const tab of deps.view.all()) {
      if (!isAgentTab(tab) || isSubagentTab(tab) || !deps.writable(tab.workspaceId)
        || (tab.agentProvider && tab.agentProvider !== provider) || (kind === 'process' && tab.supportsAgentRestart === false)
        || !tab.workerId || (kind === 'gateway' && !owner(tab.workerId))) {
        continue
      }
      const placement = currentRestartPlacement(tab)
      if (!deps.online(tab.workerId)) {
        warnings(tab.workerId).add(`${deps.workerName(tab.workerId)} is offline and excluded.`)
      }
      else if (!placement || !available(placement, provider, kind)) {
        warnings(tab.workerId).add(`${tab.title || tab.id} is unavailable.`)
      }
      else {
        if (tab.agentProvider)
          known.add(tab.id)
        placements.set(tab.id, placement)
      }
    }
    const ordered = Array.from(placements.values()).sort((a, b) => targetOrder(origin?.agentId ?? '', a, b))
    const valid = (p: Placement, sending = true) => available(p, provider, kind, sending)
      && (!known.has(p.agentId) || deps.view.getAgentTab(p.agentId)?.agentProvider === provider)
    const live = () => currentAccount(signal)
    const originCurrent = () => live() && (origin
      ? valid(origin) && (kind !== 'process' || deps.view.getAgentTab(origin.agentId)?.supportsAgentRestart === true)
      : owner(workerId) && deps.online(workerId))
    && (intent.kind !== 'login' || sameRecovery(deps.queues.get(intent.origin.agentId)?.processRecovery, intent.proposal.recovery))
    const guard: RecoveryGuard = {
      signal,
      current(id, worker) {
        const placement = placements.get(id)
        return live() && !!placement && placement.workerId === worker && valid(placement, false)
      },
    }
    const check = (choice = scope()) => checks()[choice]
    const selected = () => phase() === 'review'
      ? check().targets.filter(target => !excluded().has(target.key))
      : frozen()
    // A listing can identify a tab without a local queue watch. Once a
    // watch changes, only the same live proposal can still authorize it.
    const loginWatches = new Map<string, ReturnType<typeof deps.queues.get>>()
    const loginChanged = (target: InputRecoveryTarget) => {
      const snapshot = deps.queues.get(target.agentId)
      const previous = loginWatches.get(target.agentId)
      return snapshot?.processRecovery
        ? !sameRecovery(snapshot.processRecovery, target.recovery)
        : !!previous?.processRecovery || previous?.revision !== snapshot?.revision
    }
    const stale = (target: RestartTarget) => target.kind === 'gateway'
      ? target.routes.some(route => expired().has(route.workerId)) || !gatewayCurrent(target)
      : !valid(target.placement) || (target.kind === 'login' && loginChanged(target.proposal))
    const canSubmit = () => phase() === 'review' && originCurrent() && !check().checking && !check().incomplete
      && selected().length > 0 && selected().every(target => !stale(target) && !claims().has(target.key))

    const model = {
      kind,
      providerName,
      origin,
      workerName,
      scope,
      chooseScope,
      toggle,
      excluded,
      check,
      selected,
      stale,
      canSubmit,
      phase,
      results,
      completed,
      submit,
      discover,
      cancel,
      recheck,
      originCurrent,
      live,
      dispose: () => reads.abort(),
    }

    function chooseScope(choice: RestartScope) {
      if (phase() !== 'review' || choice === scope() || (kind === 'gateway' && choice === 'tab'))
        return
      batch(() => {
        setScope(choice)
        setExcluded(new Set<string>())
      })
    }

    function toggle(key: string) {
      if (phase() !== 'review' || scope() === 'tab' || (kind === 'gateway' && scope() === 'worker'))
        return
      const next = new Set(excluded())
      if (!next.delete(key))
        next.add(key)
      setExcluded(next)
    }

    function discoverServices() {
      const routes = new Map<string, Placement[]>([
        [workerId, []],
      ])
      for (const p of ordered) {
        const group = routes.get(p.workerId) ?? []
        group.push(p)
        routes.set(p.workerId, group)
      }
      const labels = new Map<string, number>()
      for (const id of routes.keys()) {
        const label = deps.workerName(id) || id
        labels.set(label, (labels.get(label) ?? 0) + 1)
      }
      const routeLabel = (id: string) => {
        const label = deps.workerName(id) || id
        return labels.get(label) === 1
          ? label
          : `${label} (${id})`
      }
      const requests = Array.from(routes, ([id, group]): GatewayRoute => ({
        workerId: id,
        workerName: routeLabel(id),
        candidates: new Map(group.map(p => [p.agentId, p.title])),
        originAgentId: id === workerId
          ? origin?.agentId ?? ''
          : '',
        workerShortcut: id === workerId && !origin,
        current: () => live() && owner(id) && deps.online(id) && group.every(p => valid(p)),
      }))
      const replies: GatewayCheck[] = []
      void reviewGateways(requests, readSignal, (reply) => {
        replies.push(reply)
        const route = reply.verified
        if (route) {
          const invalidate = () => setExpired(previous => new Set(previous).add(route.workerId))
          const timer = setTimeout(invalidate, Math.max(0, route.expires - Date.now()))
          route.channel.addEventListener('abort', invalidate, { once: true, signal: readSignal })
          readSignal.addEventListener('abort', () => clearTimeout(timer), { once: true })
        }
        const services = (all: boolean): Discovery => {
          const { groups, errors } = groupGatewayReviews(replies, workerId, all)
          return {
            targets: groups,
            incomplete: false,
            unsupported: !all && replies.some(reply => reply.route.workerId === workerId && reply.unsupported),
            checking: all
              ? replies.length !== routes.size
              : !replies.some(r => r.route.workerId === workerId),
            errors: [
              ...errors,
              ...issues(all ? undefined : workerId),
            ],
          }
        }
        setChecks({
          worker: services(false),
          all: services(true),
          tab: loading,
        })
      })
    }

    const inspect = async (p: Placement, lifetime: AbortSignal) => {
      const assertBeforeSend = () => {
        if (lifetime.aborted || !live() || !valid(p))
          throw new Error('The tab changed.')
      }
      assertBeforeSend()
      const response = await workerAgent.inspectAgentRestart(p.workerId, { agentId: p.agentId }, {
        signal: lifetime,
        assertBeforeSend,
        retryUnavailable: false,
      })
      assertBeforeSend()
      if (!validObservation(response.snapshot, p.agentId))
        throw new Error('The Worker returned an incomplete restart check.')
      const snapshot = clone(AgentRestartConfirmationSchema, response.snapshot)
      return { snapshot, title: response.title || p.title }
    }

    async function discoverAgents() {
      if (!origin || intent.kind === 'gateway')
        return
      const pending = new Set(ordered)
      const found = new Map<string, RestartTarget>()
      const proposals = new Map<string, InputRecoveryTarget>()
      const workers = new Set(ordered.map(p => p.workerId))
      const listing = new Set(kind === 'login'
        ? workers
        : [])
      const refresh = () => {
        if (readSignal.aborted)
          return
        const targets = ordered.flatMap(p => found.get(p.agentId) ?? [])
        const local = targets.filter(t => t.kind !== 'gateway' && t.placement.workerId === workerId)
        const first = local.filter(t => t.kind !== 'gateway' && t.placement.agentId === origin.agentId)
        const checking = Array.from(pending)
        setChecks({
          tab: {
            targets: first,
            checking: checking.some(p => p.agentId === origin.agentId),
            errors: first.length
              ? []
              : issues(workerId),
            incomplete: false,
          },
          worker: {
            targets: local,
            checking: listing.has(workerId) || checking.some(p => p.workerId === workerId),
            errors: issues(workerId),
            incomplete: kind === 'login' && unavailable.has(workerId),
          },
          all: {
            targets,
            checking: listing.size > 0 || pending.size > 0,
            errors: issues(),
            incomplete: kind === 'login' && unavailable.size > 0,
          },
        })
      }
      const read = async (p: Placement) => {
        try {
          const { snapshot, title } = await inspect(p, readSignal)
          const target = {
            placement: { ...p, title },
            snapshot,
            key: inputRecoveryTargetKey(p),
          }
          if (kind === 'login') {
            const proposal = proposals.get(p.agentId)
            if (!proposal || loginChanged(proposal) || !matchesLogin(snapshot, proposal.recovery))
              throw new Error('The login issue changed.')
            found.set(p.agentId, { ...target, kind, proposal })
          }
          else if (snapshot.agentProvider === provider) {
            found.set(p.agentId, { ...target, kind: 'process' })
          }
        }
        catch {
          warnings(p.workerId).add(`Could not check ${p.title} on ${p.workerName}.`)
        }
        finally {
          pending.delete(p)
          refresh()
        }
      }
      if (intent.kind === 'process') {
        await mapWithConcurrency(ordered, REQUEST_CONCURRENCY, read)
        refresh()
        return
      }
      // A Worker listing and its activity checks share a slot. The origin
      // uses the first slot so narrower scopes can finish independently.
      const proposal = intent.proposal
      for (const p of ordered)
        loginWatches.set(p.agentId, deps.queues.get(p.agentId))
      await mapWithConcurrency([...workers], REQUEST_CONCURRENCY, async (id) => {
        const local = ordered.filter(p => p.workerId === id)
        try {
          const listing = await deps.recovery.discoverTargets(proposal, local, { ...guard, signal: readSignal })
          if (readSignal.aborted)
            return
          if (listing.originChanged) {
            cancelWithWarning('The login issue changed. Check the current queue.')
            return
          }
          if (listing.failures.length)
            throw new Error('Worker unavailable.')
          for (const target of listing.targets) {
            if (target.workerId === id)
              proposals.set(target.agentId, target)
          }
        }
        catch {
          warnings(id).add(`Could not check ${deps.workerName(id)}.`)
          if (id === workerId)
            proposals.set(proposal.agentId, proposal)
        }
        listing.delete(id)
        for (const placement of local) {
          if (!proposals.has(placement.agentId))
            pending.delete(placement)
        }
        refresh()
        for (const placement of local) {
          if (!readSignal.aborted && proposals.has(placement.agentId))
            await read(placement)
        }
      })
      refresh()
    }

    function discover(): void {
      if (kind === 'gateway') {
        discoverServices()
      }
      else {
        void discoverAgents().catch(() => {
          if (!readSignal.aborted)
            cancelWithWarning('Could not check the affected tabs.')
        })
      }
    }

    function restoreFocus() {
      queueMicrotask(() => {
        if (!live() || review() || promptVisible() || document.querySelector('dialog[open]'))
          return
        const fallback = document.querySelector<HTMLElement>('[role="tab"][aria-selected="true"], [contenteditable="true"]')
        const control = trigger instanceof HTMLElement && trigger.isConnected && !trigger.matches(':disabled') && !trigger.closest('[inert], [popover]')
          ? trigger
          : fallback
        control?.focus({ preventScroll: true })
      })
    }

    function cancel(): void {
      if (review() !== model || (phase() === 'pending' && kind === 'login'))
        return
      reads.abort()
      setReview(undefined)
      restoreFocus()
    }

    function cancelWithWarning(message: string) {
      if (review() !== model)
        return
      cancel()
      if (!review() && live())
        showWarningNotice(message)
    }

    function recheck(): void {
      if (review() !== model || phase() !== 'review' || !originCurrent())
        return
      cancel()
      begin(intent, trigger)
    }

    const changed = (target: RestartTarget, reviewAgain = false): RestartResult => ({
      target,
      status: 'skipped',
      message: 'The tab changed. Review this tab again.',
      reviewAgain,
    })
    const uncertain = (target: RestartTarget): RestartResult => ({
      target,
      status: 'unconfirmed',
      message: target.kind === 'gateway'
        ? `Check ${target.primary.workerName}. Restart may still happen.`
        : `Check ${target.placement.title} on ${target.placement.workerName} before trying again.`,
    })

    async function restartProcess(target: AgentTarget & { kind: 'process' }): Promise<RestartResult> {
      const { placement, snapshot } = target
      const { agentId, workerId } = placement
      if (!valid(placement) || !live())
        return changed(target)
      const tab = deps.view.getAgentTab(agentId)
      const hydrated = tab?.agentProvider && tab.supportsAgentRestart
      if (!hydrated) {
        try {
          const fresh = await inspect(placement, signal)
          if (!equals(AgentRestartConfirmationSchema, fresh.snapshot, snapshot))
            return changed(target)
        }
        catch {
          return changed(target)
        }
      }
      let localRefusal = false
      let sendAccepted = false
      let priorFailure: RestartResult['observedStartupFailure']
      let sawStarting = false
      let disposeStatusObserver: (() => void) | undefined
      const assertCurrent = () => {
        const current = deps.view.getAgentTab(agentId)
        if (!live() || !valid(placement) || (hydrated && (!current?.supportsAgentRestart || current.agentProvider !== provider))) {
          localRefusal = true
          throw new Error('The tab changed.')
        }
        return current
      }
      try {
        assertCurrent()
        const reply = await workerAgent.restartAgent(workerId, { agentId, approval: snapshot }, {
          waitWhileConnected: true,
          retryUnavailable: false,
          signal,
          assertBeforeSend() {
            const current = assertCurrent()
            if (!sendAccepted && current?.agentStatus === AgentStatus.STARTUP_FAILED) {
              priorFailure = { error: current.startupError }
              // A retry can fail with the same error after publishing STARTING.
              disposeStatusObserver = createRoot((dispose) => {
                createComputed(() => {
                  if (deps.view.getAgentTab(agentId)?.agentStatus === AgentStatus.STARTING)
                    sawStarting = true
                })
                return dispose
              })
            }
            sendAccepted = true
          },
        })
        if (reply.result.case === 'confirmationRequired') {
          const challenge = reply.result.value
          if (!validObservation(challenge, agentId) || challenge.agentProvider !== provider || challenge.stopped
            || !(challenge.turnActive || challenge.promptPending || challenge.backgroundWork || challenge.otherWork)
            || reply.identityPending || reply.pausedChildIds.length) {
            return uncertain(target)
          }
          return changed(target)
        }
        if (reply.result.case !== 'restarted' || reply.result.value.status !== AgentStatus.ACTIVE
          || reply.result.value.agentProvider !== provider || (reply.identityPending && provider !== AgentProvider.CLAUDE_CODE)
          || reply.pausedChildIds.some((id, index, ids) => !id || id === agentId || (index > 0 && id <= ids[index - 1]!))) {
          return uncertain(target)
        }
        const children = reply.pausedChildIds.map((id) => {
          const title = deps.view.getAgentTab(id)?.title
          return title
            ? `${title} (${id})`
            : `child ${id}`
        })
        const message = [
          children.length && `Child input remains paused. Check ${children.join(', ')} before resuming.`,
          reply.identityPending && 'The next message will verify the saved session.',
        ].filter(Boolean).join(' ')
        return {
          target,
          status: 'restarted',
          message,
          pausedChildIds: [...reply.pausedChildIds],
          identityPending: reply.identityPending,
        }
      }
      catch (error) {
        if (localRefusal)
          return changed(target)
        if (!sendAccepted)
          return { target, status: 'refused', message: 'Could not reach the Worker. No restart request was sent.' }
        const status = replacementFailure(error)
        if (status === 'skipped')
          return changed(target, true)
        if (status === 'login')
          return { target, status: 'failed', message: await deps.recovery.reconcileLogin(placement, guard) }
        if (status === 'unconfirmed')
          return uncertain(target)
        const current = deps.view.getAgentTab(agentId)
        const observedStartupFailure = status === 'failed' && current?.agentStatus === AgentStatus.STARTUP_FAILED
          && valid(placement, false) && (!priorFailure || sawStarting || current.startupError !== priorFailure.error)
          ? { error: current.startupError }
          : undefined
        return {
          target,
          status,
          message: error instanceof Error
            ? error.message
            : 'Check the startup error and the queue.',
          ...optionalProp('observedStartupFailure', observedStartupFailure),
        }
      }
      finally {
        disposeStatusObserver?.()
      }
    }

    async function execute(approved: readonly RestartTarget[]): Promise<RestartResult[]> {
      if (kind === 'login') {
        const proposals = approved.flatMap(target => target.kind === 'login'
          ? [target.proposal]
          : [])
        const byKey = new Map(approved.map(target => [target.key, target]))
        const outcomes = new Map<string, RestartResult>()
        const record = (result: Awaited<ReturnType<InputRecoveryActions['recoverTargets']>>[number]) => {
          const key = inputRecoveryTargetKey(result.target)
          const target = byKey.get(key)
          if (!target || target.kind !== 'login' || !sameRecovery(target.proposal.recovery, result.target.recovery))
            return
          outcomes.set(key, {
            target,
            status: result.status,
            message: result.status === 'recovered'
              ? ''
              : result.message,
          })
          setCompleted(outcomes.size)
        }
        try {
          const replies = await deps.recovery.recoverTargets(proposals, {
            signal,
            current: guard.current,
            canSend: id => valid(placements.get(id)!),
          }, record)
          replies.forEach(record)
        }
        catch {
          // Keep completed results. Every missing response remains unconfirmed.
        }
        return approved.map(target => outcomes.get(target.key) ?? uncertain(target))
      }
      const rows: RestartResult[] = []
      let stop = false
      for (const target of approved) {
        if (!live() || running() !== model)
          break
        if (stop) {
          rows.push({ target, status: 'not attempted', message: 'The previous restart could still be running.' })
          continue
        }
        setProgress({ target, index: rows.length + 1, total: approved.length })
        const result = target.kind === 'gateway'
          ? {
              target,
              ...await restartGateway(target, signal),
            }
          : target.kind === 'process'
            ? await restartProcess(target)
            : uncertain(target)
        rows.push(result)
        setCompleted(rows.length)
        stop = result.status === 'unconfirmed'
      }
      return rows
    }

    function report(rows: readonly RestartResult[]) {
      if (review() === model || !live() || !rows.length)
        return
      clearNotice()
      const first = rows[0]!
      if (scope() !== 'tab' || rows.length > 1) {
        const totals = new Map<string, number>()
        for (const { status } of rows)
          totals.set(status, (totals.get(status) ?? 0) + 1)
        const summary = [...totals].map(([status, count]) => `${count} ${status}`).join(', ')
        const batchId = ++sequence
        notice = showInfoToast(`Batch ${batchId} · ${summary}`, {
          label: 'View Results',
          run: () => {
            if (batchId === sequence && live() && !busy()) {
              clearNotice()
              setReview(model)
            }
          },
        }, { durationMs: 0 })
        return
      }
      const title = targetTitle(first.target)
      if (first.status === 'restarted') {
        notice = showInfoToast(`Restarted ${title}. ${first.message}`.trim())
      }
      else if (first.reviewAgain && origin) {
        notice = showInfoToast(`${title} changed. The tab was not restarted.`, {
          label: 'Review Again',
          run: () => {
            const tab = deps.view.getAgentTab(origin.agentId)
            if (tab && live() && valid(origin))
              actionFor(tab)?.run()
          },
        })
      }
      else {
        const current = origin && deps.view.getAgentTab(origin.agentId)
        if (first.observedStartupFailure && current?.agentStatus === AgentStatus.STARTUP_FAILED
          && current.startupError === first.observedStartupFailure.error && deps.startupBannerVisible(current.id)) {
          return
        }
        notice = showWarnToast(first.status === 'unconfirmed'
          ? first.message
          : `Could not restart ${title}. ${first.message}`)
      }
    }

    async function submit(): Promise<void> {
      if (review() !== model || running() || !canSubmit())
        return
      const approved = selected()
      reads.abort()
      batch(() => {
        setClaims(new Set(approved.map(target => target.key)))
        setFrozen(approved)
        setPhase('pending')
        setRunning(model)
        if (kind === 'process')
          setReview(undefined)
      })
      if (kind === 'process')
        restoreFocus()
      try {
        const rows = await execute(approved)
        if (running() !== model || !live())
          return
        setResults(rows)
        setPhase('results')
        setProgress(undefined)
        report(rows)
      }
      finally {
        if (running() === model) {
          setProgress(undefined)
          setRunning(undefined)
          setClaims(new Set<string>())
        }
      }
    }

    return model
  }

  function reset() {
    sequence++
    review()?.dispose()
    setReview(undefined)
    setRunning(undefined)
    setProgress(undefined)
    setClaims(new Set<string>())
    clearNotice()
  }

  createEffect(() => {
    const active = review()
    if ((active && !active.live()) || (running() && !running()!.live())) {
      reset()
      return
    }
    if (active?.phase() === 'review' && (!active.originCurrent() || promptVisible()))
      active.cancel()
  })

  // Keep the same announcement and focused action while unrelated tabs update.
  const visibleProgress = createMemo(() => {
    const step = progress()
    if (!step || review() || !running()?.live())
      return
    const target = step.target
    const tab = target.kind !== 'gateway' && deps.view.getAgentTab(target.placement.agentId)
    const starting = tab && tab.agentStatus === AgentStatus.STARTING
    const promptId = starting && tab.workerId === target.placement.workerId && deps.online(tab.workerId)
      ? tab.startupPrompt?.promptId
      : undefined
    if (starting && (deps.startupBannerVisible(tab.id) || (promptId && deps.focused() === tab.id && deps.writable(tab.workspaceId))))
      return
    return { step, promptId }
  }, undefined, {
    equals: (a, b) => a?.step === b?.step && a?.promptId === b?.promptId,
  })

  createEffect(() => {
    const visible = visibleProgress()
    if (!visible)
      return
    const { step, promptId } = visible
    const { target, index, total } = step
    const action = promptId && target.kind !== 'gateway'
      ? {
          label: 'Review instructions',
          run() {
            const { agentId, workerId } = target.placement
            const fresh = deps.view.getAgentTab(agentId)
            if (step === progress() && running()?.live() && fresh?.workerId === workerId
              && fresh.agentStatus === AgentStatus.STARTING && fresh.startupPrompt?.promptId === promptId
              && deps.online(workerId) && deps.writable(fresh.workspaceId)) {
              deps.reveal(fresh)
            }
          },
        }
      : undefined
    const prefix = total > 1
      ? `${index} of ${total} · `
      : ''
    const dispose = showInfoToast(`Restarting ${prefix}${targetTitle(target)}…`, action, { durationMs: 0 })
    onCleanup(() => dispose?.())
  })

  return {
    review,
    actionFor,
    requestLoginRecovery,
    captureLoginRecovery,
    requestGatewayRestart,
    reset,
  }
}
