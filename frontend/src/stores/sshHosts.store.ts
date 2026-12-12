import type { ManagedSshHost } from '~/api/sshHosts'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { SshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import { equals } from '@bufbuild/protobuf'
import { createMemo, createRoot, createSignal } from 'solid-js'
import { SshHostConfigSchema, SshHostSchema, SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { getOrCreate } from '~/lib/getOrCreate'
import { createIdentityCache } from '~/lib/identityCache'
import { sshKeyLifecycle as defaultSshKeyLifecycle } from '~/lib/sshKeyLifecycle'

function sameHostList(a: readonly ManagedSshHost[] | undefined, b: readonly ManagedSshHost[]): boolean {
  if (!a || a.length !== b.length)
    return false
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i])
      return false
  }
  return true
}

export function createSshHostsStore(lifecycle: Pick<SshKeyLifecycle, 'observeHostUpdate' | 'cancelHost' | 'retireHostRuntime' | 'clearGateway' | 'resetAll'> = defaultSshKeyLifecycle) {
  const [hostsByGateway, setHostsByGateway] = createSignal<ReadonlyMap<string, ManagedSshHost[]>>(new Map())
  // A private snapshot can arrive without changing any stabilized host rows.
  const gatewaySnapshots = new Map<string, { lastRuntimeIds: Map<string, string | undefined>, revision: symbol }>()
  const cachesByGateway = new Map<string, ReturnType<typeof createIdentityCache<ManagedSshHost>>>()

  function cacheFor(gatewayWorkerId: string) {
    return getOrCreate(cachesByGateway, gatewayWorkerId, () =>
      createIdentityCache<ManagedSshHost>({
        keyOf: entry => entry.host.id,
        equals: (a, b) => a.gatewayWorkerId === b.gatewayWorkerId && equals(SshHostSchema, a.host, b.host),
      }))
  }

  const hosts = createMemo<ManagedSshHost[]>(() => {
    const out: ManagedSshHost[] = []
    for (const list of hostsByGateway().values())
      out.push(...list)
    return out
  })

  function setGatewayHosts(gatewayWorkerId: string, nextHosts: readonly SshHost[]): void {
    const prevStreamed = gatewaySnapshots.get(gatewayWorkerId)?.lastRuntimeIds
    const lastRuntimeIds = new Map<string, string | undefined>()
    const previous = new Map(hostsByGateway().get(gatewayWorkerId)?.map(({ host }) => [host.id, host.status?.runtimeId]))
    for (const host of nextHosts) {
      const runtime = previous.get(host.id)
      // A cold snapshot has no runtime ID. Remember the retired ID until the
      // next runtime appears so a delayed RPC cannot restore its old link.
      lastRuntimeIds.set(host.id, host.status?.runtimeId || runtime || prevStreamed?.get(host.id))
      if (runtime && runtime !== host.status?.runtimeId)
        lifecycle.retireHostRuntime(gatewayWorkerId, host.id, runtime)
    }
    if (prevStreamed) {
      for (const prevId of prevStreamed.keys()) {
        if (!lastRuntimeIds.has(prevId))
          lifecycle.cancelHost(gatewayWorkerId, prevId, 'host_removed')
      }
    }
    gatewaySnapshots.set(gatewayWorkerId, {
      lastRuntimeIds,
      revision: Symbol('SSH gateway snapshot'),
    })

    const stabilized = cacheFor(gatewayWorkerId).stabilize(
      nextHosts.map(host => ({ gatewayWorkerId, host })),
    )
    setHostsByGateway((prev) => {
      if (sameHostList(prev.get(gatewayWorkerId), stabilized))
        return prev
      const next = new Map(prev)
      next.set(gatewayWorkerId, stabilized)
      return next
    })
    for (const entry of stabilized)
      lifecycle.observeHostUpdate(gatewayWorkerId, entry.host)
  }

  // Capture both the saved fields and stream position before the RPC.
  // Even an identical private snapshot advances the stream position.
  function captureHostReply(gateway: string, id?: string) {
    const baseline = {
      revision: gatewaySnapshots.get(gateway)?.revision,
      host: id
        ? hostById(gateway, id)
        : undefined,
    }
    return (host: SshHost) => upsertHost(gateway, host, baseline)
  }

  function upsertHost(
    gatewayWorkerId: string,
    incoming: SshHost,
    baseline?: { revision: symbol | undefined, host: SshHost | undefined },
  ): void {
    const currentList = hostsByGateway().get(gatewayWorkerId) ?? []
    const existingIndex = currentList.findIndex(entry => entry.host.id === incoming.id)
    const existing = currentList[existingIndex]?.host
    if (existing) {
      const snapshot = gatewaySnapshots.get(gatewayWorkerId)
      const incomingRuntime = incoming.status?.runtimeId
      const currentRuntime = existing.status?.runtimeId
      if (incomingRuntime && !currentRuntime && snapshot?.lastRuntimeIds.get(incoming.id) === incomingRuntime)
        return
      const replacing = currentRuntime && currentRuntime !== incomingRuntime
      if (replacing) {
        // The first RPC after a restart can beat the private bootstrap.
        // Only replace the runtime that was already present at dispatch.
        if (!incomingRuntime || baseline?.host?.status?.runtimeId !== currentRuntime || snapshot?.revision !== baseline.revision)
          return
        lifecycle.retireHostRuntime(gatewayWorkerId, incoming.id, currentRuntime)
      }
      const incomingGen = incoming.status?.generation ?? 0n
      const existingGen = existing.status?.generation ?? 0n
      if (!replacing && incomingGen < existingGen)
        return
      const sameGeneration = !replacing && incomingGen === existingGen
      const connecting = incoming.status?.state === SshHostState.CONNECTING
      if (baseline) {
        const before = baseline.host?.config
        const configChanged = existing.config !== before
          && (!existing.config || !before || !equals(SshHostConfigSchema, existing.config, before))
        const keepSaved = existing.updatedAtMs > incoming.updatedAtMs
          || (existing.updatedAtMs === incoming.updatedAtMs && configChanged)
        const keepLive = existing.status && sameGeneration && (connecting || snapshot?.revision !== baseline.revision)
        incoming = {
          ...incoming,
          ...(keepSaved
            ? { config: existing.config, updatedAtMs: existing.updatedAtMs }
            : {}),
          ...(keepLive
            ? { status: existing.status, workerId: existing.workerId, lastConnectedAtMs: existing.lastConnectedAtMs }
            : {}),
        }
      }
      else if (sameGeneration && connecting && existing.status?.state && existing.status.state !== SshHostState.CONNECTING) {
        return
      }
    }

    const updatedEntry: ManagedSshHost = { gatewayWorkerId, host: incoming }
    const nextList = existingIndex >= 0
      ? currentList.map((entry, idx) => (idx === existingIndex
          ? updatedEntry
          : entry))
      : [...currentList, updatedEntry]
    const stabilized = cacheFor(gatewayWorkerId).stabilize(nextList)
    setHostsByGateway((prev) => {
      if (sameHostList(prev.get(gatewayWorkerId), stabilized))
        return prev
      const next = new Map(prev)
      next.set(gatewayWorkerId, stabilized)
      return next
    })
    lifecycle.observeHostUpdate(gatewayWorkerId, incoming)
  }

  function removeHostLocal(gatewayWorkerId: string, hostId: string): void {
    lifecycle.cancelHost(gatewayWorkerId, hostId)
    gatewaySnapshots.get(gatewayWorkerId)?.lastRuntimeIds.delete(hostId)
    const currentList = hostsByGateway().get(gatewayWorkerId)
    if (!currentList)
      return
    const filtered = currentList.filter(entry => entry.host.id !== hostId)
    if (filtered.length === currentList.length)
      return
    const stabilized = cacheFor(gatewayWorkerId).stabilize(filtered)
    setHostsByGateway((prev) => {
      const next = new Map(prev)
      next.set(gatewayWorkerId, stabilized)
      return next
    })
  }

  function hostById(gatewayWorkerId: string, hostId: string): SshHost | undefined {
    if (!gatewayWorkerId || !hostId)
      return undefined
    return hostsByGateway().get(gatewayWorkerId)?.find(entry => entry.host.id === hostId)?.host
  }

  function removeGateway(gatewayWorkerId: string): void {
    lifecycle.clearGateway(gatewayWorkerId)
    gatewaySnapshots.delete(gatewayWorkerId)
    cachesByGateway.delete(gatewayWorkerId)
    setHostsByGateway((prev) => {
      if (!prev.has(gatewayWorkerId))
        return prev
      const next = new Map(prev)
      next.delete(gatewayWorkerId)
      return next
    })
  }

  function reset(): void {
    lifecycle.resetAll()
    gatewaySnapshots.clear()
    cachesByGateway.clear()
    setHostsByGateway(new Map())
  }

  return {
    captureHostReply,
    hosts,
    hostsByGateway,
    setGatewayHosts,
    upsertHost,
    removeHostLocal,
    hostById,
    removeGateway,
    reset,
  }
}

export type SshHostsStore = ReturnType<typeof createSshHostsStore>

export const sshHostsStore: SshHostsStore = createRoot(() => createSshHostsStore())
