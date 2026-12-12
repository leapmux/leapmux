import type { SetupMachine } from '~/api/devtools'
import type { WorkerTrustScope } from '~/lib/workerTrustScope'
import { createSignal } from 'solid-js'
import { issueCount, verifiedMachine } from '~/components/settings/devtools/repair'
import { SetupCapabilityState } from '~/generated/proto/leapmux/v1/setup_pb'

function createAttention(signal: AbortSignal) {
  const [routes, setRoutes] = createSignal<ReadonlySet<string>>(new Set())
  const observed = new Set<string>()
  let listed = false
  let passive: Promise<void> | undefined
  signal.addEventListener('abort', () => {
    observed.clear()
    setRoutes(new Set<string>())
  }, { once: true })

  function record(machine: SetupMachine, background = false) {
    if (signal.aborted || !verifiedMachine(machine) || (background && observed.has(machine.route)))
      return
    if (!background)
      observed.add(machine.route)
    const attention = [machine.status?.terminal, machine.status?.agents].some(cap => cap?.state === SetupCapabilityState.ON && issueCount(cap) > 0)
    setRoutes((current) => {
      const next = new Set(current)
      for (const alias of machine.aliasWorkerIds ?? [])
        next.delete(alias)
      if (attention)
        next.add(machine.route)
      else
        next.delete(machine.route)
      return next
    })
  }

  function replace(machines: SetupMachine[], complete: boolean) {
    for (const row of machines)
      record(row)
    if (complete) {
      const present = new Set(machines.map(m => m.route))
      setRoutes(current => new Set([...current].filter(route => present.has(route))))
      // A completed panel listing supersedes the passive listing, even for removed rows.
      listed = true
    }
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
