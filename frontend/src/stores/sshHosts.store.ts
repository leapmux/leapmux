import type { ManagedSshHost } from '~/api/sshHosts'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { SshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import { equals } from '@bufbuild/protobuf'
import { createMemo, createRoot, createSignal } from 'solid-js'
import { SshHostSchema, SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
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

export function createSshHostsStore(lifecycle: Pick<SshKeyLifecycle, 'observeHostUpdate' | 'cancelHost' | 'clearGateway' | 'resetAll'> = defaultSshKeyLifecycle) {
  const [hostsByGateway, setHostsByGateway] = createSignal<ReadonlyMap<string, ManagedSshHost[]>>(new Map())
  const streamedHostIdsByGateway = new Map<string, Set<string>>()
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
    const prevStreamed = streamedHostIdsByGateway.get(gatewayWorkerId)
    const nextIds = new Set<string>()
    const previous = new Map(hostsByGateway().get(gatewayWorkerId)?.map(({ host }) => [host.id, host.status?.runtimeId]))
    for (const host of nextHosts) {
      nextIds.add(host.id)
      const runtime = previous.get(host.id)
      if (runtime && runtime !== host.status?.runtimeId)
        lifecycle.cancelHost(gatewayWorkerId, host.id)
    }
    if (prevStreamed) {
      for (const prevId of prevStreamed) {
        if (!nextIds.has(prevId))
          lifecycle.cancelHost(gatewayWorkerId, prevId, 'host_removed')
      }
    }
    streamedHostIdsByGateway.set(gatewayWorkerId, nextIds)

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

  function upsertHost(
    gatewayWorkerId: string,
    incoming: SshHost,
  ): void {
    const currentList = hostsByGateway().get(gatewayWorkerId) ?? []
    const existingIndex = currentList.findIndex(entry => entry.host.id === incoming.id)
    const existing = existingIndex >= 0
      ? currentList[existingIndex]
      : undefined

    if (existing) {
      const incomingGen = incoming.status?.generation ?? 0n
      const existingGen = existing.host.status?.generation ?? 0n
      if (existing.host.status?.runtimeId && existing.host.status.runtimeId !== incoming.status?.runtimeId)
        return
      if (incomingGen < existingGen)
        return
      if (incomingGen === existingGen) {
        const incomingState = incoming.status?.state ?? SshHostState.UNSPECIFIED
        const existingState = existing.host.status?.state ?? SshHostState.UNSPECIFIED
        if (
          incomingState === SshHostState.CONNECTING
          && existingState !== SshHostState.CONNECTING
          && existingState !== SshHostState.UNSPECIFIED
        ) {
          return
        }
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
    streamedHostIdsByGateway.get(gatewayWorkerId)?.delete(hostId)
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
    streamedHostIdsByGateway.delete(gatewayWorkerId)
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
    streamedHostIdsByGateway.clear()
    cachesByGateway.clear()
    setHostsByGateway(new Map())
  }

  return {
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
