import type { createRepoGitStore } from './repoGit.store'
import type { LayoutBatchOutcome } from '~/lib/crdt/bridge'
import { createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { workerGit, workerPrivate } from '~/api/workerRpc'
import { MAX_ARTIFACT_BATCH } from '~/generated/contracts/artifacts'
import { GitCheckoutDiscovery } from '~/generated/proto/leapmux/v1/git_pb'
import { CheckoutPinState } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { ctxFromBridge, getCRDTBridge } from '~/lib/crdt/bridge'
import { hlcIsZero } from '~/lib/crdt/hlc'
import { addCheckoutPin, newBatch, removeCheckoutPin, validPinId } from '~/lib/crdt/ops'
import { createStableContext } from '~/lib/createStableContext'
import { repoKey } from './repoGit'

export interface ResolvedPin {
  workerId: string
  pinId: string
  path: string
  state: 'ready' | 'missing' | 'replaced' | 'offline' | 'inaccessible' | 'unknown' | 'loading'
  gitToplevel?: string
  repoLabel?: string
  repoRoot?: string
  originUrl?: string
  branchName?: string
  isWorktree?: boolean
}

interface PinOptions {
  online: (workerId: string) => boolean
  inspectable?: (workspaceId: string) => boolean
  visible: (workspaceId: string) => boolean
  repoGit: ReturnType<typeof createRepoGitStore>
  retryablePinEdits: () => readonly { batchId: string, workspaceId: string }[]
  retryPinEdit: (id: string) => Promise<LayoutBatchOutcome>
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
  const [cache, setCache] = createSignal(new Map<string, ResolvedPin>())
  const [inspection, setInspection] = createSignal<{ workspaceId: string, pinId: string }>()
  const [foreground, setForeground] = createSignal(!document.hidden)
  const tokens = new Map<string, object>()
  let controller = new AbortController()
  let previous = new Set<string>()
  // A local add can still be refused. Only the Hub can make the location
  // available to a launcher or a last-tab review.
  const confirmed = () => getCRDTBridge()?.confirmedState?.()
  const membership = createMemo(() => {
    const result = new Map<string, { workspaceId: string, workerId: string }>()
    const state = confirmed()
    for (const [workspaceId, ws] of Object.entries(state?.workspaces ?? {})) {
      for (const [id, pin] of Object.entries(ws.pins)) {
        if (hlcIsZero(pin.removedAt))
          result.set(id, { workspaceId, workerId: pin.workerId })
      }
    }
    return result
  })
  const forWorkspace = (workspaceId: string) => {
    const result: ResolvedPin[] = []
    for (const [pinId, member] of membership()) {
      if (workspaceId !== member.workspaceId)
        continue
      const { workerId } = member
      const pin = cache().get(pinId)
      const known = pin?.workerId === workerId
        ? pin
        : {
            pinId,
            workerId,
            path: '',
            state: 'loading' as const,
          }
      result.push(opts.online(workerId)
        ? known
        : { ...known, state: 'offline' })
    }
    return result
  }
  function clearAccount() {
    controller.abort()
    controller = new AbortController()
    tokens.clear()
    previous.clear()
    setInspection(undefined)
    setCache(new Map())
  }
  onCleanup(clearAccount)

  async function resolvePins(ids: readonly string[]) {
    const signal = controller.signal
    const groups = new Map<string, string[]>()
    const token = {}
    for (const id of new Set(ids)) {
      const member = membership().get(id)
      if (!member || !opts.online(member.workerId))
        continue
      tokens.set(id, token)
      const group = groups.get(member.workerId)
      if (group)
        group.push(id)
      else
        groups.set(member.workerId, [id])
    }
    await Promise.all(Array.from(groups, async ([workerId, group]) => {
      const current = (id: string) => !signal.aborted && tokens.get(id) === token && membership().get(id)?.workerId === workerId && opts.online(workerId)
      for (let start = 0; start < group.length && !signal.aborted; start += MAX_ARTIFACT_BATCH) {
        const pinIds = group.slice(start, start + MAX_ARTIFACT_BATCH)
        const response = await workerPrivate.resolveCheckoutPins(workerId, { pinIds }, { signal }).catch(() => undefined)
        const locations = new Map(response?.locations.map(loc => [loc.pinId, loc]))
        const rows = await Promise.all(pinIds.map(async (pinId): Promise<ResolvedPin> => {
          const loc = locations.get(pinId)
          const path = loc?.path || cache().get(pinId)?.path || ''
          const base = { workerId, pinId, path }
          if (!current(pinId) || loc?.state !== CheckoutPinState.READY || !loc.path) {
            return {
              ...base,
              state: unavailable(loc?.state ?? CheckoutPinState.UNKNOWN),
            }
          }
          const git = await workerGit.getGitInfo(workerId, { path }, { signal }).catch(() => undefined)
          if (!git || (git.errorHint && git.checkoutDiscovery !== GitCheckoutDiscovery.NO_WORKTREE))
            return { ...base, state: 'unknown' }
          if (!git.isGitRepo)
            return { ...base, state: 'ready' }
          return {
            ...base,
            state: 'ready',
            gitToplevel: path,
            repoRoot: git.repoRoot,
            originUrl: git.originUrl,
            branchName: git.currentBranch,
            isWorktree: git.isWorktreeRoot,
            repoLabel: git.repoDirName,
          }
        }))
        setCache((old) => {
          const next = new Map(old)
          for (const row of rows) {
            if (current(row.pinId))
              next.set(row.pinId, row)
          }
          return next
        })
      }
    }))
  }

  createEffect(() => {
    const live = membership()
    const visible = new Set<string>()
    for (const [id, member] of live) {
      if (foreground() && opts.visible(member.workspaceId) && opts.online(member.workerId))
        visible.add(id)
      else
        tokens.delete(id)
    }
    const added = [...visible].filter(id => !previous.has(id))
    for (const id of previous) {
      if (!visible.has(id))
        tokens.delete(id)
    }
    previous = visible
    untrack(() => {
      const stale = [
        ...cache().keys(),
      ].filter(id => !live.has(id))
      if (stale.length) {
        const next = new Map(cache())
        for (const id of stale) {
          next.delete(id)
          tokens.delete(id)
        }
        setCache(next)
      }
      if (added.length)
        void resolvePins(added)
    })
  })
  const visibility = () => setForeground(!document.hidden)
  document.addEventListener('visibilitychange', visibility)
  onCleanup(() => document.removeEventListener('visibilitychange', visibility))

  function refreshWorker(workerId: string) {
    const ids = [...previous].filter(id => membership().get(id)?.workerId === workerId)
    if (ids.length)
      void resolvePins(ids)
  }
  async function preparePin(workspaceId: string, workerId: string, path: string, current = () => true): Promise<PinEditResult> {
    const bridge = getCRDTBridge()
    if (!bridge?.commit || !confirmed()?.workspaces[workspaceId])
      throw new Error('The workspace is not ready for a pin.')
    const signal = controller.signal
    const { pinId } = await workerPrivate.prepareCheckoutPin(workerId, { path }, { signal })
    if (signal.aborted || bridge !== getCRDTBridge() || !current() || !confirmed()?.workspaces[workspaceId])
      return { kind: 'cancelled' }
    if (!validPinId(pinId))
      throw new Error('The Worker returned an invalid pin ID.')
    const batch = newBatch([
      addCheckoutPin(ctxFromBridge(bridge), workspaceId, workerId, pinId),
    ])
    const outcome = await bridge.commit(batch)
    if (signal.aborted || !current())
      return { kind: 'cancelled' }
    if (outcome.kind === 'unknown' && batch.epoch)
      return { kind: 'unknown', batchId: batch.batchId, pinId }
    if (outcome.kind !== 'committed')
      throw new Error('The workspace did not accept the pin.')
    return { kind: 'committed', pinId }
  }
  async function removePins(workspaceId: string, ids: readonly string[]) {
    const bridge = getCRDTBridge()
    if (!bridge?.commit)
      throw new Error('The workspace is not ready to unpin.')
    const observed = [
      ...new Set(ids),
    ].filter(id => membership().get(id)?.workspaceId === workspaceId)
    for (let i = 0; i < observed.length; i += MAX_ARTIFACT_BATCH) {
      if (bridge !== getCRDTBridge())
        return
      const ctx = ctxFromBridge(bridge)
      const batch = newBatch(observed.slice(i, i + MAX_ARTIFACT_BATCH).map(id => removeCheckoutPin(ctx, workspaceId, id)))
      const result = await bridge.commit(batch)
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
    const pin = inspected()
    if (!pin?.gitToplevel || !foreground())
      return
    const key = repoKey(pin.workerId, pin.gitToplevel)
    if (refreshing.has(key))
      return
    refreshing.add(key)
    try {
      await opts.repoGit.refresh(pin.workerId, pin.path)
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
    void refreshInspection()
    const timer = setInterval(() => void refreshInspection(), 5000)
    onCleanup(() => clearInterval(timer))
  })

  return {
    forWorkspace,
    preparePin,
    removePins,
    resolvePins,
    clearAccount,
    refreshWorker,
    inspected,
    refreshInspection,
    retryPin: (pinId: string) => resolvePins([pinId]),
    inspectPin: (workspaceId: string, pinId: string) => setInspection({ workspaceId, pinId }),
    stopInspecting: () => setInspection(undefined),
    workerIds: () => new Set(Array.from(membership().values(), m => m.workerId)),
    pendingAddition: (workspaceId: string) => {
      const bridge = getCRDTBridge()
      const proposed = bridge?.speculativeState()?.workspaces[workspaceId]?.pins
      const accepted = confirmed()?.workspaces[workspaceId]?.pins
      return !!proposed && Object.entries(proposed).some(([id, pin]) => hlcIsZero(pin.removedAt) && !accepted?.[id])
    },
    hasPin: (workspaceId: string, pinId: string) => membership().get(pinId)?.workspaceId === workspaceId,
    ready: (id: string) => membership().has(id) && cache().get(id)?.state === 'ready' && opts.online(membership().get(id)!.workerId),
    retryPinEdit: opts.retryPinEdit,
    retryablePinEdits: opts.retryablePinEdits,
    known: (workspaceId: string) => !!confirmed()?.workspaces[workspaceId],
  }
}

export type CheckoutPinsStore = ReturnType<typeof createCheckoutPinsStore>
export const CheckoutPinsContext = createStableContext<CheckoutPinsStore>('stores/checkoutPins')
