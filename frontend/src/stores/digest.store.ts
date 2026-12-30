import type { DigestAgentEntry, DigestAutomationEntry, GetWorkerDigestResponse } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { timestampDate, timestampFromDate } from '@bufbuild/protobuf/wkt'
import { createSignal } from 'solid-js'
import { workerPrivate } from '~/api/workerRpc'
import { KEY_LAST_OVERVIEW_VISIT, localStorageGet, localStorageSet } from '~/lib/browserStorage'

export type DigestInterval = 'last' | 'hour' | 'day' | 'week'

export interface DigestWorker {
  id: string
  name: string
  online: boolean
}

export interface FleetDigest {
  agents: DigestAgentEntry[]
  automations: DigestAutomationEntry[]
  turnsFinished: number
  errors: number
  todosCompleted: number
  todos: number
  automationRuns: number
  failedAutomationRuns: number
  tokens: bigint
  costUsdMicros: bigint
  offline: string[]
  unavailable: string[]
}

export function startOverviewVisit(now: number): number {
  const previous = localStorageGet<number>(KEY_LAST_OVERVIEW_VISIT)
  localStorageSet(KEY_LAST_OVERVIEW_VISIT, now)
  return typeof previous === 'number' && Number.isFinite(previous) && previous <= now
    ? Math.max(previous, now - 30 * 86400_000)
    : now - 86400_000
}

export function digestCutoff(interval: DigestInterval, lastVisit: number, now: number): Date {
  const hours = { hour: 1, day: 24, week: 168 } as const
  return new Date(interval === 'last' ? lastVisit : now - hours[interval] * 3600_000)
}

const timestamp = (value: Parameters<typeof timestampDate>[0] | undefined) => value ? timestampDate(value).getTime() : 0

export function createDigestStore(call = workerPrivate.getWorkerDigest) {
  const [result, setResult] = createSignal<FleetDigest>()
  const [loading, setLoading] = createSignal(false)
  let current: AbortController | undefined

  function cancel() {
    current?.abort()
    current = undefined
    setLoading(false)
  }

  async function load(workers: readonly DigestWorker[], since: Date, workspaceId: string) {
    cancel()
    const request = new AbortController()
    current = request
    setResult(undefined)
    setLoading(true)
    const online = workers.filter(worker => worker.online)
    const responses = await Promise.allSettled(online.map(worker =>
      call(worker.id, { since: timestampFromDate(since), workspaceId }, { signal: request.signal })))
    if (current !== request)
      return
    const totals: FleetDigest = {
      agents: [],
      automations: [],
      turnsFinished: 0,
      errors: 0,
      todosCompleted: 0,
      todos: 0,
      automationRuns: 0,
      failedAutomationRuns: 0,
      tokens: 0n,
      costUsdMicros: 0n,
      offline: workers.filter(worker => !worker.online).map(worker => worker.name),
      unavailable: [],
    }
    for (const [index, response] of responses.entries()) {
      if (response.status === 'rejected') {
        totals.unavailable.push(online[index]!.name)
        continue
      }
      mergeWorkerDigest(totals, response.value)
    }
    totals.agents.sort((a, b) => timestamp(b.lastActivityAt) - timestamp(a.lastActivityAt) || a.agentId.localeCompare(b.agentId))
    totals.automations.sort((a, b) => timestamp(b.endedAt ?? b.startedAt) - timestamp(a.endedAt ?? a.startedAt) || a.runId.localeCompare(b.runId))
    setResult(totals)
    setLoading(false)
  }

  return { result, loading, load, cancel }
}

function mergeWorkerDigest(totals: FleetDigest, response: GetWorkerDigestResponse) {
  totals.agents.push(...response.agents)
  totals.automations.push(...response.automationRuns)
  totals.turnsFinished += response.totalTurnsFinished
  totals.errors += response.totalErrors
  totals.todosCompleted += response.totalTodosCompleted
  totals.todos += response.totalTodos
  totals.automationRuns += response.totalAutomationRuns
  totals.failedAutomationRuns += response.failedAutomationRuns
  totals.tokens += response.totalInputTokens + response.totalOutputTokens
  totals.costUsdMicros += response.totalCostUsdMicros
}
