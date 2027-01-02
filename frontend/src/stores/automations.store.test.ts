import type { MessageInitShape } from '@bufbuild/protobuf'
import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { createEffect, createRoot } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AutomationEventStateSchema, AutomationNews, AutomationRunAlertKind, AutomationSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { createAutomationsStore, newFailedRunTab, nextDueAt } from './automations.store'

const level = (automationId: string, init: MessageInitShape<typeof AutomationSchema> = {}) => create(AutomationSchema, { automationId, name: automationId, ...init })

let dispose: (() => void) | undefined
function open() {
  return createRoot((end) => {
    dispose = end
    const store = createAutomationsStore()
    return {
      store,
      /** A new stream of a machine sends all of its levels. */
      stream: (workerId: string, ...levels: ReturnType<typeof level>[]) => {
        store.beginList(workerId)
        for (const automation of levels)
          store.applyLevel(workerId, automation)
        store.completeList(workerId)
      },
      /** What the store has, in one line for each Automation. */
      shown: () => store.all().map(({ workerId, online, automation }) => `${workerId} ${automation.name}${online ? '' : ' (offline)'}`),
    }
  })
}
afterEach(() => dispose?.())

describe('createAutomationsStore', () => {
  it('replaces the whole list of one machine with the levels of a new stream, and not before all of them are here', () => {
    const { store, stream, shown } = open()
    stream('w-1', level('a'), level('b'))
    stream('w-2', level('c'))
    expect(shown()).toEqual(['w-1 a', 'w-1 b', 'w-2 c'])

    store.markOffline('w-1')
    store.beginList('w-1')
    store.applyLevel('w-1', level('b', { name: 'b2' }))
    store.applyLevel('w-1', level('d'))
    store.remove('w-1', 'd')
    expect(shown(), 'the last list stays until the new one is complete').toEqual(['w-1 a (offline)', 'w-1 b (offline)', 'w-2 c'])
    store.completeList('w-1')
    expect(shown()).toEqual(['w-1 b2', 'w-2 c'])
  })

  it('knows the list of a machine after its first complete stream, also an empty one, and until the account loses the machine', () => {
    const { store, stream } = open()
    store.beginList('w-1')
    store.applyLevel('w-1', level('a'))
    expect(store.knowsListOf('w-1'), 'before all of them are here').toBe(false)
    store.completeList('w-1')
    stream('w-2')
    store.markOffline('w-1')
    store.markOffline('w-3')
    expect(['w-1', 'w-2', 'w-3'].map(store.knowsListOf)).toEqual([true, true, false])
    store.keepWorkers(new Set(['w-2']))
    expect(['w-1', 'w-2'].map(store.knowsListOf)).toEqual([false, true])
  })

  it('replaces one entry with a later level, and drops a removed one', () => {
    const { store, stream, shown } = open()
    stream('w-1', level('a'), level('b'))
    store.applyLevel('w-1', level('a', { revision: 2n, name: 'a2' }))
    store.applyLevel('w-1', level('c'))
    expect(shown()).toEqual(['w-1 a2', 'w-1 b', 'w-1 c'])
    store.remove('w-1', 'b')
    store.remove('w-1', 'unknown')
    expect(shown()).toEqual(['w-1 a2', 'w-1 c'])
    expect(store.find('a')?.automation.revision).toBe(2n)
    expect(store.find('b')).toBeUndefined()
  })

  it('keeps the list of a machine that is offline', () => {
    const { store, stream, shown } = open()
    stream('w-1', level('a'))
    store.markOffline('w-1')
    expect(shown()).toEqual(['w-1 a (offline)'])
    // The stream broke before its first list was complete.
    store.beginList('w-1')
    store.applyLevel('w-1', level('b'))
    store.markOffline('w-1')
    store.completeList('w-1')
    expect(shown()).toEqual(['w-1 a (offline)'])
  })

  it('tells nobody about a level that changes nothing', () => {
    const { store, stream } = open()
    stream('w-1', level('a'), level('b'))
    const seen = vi.fn()
    const first = store.find('a')
    createRoot(() => createEffect(() => seen(store.find('a') === first)))
    store.applyLevel('w-1', level('a'))
    expect(seen).toHaveBeenCalledOnce()
    store.applyLevel('w-1', level('b', { revision: 2n }))
    stream('w-1', level('a'), level('b'))
    expect(seen.mock.calls.every(([isSame]) => isSame === true)).toBe(true)
  })

  it('finds a family on every machine, without the ones that an agent deleted', () => {
    const { store, stream } = open()
    const ancestors = (...ids: string[]) => ({ ancestors: ids.map(automationId => ({ automationId, name: automationId })) })
    stream('w-1', level('root'), level('child', ancestors('root')), level('other', ancestors('x')))
    stream('w-2', level('grandchild', ancestors('root', 'child')), level('deleted', { ...ancestors('root'), news: AutomationNews.DELETED }))
    store.markOffline('w-2')
    expect(store.familyOf('root').map(({ workerId, online, automation }) => [workerId, online, automation.automationId])).toEqual([['w-1', true, 'child'], ['w-2', false, 'grandchild']])
    expect(store.familyOf('child').map(({ automation }) => automation.automationId)).toEqual(['grandchild'])
    expect(store.familyOf('grandchild')).toEqual([])
    expect(store.all().map(({ automation }) => automation.automationId), 'Needs Attention shows a deleted one').toContain('deleted')
  })

  it('says when somebody must read the runs again: after a signal, and after each new stream', () => {
    const { store, stream } = open()
    const version = (automationId = 'a') => store.runsVersion('w-1', automationId)
    const seen = [version()]
    stream('w-1', level('a'), level('b'))
    seen.push(version())
    const other = version('b')
    store.runsChanged('w-1', 'a')
    seen.push(version())
    stream('w-1', level('a'), level('b'))
    seen.push(version())
    expect(new Set(seen).size, 'each number is a new one').toBe(4)
    expect(other, 'a signal is for one Automation').toBe(seen[1])
  })

  it('forgets a machine that the account does not have any more', () => {
    const { store, stream, shown } = open()
    stream('w-1', level('a'))
    stream('w-2', level('b'))
    store.markOffline('w-1')
    store.keepWorkers(new Set(['w-1', 'w-2', 'w-3']))
    expect(shown()).toEqual(['w-1 a (offline)', 'w-2 b'])
    store.keepWorkers(new Set(['w-2']))
    expect(shown()).toEqual(['w-2 b'])
  })

  it('shows nothing of one account to the next one', () => {
    setStorageAccountForTests('user-1')
    const { store, stream, shown } = open()
    stream('w-1', level('a'))
    store.beginList('w-2')
    store.applyLevel('w-2', level('b'))
    setStorageAccountForTests('user-2')
    store.completeList('w-2')
    expect(shown()).toEqual([])
  })
})

