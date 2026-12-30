import type { createRepoGitStore } from './repoGit.store'
import type { DiscoverCheckoutRoots } from '~/lib/checkoutDiscovery'
import type { LayoutCommandOutcome } from '~/lib/layout'
import { create } from '@bufbuild/protobuf'
import { batch, createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { workerPrivate } from '~/api/workerRpc'
import { MAX_ARTIFACT_BATCH } from '~/generated/contracts/artifacts'
import {
  AddCheckoutPinCommandSchema,
  LayoutCommandSchema,
  RemoveCheckoutPinCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { CheckoutPinState } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { createCheckoutDiscovery } from '~/lib/checkoutDiscovery'
import { createStableContext } from '~/lib/createStableContext'
import { getLayoutBridge } from '~/lib/layout'
import { generateId } from '~/lib/sync/id'
import { repoKey } from './repoGit'

const GENERATED_PIN_ID_RE = /^[A-Z0-9]{48}$/i
function validPinId(pinId: string): boolean {
  return GENERATED_PIN_ID_RE.test(pinId)
}

export interface ResolvedPin {
  workerId: string
  pinId: string
  path: string
  state: 'ready' | 'missing' | 'replaced' | 'offline' | 'inaccessible' | 'unknown' | 'loading'
  /** The Worker confirmed the kind of this path before disconnecting. */
  classified?: boolean
  mismatch?: string
  gitToplevel?: string
  repoLabel?: string
  repoRoot?: string
  originUrl?: string
  repositoryKey?: string
  branchName?: string
  isWorktree?: boolean
}

interface PinOptions {
  online: (workerId: string) => boolean
  inspectable?: (workspaceId: string) => boolean
  selectWorkspace?: (workspaceId: string) => void
  visible: (workspaceId: string) => boolean
  repoGit: ReturnType<typeof createRepoGitStore>
  discoverCheckouts?: DiscoverCheckoutRoots
  retryablePinEdits: () => readonly { idempotencyKey: string, workspaceId: string }[]
  retryPinEdit: (id: string) => Promise<LayoutCommandOutcome>
}

export type PinEditResult = { kind: 'committed', pinId: string } | { kind: 'unknown', batchId: string, pinId: string } | { kind: 'cancelled' }

function unavailable(state: CheckoutPinState): ResolvedPin['state'] {
  switch (state) {
    case CheckoutPinState.MISSING: return 'missing'
    case CheckoutPinState.REPLACED: return 'replaced'
    case CheckoutPinState.INACCESSIBLE: return 'inaccessible'
    default: return 'unknown'
  }
}

export function createCheckoutPinsStore(opts: PinOptions) {
  const localDiscovery = createCheckoutDiscovery()
  const discover = opts.discoverCheckouts ?? localDiscovery.read
  const [cache, setCache] = createSignal(new Map<string, ResolvedPin>())
  const [disconnectedWorkers, setDisconnectedWorkers] = createSignal(new Set<string>())
  const [resolving, setResolving] = createSignal(new Set<string>())
  const [inspection, setInspection] = createSignal<{ workspaceId: string, pinId: string }>()
  const [foreground, setForeground] = createSignal(!document.hidden)
  const tokens = new Map<string, object>()
  const inflight = new Map<string, Promise<void>>()
  let controller = new AbortController()
  let previous = new Set<string>()
  let wasForeground = foreground()
  // A local add can still be refused. Only the Hub can make the location
  // available to a launcher or a last-tab review.
  const confirmed = () => getLayoutBridge()?.confirmedState()
  const membership = createMemo(() => {
    const result = new Map<string, { workspaceId: string, workerId: string }>()
    const state = confirmed()
    for (const [workspaceId, ws] of Object.entries(state?.workspaces ?? {})) {
      for (const pin of ws.pins)
        result.set(pin.pinId, { workspaceId, workerId: pin.workerId })
    }
    return result
  })
  const byWorkspace = createMemo(() => {
    const grouped = new Map<string, { pinId: string, workerId: string }[]>()
    for (const [pinId, member] of membership()) {
      const list = grouped.get(member.workspaceId)
      if (list) {
        list.push({ pinId, workerId: member.workerId })
      }
      else {
        grouped.set(member.workspaceId, [
          { pinId, workerId: member.workerId },
        ])
      }
    }
    return grouped
  })
  const canResolvePins = (workerId: string) => opts.online(workerId) && !disconnectedWorkers().has(workerId)
  function stateOf(id: string): ResolvedPin['state'] | undefined {
    const workerId = membership().get(id)?.workerId
    if (!workerId)
      return undefined
    if (!canResolvePins(workerId))
      return 'offline'
    const found = cache().get(id)
    return found?.workerId === workerId
      ? found.state
      : 'loading'
  }
  function addResolving(ids: readonly string[]) {
    if (!ids.length)
      return
    setResolving((old) => {
      let next: Set<string> | undefined
      for (const id of ids) {
        if (!old.has(id)) {
          next ??= new Set(old)
          next.add(id)
        }
      }
      return next ?? old
    })
  }
  function removeResolving(ids: readonly string[]) {
    if (!ids.length)
      return
    setResolving((old) => {
      let next: Set<string> | undefined
      for (const id of ids) {
        if (old.has(id)) {
          next ??= new Set(old)
          next.delete(id)
        }
      }
      return next ?? old
    })
  }
  function cancelInflight(ids: readonly string[]) {
    if (!ids.length)
      return
    for (const id of ids) {
      tokens.delete(id)
      inflight.delete(id)
    }
    removeResolving(ids)
  }
  function finishToken(ids: readonly string[], token: object) {
    const finished: string[] = []
    for (const id of ids) {
      if (tokens.get(id) === token) {
        tokens.delete(id)
        inflight.delete(id)
        finished.push(id)
      }
    }
    removeResolving(finished)
  }
  const forWorkspace = (workspaceId: string) => {
    const members = byWorkspace().get(workspaceId)
    if (!members)
      return []
    const currentCache = cache()
    const result: ResolvedPin[] = []
    for (const { pinId, workerId } of members) {
      const pin = currentCache.get(pinId)
      const known = pin?.workerId === workerId
        ? pin
        : {
            pinId,
            workerId,
            path: '',
            state: 'loading' as const,
          }
      result.push(canResolvePins(workerId)
        ? known
        : { ...known, state: 'offline' })
    }
    return result
  }
  function captureAccount() {
    const signal = controller.signal
    return () => !signal.aborted
  }

  function clearAccount() {
    controller.abort()
    localDiscovery.clear()
    controller = new AbortController()
    tokens.clear()
    inflight.clear()
    previous.clear()
    batch(() => {
      setInspection(undefined)
      setCache(new Map())
      setDisconnectedWorkers(new Set<string>())
      setResolving(new Set<string>())
    })
  }
  onCleanup(clearAccount)

  function invalidatePins(ids: readonly string[]) {
    if (!ids.length)
      return
    batch(() => {
      cancelInflight(ids)
      setCache((old) => {
        let next: Map<string, ResolvedPin> | undefined
        for (const pinId of ids) {
          const known = old.get(pinId)
          if (known && known.state !== 'loading') {
            next ??= new Map(old)
            // Preserve last-known location metadata across offline and reconnect
            // retries so sidebar labels stay stable while pins re-verify.
            next.set(pinId, {
              ...known,
              state: 'loading',
            })
          }
        }
        return next ?? old
      })
    })
  }

  async function resolvePins(ids: readonly string[], fresh = false) {
    const signal = controller.signal
    const groups = new Map<string, string[]>()
    const accepted: string[] = []
    const token = {}
    for (const id of new Set(ids)) {
      const member = membership().get(id)
      if (!member || !canResolvePins(member.workerId))
        continue
      tokens.set(id, token)
      accepted.push(id)
      const group = groups.get(member.workerId)
      if (group)
        group.push(id)
      else
        groups.set(member.workerId, [id])
    }
    if (!accepted.length)
      return
    addResolving(accepted)
    const workerPromises = Array.from(groups, ([workerId, group]) => {
      const run = (async () => {
        const current = (id: string) => !signal.aborted && tokens.get(id) === token && membership().get(id)?.workerId === workerId && canResolvePins(workerId)
        try {
          for (let start = 0; start < group.length && !signal.aborted; start += MAX_ARTIFACT_BATCH) {
            const pinIds = group.slice(start, start + MAX_ARTIFACT_BATCH).filter(current)
            if (!pinIds.length)
              continue
            const response = await workerPrivate.resolveCheckoutPins(workerId, { pinIds }, { signal }).catch(() => undefined)
            const locations = new Map(response?.locations.map(loc => [loc.pinId, loc]))
            const paths = pinIds.flatMap((pinId) => {
              const loc = locations.get(pinId)
              return current(pinId) && loc?.state === CheckoutPinState.READY && loc.path && !loc.git ? [loc.path] : []
            })
            const roots = paths.length
              ? await discover(workerId, paths, signal, fresh).catch(() => new Map<string, string>())
              : new Map<string, string>()
            const rows = pinIds.map((pinId): ResolvedPin => {
              const loc = locations.get(pinId)
              const known = cache().get(pinId)
              const path = loc?.path || known?.path || ''
              const base = { workerId, pinId, path }
              if (!current(pinId) || loc?.state !== CheckoutPinState.READY || !loc.path) {
                const state = unavailable(loc?.state ?? CheckoutPinState.UNKNOWN)
                if (state === 'unknown' && known?.workerId === workerId)
                  return { ...known, path, state }
                return {
                  ...base,
                  state,
                  ...(state === 'replaced' && loc?.mismatch
                    ? { mismatch: loc.mismatch }
                    : {}),
                }
              }
              const git = loc.git
              const root = git ? path : roots.get(path)
              if (root === undefined || (root && root !== path)) {
                if (known?.workerId === workerId)
                  return { ...known, path, state: 'unknown' }
                return { ...base, state: 'unknown' }
              }
              if (!root)
                return { ...base, state: 'ready', classified: true }
              return {
                ...base,
                state: 'ready',
                classified: true,
                gitToplevel: root,
                ...(git && {
                  repoRoot: git.repoRoot,
                  originUrl: git.originUrl,
                  repositoryKey: git.repositoryKey,
                  branchName: git.branchName,
                  isWorktree: git.isWorktree,
                  repoLabel: git.repoLabel,
                }),
              }
            })
            batch(() => {
              setCache((old) => {
                let next: Map<string, ResolvedPin> | undefined
                for (const row of rows) {
                  if (current(row.pinId)) {
                    next ??= new Map(old)
                    next.set(row.pinId, row)
                  }
                }
                return next ?? old
              })
              finishToken(pinIds, token)
            })
          }
        }
        finally {
          finishToken(group, token)
        }
      })()
      for (const id of group) {
        if (tokens.get(id) === token)
          inflight.set(id, run)
      }
      return run
    })
    await Promise.all(workerPromises)
  }

  function ensureResolved(id: string): Promise<void> {
    const state = stateOf(id)
    if (state === 'ready' || state === undefined || state === 'offline')
      return Promise.resolve()
    const existing = inflight.get(id)
    if (existing)
      return existing
    if (state === 'loading' || state === 'unknown')
      return resolvePins([id], true)
    return Promise.resolve()
  }

  createEffect(() => {
    const live = membership()
    const isForeground = foreground()
    const resumedForeground = isForeground && !wasForeground
    wasForeground = isForeground
    const visible = new Set<string>()
    const offline: string[] = []
    for (const [id, member] of live) {
      const online = opts.online(member.workerId)
      if (!online)
        offline.push(id)
      if (online && opts.visible(member.workspaceId))
        visible.add(id)
    }
    const added = isForeground
      ? [...visible].filter(id => !previous.has(id))
      : []
    const leftVisible: string[] = []
    if (isForeground) {
      for (const id of previous) {
        if (!visible.has(id))
          leftVisible.push(id)
      }
      previous = visible
    }
    else {
      for (const id of previous) {
        if (!visible.has(id)) {
          previous.delete(id)
          leftVisible.push(id)
        }
      }
    }
    untrack(() => {
      if (leftVisible.length)
        cancelInflight(leftVisible)
      if (offline.length)
        invalidatePins(offline)
      const removedTokens = [
        ...tokens.keys(),
      ].filter(id => !live.has(id))
      if (removedTokens.length)
        cancelInflight(removedTokens)
      const stale = [
        ...cache().keys(),
      ].filter(id => !live.has(id))
      if (stale.length) {
        const next = new Map(cache())
        for (const id of stale)
          next.delete(id)
        setCache(next)
      }
      const addedSet = new Set(added)
      const retryUnknown = resumedForeground
        ? [...visible].filter((id) => {
            if (addedSet.has(id))
              return false
            const cached = cache().get(id)
            return cached?.state === 'unknown' || (cached?.state === 'loading' && !inflight.has(id))
          })
        : []
      const toResolve = [
        ...added,
        ...retryUnknown,
      ]
      if (toResolve.length)
        void resolvePins(toResolve)
    })
  })
  const visibility = () => setForeground(!document.hidden)
  document.addEventListener('visibilitychange', visibility)
  onCleanup(() => document.removeEventListener('visibilitychange', visibility))

  function pinIdsForWorker(workerId: string) {
    return Array.from(membership()).filter(([, member]) => member.workerId === workerId).map(([id]) => id)
  }

  function disconnectWorker(workerId: string) {
    batch(() => {
      setDisconnectedWorkers(ids => ids.has(workerId)
        ? ids
        : new Set(ids).add(workerId))
      invalidatePins(pinIdsForWorker(workerId))
    })
  }

  function reconnectWorker(workerId: string) {
    batch(() => {
      setDisconnectedWorkers((ids) => {
        if (!ids.has(workerId))
          return ids
        const next = new Set(ids)
        next.delete(workerId)
        return next
      })
      refreshWorker(workerId)
    })
  }

  function refreshWorker(workerId: string) {
    const ids = pinIdsForWorker(workerId)
    batch(() => {
      invalidatePins(ids)
      void resolvePins(ids.filter(id => previous.has(id)))
    })
  }

  function checkoutRemoved(workerId: string, path: string) {
    const current = membership()
    const ids = Array.from(cache()).filter(([id, pin]) => current.has(id) && pin.workerId === workerId && pin.path === path).map(([id]) => id)
    batch(() => {
      invalidatePins(ids)
      void resolvePins(ids.filter(id => previous.has(id)))
    })
  }
  async function preparePin(workspaceId: string, workerId: string, path: string, current = () => true): Promise<PinEditResult> {
    const bridge = getLayoutBridge()
    if (!bridge || !confirmed()?.workspaces[workspaceId])
      throw new Error('The workspace is not ready for a pin.')
    const signal = controller.signal
    const { pinId } = await workerPrivate.prepareCheckoutPin(workerId, { path }, { signal })
    if (signal.aborted || bridge !== getLayoutBridge() || !current() || !confirmed()?.workspaces[workspaceId])
      return { kind: 'cancelled' }
    if (!validPinId(pinId))
      throw new Error('The Worker returned an invalid pin ID.')
    const idempotencyKey = generateId()
    const cmd = create(LayoutCommandSchema, {
      kind: {
        case: 'addCheckoutPin',
        value: create(AddCheckoutPinCommandSchema, { workspaceId, workerId, pinId }),
      },
    })
    const outcome = await bridge.commit(cmd, { idempotencyKey })
    if (signal.aborted || !current())
      return { kind: 'cancelled' }
    if (outcome.kind === 'unknown')
      return { kind: 'unknown', batchId: outcome.idempotencyKey, pinId }
    if (outcome.kind !== 'committed')
      throw new Error('The workspace did not accept the pin.')
    return { kind: 'committed', pinId }
  }
  async function removePins(workspaceId: string, ids: readonly string[]) {
    const bridge = getLayoutBridge()
    if (!bridge)
      throw new Error('The workspace is not ready to unpin.')
    const observed = [
      ...new Set(ids),
    ].filter(id => membership().get(id)?.workspaceId === workspaceId)
    for (let i = 0; i < observed.length; i++) {
      if (bridge !== getLayoutBridge())
        return
      const pinId = observed[i]!
      const cmd = create(LayoutCommandSchema, {
        kind: {
          case: 'removeCheckoutPin',
          value: create(RemoveCheckoutPinCommandSchema, { workspaceId, pinId }),
        },
      })
      const result = await bridge.commit(cmd, {
        idempotencyKey: generateId(),
      })
      if (result.kind !== 'committed')
        throw new Error(`The Hub confirmed removal of ${i} of ${observed.length} pins. Check the remaining pins before retrying.`)
    }
  }
  const inspected = createMemo(() => {
    const target = inspection()
    if (!target || !(opts.inspectable ?? opts.visible)(target.workspaceId))
      return undefined
    return forWorkspace(target.workspaceId).find(pin => pin.pinId === target.pinId && pin.state === 'ready')
  })
  const refreshing = new Set<string>()
  async function refreshInspection() {
    const target = inspection()
    const pin = inspected()
    if (!pin?.gitToplevel || !foreground())
      return
    const key = repoKey(pin.workerId, pin.gitToplevel)
    if (refreshing.has(key))
      return
    refreshing.add(key)
    try {
      const isCurrent = () => foreground() && inspection() === target && inspected() === pin
      await opts.repoGit.refresh(pin.workerId, pin.path, {
        isCurrent,
        onProbeFailure: () => {
          if (isCurrent()) {
            setCache(old => new Map(old).set(pin.pinId, {
              ...pin,
              state: 'unknown',
            }))
          }
        },
      })
    }
    finally {
      refreshing.delete(key)
    }
  }
  createEffect(() => {
    if (!inspection())
      return
    if (!inspected()) {
      setInspection(undefined)
      return
    }
    if (!foreground())
      return
    untrack(() => void refreshInspection())
    const timer = setInterval(() => void refreshInspection(), 5000)
    onCleanup(() => clearInterval(timer))
  })

  return {
    forWorkspace,
    pinnedPathsForWorker: (workerId: string): readonly string[] => {
      const currentCache = cache()
      const paths: string[] = []
      for (const [pinId, member] of membership()) {
        if (member.workerId !== workerId)
          continue
        const pin = currentCache.get(pinId)
        if (pin?.workerId === workerId && pin.path && pin.state !== 'missing' && pin.state !== 'replaced' && pin.state !== 'inaccessible')
          paths.push(pin.path)
      }
      return paths
    },
    resolveWorkerPins: (workerId: string) => {
      if (!canResolvePins(workerId))
        return
      const currentCache = cache()
      const unresolved: string[] = []
      for (const [pinId, member] of membership()) {
        if (member.workerId === workerId && !currentCache.has(pinId))
          unresolved.push(pinId)
      }
      if (unresolved.length > 0)
        void resolvePins(unresolved)
    },
    preparePin,
    removePins,
    resolvePins,
    ensureResolved,
    captureAccount,
    clearAccount,
    disconnectWorker,
    reconnectWorker,
    refreshWorker,
    checkoutRemoved,
    inspected,
    refreshInspection,
    retryPin: (pinId: string) => resolvePins([pinId]),
    inspectPin: (workspaceId: string, pinId: string) => {
      if (!forWorkspace(workspaceId).some(pin => pin.pinId === pinId && pin.state === 'ready')) {
        void ensureResolved(pinId)
        return
      }
      opts.selectWorkspace?.(workspaceId)
      if ((opts.inspectable ?? opts.visible)(workspaceId))
        setInspection({ workspaceId, pinId })
    },
    stopInspecting: () => setInspection(undefined),
    workerIds: (): ReadonlySet<string> => new Set(Array.from(membership().values(), m => m.workerId)),
    pendingAddition: (workspaceId: string) => {
      const bridge = getLayoutBridge()
      const proposed = bridge?.speculativeState()?.workspaces[workspaceId]?.pins
      const accepted = confirmed()?.workspaces[workspaceId]?.pins ?? []
      return !!proposed && proposed.some(pin => !accepted.some(a => a.pinId === pin.pinId))
    },
    hasPin: (workspaceId: string, pinId: string) => membership().get(pinId)?.workspaceId === workspaceId,
    ready: (id: string) => stateOf(id) === 'ready',
    isResolving: (id: string) => {
      const workerId = membership().get(id)?.workerId
      return !!workerId && canResolvePins(workerId) && resolving().has(id)
    },
    retryPinEdit: opts.retryPinEdit,
    retryablePinEdits: opts.retryablePinEdits,
    known: (workspaceId: string) => !!confirmed()?.workspaces[workspaceId],
  }
}

export type CheckoutPinsStore = ReturnType<typeof createCheckoutPinsStore>
export const CheckoutPinsContext = createStableContext<CheckoutPinsStore>('stores/checkoutPins')
