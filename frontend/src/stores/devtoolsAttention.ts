import type { CapabilityKey, SetupMachine } from '~/lib/devtoolsRepair'
import type { WorkerTrustScope } from '~/lib/workerTrustScope'
import { createSignal } from 'solid-js'
import { SetupCapabilityState } from '~/generated/proto/leapmux/v1/setup_pb'
import { assembleMachines, issueCount, verifiedMachine } from '~/lib/devtoolsRepair'
import { getOrCreate } from '~/lib/getOrCreate'

interface DestinationAttention {
  primaryRoute: string
  routes: ReadonlySet<string>
  affectedCapabilities: ReadonlySet<CapabilityKey>
}

const capabilityKeys = ['terminal', 'agents'] as const

function createAttention(signal: AbortSignal) {
  const [byDestination, setByDestination] = createSignal<ReadonlyMap<string, DestinationAttention>>(new Map())
  const foregroundRoutes = new Set<string>()
  const foregroundDestinations = new Set<string>()
  const observers = new Set<(machines: SetupMachine[], complete: boolean) => void>()
  function observe(listener: (machines: SetupMachine[], complete: boolean) => void) {
    observers.add(listener)
    return () => observers.delete(listener)
  }
  let listed = false
  let passive: Promise<void> | undefined
  signal.addEventListener('abort', () => {
    observers.clear()
    foregroundRoutes.clear()
    foregroundDestinations.clear()
    setByDestination(new Map())
  }, { once: true })

  function applyMachine(next: Map<string, DestinationAttention>, machine: SetupMachine, background: boolean): boolean {
    const { status, route, aliasWorkerIds = [] } = machine
    if (signal.aborted || !status || !verifiedMachine(machine))
      return false
    const { destinationId } = status
    if (background && (foregroundRoutes.has(route) || foregroundDestinations.has(destinationId)))
      return false
    if (!background) {
      foregroundRoutes.add(route)
      foregroundDestinations.add(destinationId)
      for (const alias of aliasWorkerIds)
        foregroundRoutes.add(alias)
    }

    const claimedRoutes = [
      route,
      ...aliasWorkerIds.filter(alias => !background || !foregroundRoutes.has(alias)),
    ]

    // Detach claimed routes from any other destination they previously identified.
    for (const [otherId, entry] of next) {
      if (otherId === destinationId)
        continue
      let moved = false
      for (const claimed of claimedRoutes) {
        if (entry.routes.has(claimed)) {
          moved = true
          break
        }
      }
      if (!moved)
        continue
      const remaining = new Set(entry.routes)
      for (const claimed of claimedRoutes)
        remaining.delete(claimed)
      if (remaining.size === 0) {
        next.delete(otherId)
      }
      else {
        const primaryRoute = remaining.has(entry.primaryRoute)
          ? entry.primaryRoute
          : remaining.values().next().value!
        next.set(otherId, { ...entry, primaryRoute, routes: remaining })
      }
    }

    const previous = next.get(destinationId)
    const affectedCapabilities = new Set<CapabilityKey>()
    for (const cap of capabilityKeys) {
      const update = status[cap]
      if (update?.state === SetupCapabilityState.ON) {
        if (issueCount(update) > 0)
          affectedCapabilities.add(cap)
      }
      else if (update?.state !== SetupCapabilityState.OFF) {
        if (previous?.affectedCapabilities.has(cap))
          affectedCapabilities.add(cap)
      }
    }

    if (affectedCapabilities.size) {
      const routes = new Set(previous?.routes)
      for (const claimed of claimedRoutes)
        routes.add(claimed)
      next.set(destinationId, { primaryRoute: route, routes, affectedCapabilities })
    }
    else {
      next.delete(destinationId)
    }
    return true
  }

  function record(machine: SetupMachine, background = false) {
    if (signal.aborted || !machine.status || !verifiedMachine(machine))
      return
    setByDestination((current) => {
      const next = new Map(current)
      return applyMachine(next, machine, background)
        ? next
        : current
    })
  }

  function replace(machines: SetupMachine[], complete: boolean) {
    if (signal.aborted)
      return
    // The reminder needs the latest check, including failures. The repair
    // dot keeps previously verified issues until a successful check clears them.
    for (const listener of observers)
      listener(machines, complete)
    setByDestination((current) => {
      const next = new Map(current)
      let changed = false
      for (const row of machines)
        changed = applyMachine(next, row, false) || changed
      if (complete) {
        const present = new Set(machines.map(m => m.route))
        for (const [destId, entry] of next) {
          const remaining = new Set<string>()
          for (const r of entry.routes) {
            if (present.has(r))
              remaining.add(r)
          }
          if (remaining.size === 0) {
            next.delete(destId)
            changed = true
          }
          else if (remaining.size !== entry.routes.size || !remaining.has(entry.primaryRoute)) {
            const primaryRoute = remaining.has(entry.primaryRoute)
              ? entry.primaryRoute
              : remaining.values().next().value!
            next.set(destId, { ...entry, primaryRoute, routes: remaining })
            changed = true
          }
        }
        // A completed panel listing supersedes the passive listing, even for removed rows.
        listed = true
      }
      return changed
        ? next
        : current
    })
  }

  function check(read: () => Promise<SetupMachine[]>) {
    if (!signal.aborted && !observers.size && !listed && !passive) {
      const flight = read().then((machines) => {
        if (!listed && !signal.aborted) {
          setByDestination((current) => {
            const next = new Map(current)
            let changed = false
            for (const row of machines)
              changed = applyMachine(next, row, true) || changed
            return changed
              ? next
              : current
          })
        }
      }).catch(() => {
        // Allow a later open to retry after a transient failure.
        if (passive === flight)
          passive = undefined
        // The panel offers Retry. Opening an unrelated menu stays silent.
      })
      passive = flight
    }
    return passive
  }

  let cachedMap: ReadonlyMap<string, DestinationAttention> | undefined
  let cachedRoutes: ReadonlySet<string> = new Set()
  const routes = (): ReadonlySet<string> => {
    const current = byDestination()
    if (current !== cachedMap) {
      cachedMap = current
      cachedRoutes = new Set(Array.from(current.values(), entry => entry.primaryRoute))
    }
    return cachedRoutes
  }
  return { routes, record, replace, check, observe }
}

const sessions = new WeakMap<AbortSignal, ReturnType<typeof createAttention>>()

export function devtoolsAttention(signal: AbortSignal) {
  return getOrCreate(sessions, signal, () => createAttention(signal))
}

export function checkDevtoolsAttention(scope: WorkerTrustScope) {
  if (!scope.userId || scope.signal.aborted)
    return
  void devtoolsAttention(scope.signal).check(async () => {
    const { inspectMachines } = await import('~/api/devtools')
    scope.signal.throwIfAborted()
    return assembleMachines((await inspectMachines(scope.signal, undefined, true)).machines)
  })
}
