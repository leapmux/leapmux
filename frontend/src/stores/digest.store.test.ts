import { create } from '@bufbuild/protobuf'
import { timestampDate, timestampFromDate } from '@bufbuild/protobuf/wkt'
import { expect, it, vi } from 'vitest'
import { AutomationRunStatus } from '~/generated/proto/leapmux/v1/automation_pb'
import { GetWorkerDigestResponseSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { deferred } from '~/test-support/async'
import { createDigestStore, digestCutoff } from './digest.store'

it('ignores an earlier workspace response after the current workspace changes', async () => {
  const replies = [
    deferred<ReturnType<typeof create<typeof GetWorkerDigestResponseSchema>>>(),
    deferred<ReturnType<typeof create<typeof GetWorkerDigestResponseSchema>>>(),
  ]
  const call = vi.fn()
    .mockReturnValueOnce(replies[0]!.promise)
    .mockReturnValueOnce(replies[1]!.promise)
  const store = createDigestStore(call)
  const workers = [{ id: 'worker', name: 'Worker', online: true }]
  const cutoff = new Date('2026-12-30T00:00:00Z')
  const first = store.load(workers, cutoff, 'first')
  const second = store.load(workers, cutoff, 'second')
  expect(call.mock.calls[0]?.[2].signal.aborted).toBe(true)
  replies[1]!.resolve(create(GetWorkerDigestResponseSchema, { totalTurnsFinished: 3 }))
  await second
  replies[0]!.resolve(create(GetWorkerDigestResponseSchema, { totalTurnsFinished: 90 }))
  await first
  expect(store.result()?.turnsFinished).toBe(3)
  expect(call.mock.calls[1]?.[1].workspaceId).toBe('second')
})

it('merges online results and identifies offline or unavailable Workers', async () => {
  const call = vi.fn()
    .mockResolvedValueOnce(create(GetWorkerDigestResponseSchema, { totalTurnsFinished: 2, totalOutputTokens: 4n }))
    .mockRejectedValueOnce(new Error('Worker disconnected'))
  const store = createDigestStore(call)
  await store.load([
    { id: 'first', name: 'First', online: true },
    { id: 'second', name: 'Second', online: true },
    { id: 'third', name: 'Third', online: false },
  ], new Date('2026-12-30T00:00:00Z'), '')
  expect(store.result()).toMatchObject({ turnsFinished: 2, tokens: 4n, unavailable: ['Second'], offline: ['Third'] })
  expect(call).toHaveBeenCalledTimes(2)
})

it('measures presets from the start of the visit', () => {
  const now = Date.parse('2026-12-30T04:00:00Z')
  expect(digestCutoff('last', 500, now)).toEqual(new Date(500))
  expect(digestCutoff('hour', 500, now)).toEqual(new Date('2026-12-30T03:00:00Z'))
})

it('sorts active automation runs using startedAt when endedAt is absent', async () => {
  const olderEnded = new Date('2026-12-30T01:00:00Z')
  const newerActiveStart = new Date('2026-12-30T02:00:00Z')
  const call = vi.fn().mockResolvedValueOnce(create(GetWorkerDigestResponseSchema, {
    automationRuns: [
      {
        runId: 'run-old',
        automationName: 'Old Done',
        status: AutomationRunStatus.FINISHED,
        endedAt: timestampFromDate(olderEnded),
      },
      {
        runId: 'run-active',
        automationName: 'Active Now',
        status: AutomationRunStatus.WORKING,
        startedAt: timestampFromDate(newerActiveStart),
      },
    ],
  }))
  const store = createDigestStore(call)
  await store.load([{ id: 'w1', name: 'W1', online: true }], new Date('2026-12-30T00:00:00Z'), '')
  expect(store.result()?.automations.map(r => r.runId)).toEqual(['run-active', 'run-old'])
  expect(timestampDate(store.result()!.automations[0]!.startedAt!)).toEqual(newerActiveStart)
})
