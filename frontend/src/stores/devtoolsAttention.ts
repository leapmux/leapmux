import type { SetupMachine } from '~/api/devtools'
import type { CapabilityKey } from '~/components/settings/devtools/repair'
import type { WorkerTrustScope } from '~/lib/workerTrustScope'
import { batch, createSignal } from 'solid-js'
import { issueCount, verifiedMachine } from '~/components/settings/devtools/repair'
import { SetupCapabilityState } from '~/generated/proto/leapmux/v1/setup_pb'

interface MachineIssues {
  destinationId: string
  affectedCapabilities: ReadonlySet<CapabilityKey>
}

const capabilityKeys = ['terminal', 'agents'] as const

function createAttention(signal: AbortSignal) {
  const [issuesByRoute, setIssuesByRoute] = createSignal<ReadonlyMap<string, MachineIssues>>(new Map())
  const foregroundDestinations = new Map<string, string>()
  let listed = false
  let passive: Promise<void> | undefined
  signal.addEventListener('abort', () => {
    foregroundDestinations.clear()
    setIssuesByRoute(new Map())
  }, { once: true })

  function record(machine: SetupMachine, background = false) {
    const { status, route, aliasWorkerIds = [] } = machine
    if (signal.aborted || !status || !verifiedMachine(machine))
      return
    const { destinationId } = status
    // Desktop can establish the destination match before discovery publishes its Worker aliases.
    if (background && (foregroundDestinations.has(route)
      || foregroundDestinations.get('desktop') === destinationId
      || (route === 'desktop' && Array.from(foregroundDestinations.values()).includes(destinationId)))) {
      return
    }
    if (!background) {
      foregroundDestinations.set(route, destinationId)
      for (const alias of aliasWorkerIds)
        foregroundDestinations.set(alias, destinationId)
    }

    setIssuesByRoute((current) => {
      const replacedRoutes = new Set([
        route,
        ...aliasWorkerIds.filter(alias => !background || !foregroundDestinations.has(alias)),
      ])
      if (route === 'desktop') {
        for (const [previousRoute, previousIssues] of current) {
          if (previousIssues.destinationId === destinationId)
            replacedRoutes.add(previousRoute)
        }
      }
      else if (current.get('desktop')?.destinationId === destinationId) {
        replacedRoutes.add('desktop')
      }
      const affectedCapabilities = new Set<CapabilityKey>()
      for (const cap of capabilityKeys) {
        const update = status[cap]
        if (update?.state === SetupCapabilityState.ON) {
          if (issueCount(update) > 0)
            affectedCapabilities.add(cap)
        }
        else if (update?.state !== SetupCapabilityState.OFF) {
          for (const previousRoute of replacedRoutes) {
            const previous = current.get(previousRoute)
            if (previous?.destinationId === destinationId && previous.affectedCapabilities.has(cap))
              affectedCapabilities.add(cap)
          }
        }
      }

      const next = new Map(current)
      for (const previousRoute of replacedRoutes)
        next.delete(previousRoute)
      if (affectedCapabilities.size)
        next.set(route, { destinationId, affectedCapabilities })
      return next
    })
  }

  function replace(machines: SetupMachine[], complete: boolean) {
    batch(() => {
      for (const row of machines)
        record(row)
      if (complete) {
        const present = new Set(machines.map(m => m.route))
        setIssuesByRoute(current => new Map([...current].filter(([route]) => present.has(route))))
        // A completed panel listing supersedes the passive listing, even for removed rows.
        listed = true
      }
    })
  }

  function check(read: () => Promise<SetupMachine[]>) {
    if (!signal.aborted && !listed) {
      passive ??= read().then((machines) => {
        if (!listed) {
          for (const row of machines)
            record(row, true)
        }
      }).catch(() => {
        // The panel offers Retry. Opening an unrelated menu stays silent.
      })
    }
    return passive
  }
  const routes = () => new Set(issuesByRoute().keys())
  return { routes, record, replace, check }
}

const sessions = new WeakMap<AbortSignal, ReturnType<typeof createAttention>>()

export function devtoolsAttention(signal: AbortSignal) {
  let state = sessions.get(signal)
  if (!state) {
    state = createAttention(signal)
    sessions.set(signal, state)
  }
  return state
}

export function checkDevtoolsAttention(scope: WorkerTrustScope) {
  if (!scope.userId || scope.signal.aborted)
    return
  void devtoolsAttention(scope.signal).check(async () => {
    const { inspectMachines } = await import('~/api/devtools')
    scope.signal.throwIfAborted()
    return (await inspectMachines(scope.signal, undefined, true)).machines
  })
}