describe('nextDueAt', () => {
  const due = new Date('2026-12-28T09:00:00Z')
  const check = (nextDueAt?: Date) => create(AutomationEventStateSchema, { kind: { case: 'check', value: { intervalSeconds: 300 } }, ...(nextDueAt && { nextDueAt: timestampFromDate(nextDueAt) }) })
  const time = create(AutomationEventStateSchema, { kind: { case: 'time', value: { expression: 'daily 09:00' } }, nextDueAt: timestampFromDate(due) })
  const after = (minutes: number) => new Date(due.getTime() + minutes * 60_000)

  it.each([
    [-7, 0],
    [0, 5],
    [4, 5],
    [5, 10],
    [61, 65],
  ])('gives the next look of a check %i minutes after the moment of its level', (minutes, next) => {
    expect(nextDueAt(check(due), after(minutes))).toEqual(after(next))
  })

  it('adds nothing to a time, whose level comes with each change', () => {
    expect(nextDueAt(time, after(61))).toEqual(due)
  })

  it('gives nothing when nothing brings the event up', () => {
    expect(nextDueAt(check(), due)).toBeUndefined()
  })
})

describe('newFailedRunTab', () => {
  const { BLOCKS, FAILED, TIME_LIMIT, WAITS_FOR_USER } = AutomationRunAlertKind
  const alerts = (...runs: [string, AutomationRunAlertKind][]) => level('a', { runAlerts: runs.map(([runId, kind]) => ({ runId, kind, agentIds: [`agent of ${runId}`] })) })

  it.each([
    ['a terminal run that failed', alerts(), level('a', { runAlerts: [{ runId: 'r1', kind: FAILED, terminalId: 'term' }] }), 'term'],
    ['a run that failed', alerts(), alerts(['r1', FAILED]), 'agent of r1'],
    ['a run that reached its limit', alerts(['r1', FAILED]), alerts(['r2', TIME_LIMIT], ['r1', FAILED]), 'agent of r2'],
    ['a run that waited before', alerts(['r1', WAITS_FOR_USER]), alerts(['r1', FAILED]), 'agent of r1'],
    ['an Automation that nobody knew', undefined, alerts(['r1', FAILED]), 'agent of r1'],
    ['the same run', alerts(['r1', FAILED]), alerts(['r1', FAILED]), undefined],
    ['an older run that comes into the list', alerts(['r2', FAILED]), alerts(['r2', FAILED], ['r1', FAILED]), undefined],
    ['a run that waits or blocks', alerts(), alerts(['r1', WAITS_FOR_USER], ['r2', BLOCKS]), undefined],
    ['no alert', alerts(['r1', FAILED]), alerts(), undefined],
  ])('for %s', (_, before, now, agentId) => {
    expect(newFailedRunTab(before, now)).toBe(agentId)
  })
})
