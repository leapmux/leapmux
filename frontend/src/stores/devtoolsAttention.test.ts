import type { MessageInitShape } from '@bufbuild/protobuf'
import type { SetupCapabilityStatusSchema } from '~/generated/proto/leapmux/v1/setup_pb'
import { describe, expect, it, vi } from 'vitest'
import { SetupCapabilityState, SetupNoteSeverity } from '~/generated/proto/leapmux/v1/setup_pb'
import { deferred } from '~/test-support/async'
import { setupHost } from '~/test-support/devtools'
import { devtoolsAttention } from './devtoolsAttention'

function row(route: string, severity = SetupNoteSeverity.WARNING, state = SetupCapabilityState.ON) {
  return {
    route,
    label: route,
    os: 'linux',
    loading: false,
    online: true,
    status: setupHost(route, {
      terminal: {
        state,
        notes: [
          { severity },
        ],
      },
    }),
  }
}

describe('devtoolsAttention', () => {
  it('shares a single check, prefers newer results and clears the old scope', async () => {
    const controller = new AbortController()
    const store = devtoolsAttention(controller.signal)
    const pending = deferred<ReturnType<typeof row>[]>()
    const read = vi.fn(() => pending.promise)
    const first = store.check(read)
    expect(devtoolsAttention(controller.signal).check(read)).toBe(first)
    store.record(row('first', SetupNoteSeverity.INFO))
    pending.resolve([
      row('first'),
      row('second'),
      row('off', SetupNoteSeverity.ERROR, SetupCapabilityState.OFF),
    ])
    await first
    expect(read).toHaveBeenCalledOnce()
    expect([
      ...store.routes(),
    ]).toEqual(['second'])
    store.record(row('first'))
    expect(store.routes().size).toBe(2)
    store.record({
      ...row('second'),
      online: false,
    })
    expect(store.routes().size).toBe(2)
    store.record(row('second', SetupNoteSeverity.INFO))
    expect([
      ...store.routes(),
    ]).toEqual(['first'])
    store.replace([
      row('other'),
    ], true)
    expect([
      ...store.routes(),
    ]).toEqual(['other'])
    controller.abort()
    store.record(row('after'))
    expect(store.routes().size).toBe(0)
  })

  it.each([true, false])('does not bring back a passive Worker issue after Desktop verifies the same installation (alias available: %s)', async (aliasAvailable) => {
    const store = devtoolsAttention(new AbortController().signal)
    const pending = deferred<ReturnType<typeof row>[]>()
    const check = store.check(() => pending.promise)
    const worker = {
      ...row('worker'),
      workerId: 'worker',
      status: setupHost('local', {
        workerId: 'worker',
        terminal: {
          state: SetupCapabilityState.ON,
          notes: [
            { severity: SetupNoteSeverity.WARNING },
          ],
        },
      }),
    }
    store.replace([
      {
        ...row('desktop', SetupNoteSeverity.INFO),
        status: setupHost('local'),
        aliasWorkerIds: aliasAvailable
          ? ['worker']
          : [],
      },
    ], false)
    expect(store.routes().size).toBe(0)

    pending.resolve([
      worker,
      row('other'),
    ])
    await check
    expect([
      ...store.routes(),
    ]).toEqual(['other'])
  })

  it('keeps uninspected capability issues until verified health clears them', () => {
    const store = devtoolsAttention(new AbortController().signal)
    const issue = {
      state: SetupCapabilityState.ON,
      notes: [
        { severity: SetupNoteSeverity.WARNING },
      ],
    }
    const unavailable = { state: SetupCapabilityState.UNAVAILABLE, unavailableReason: 'Couldn’t read settings.' }
    const off = { state: SetupCapabilityState.OFF }
    const healthy = { state: SetupCapabilityState.ON }
    type CapabilityStatus = MessageInitShape<typeof SetupCapabilityStatusSchema>
    const record = (terminal: CapabilityStatus, agents: CapabilityStatus) => {
      store.record({
        ...row('one'),
        status: setupHost('one', { terminal, agents }),
      })
    }
    record(issue, issue)
    record(unavailable, unavailable)
    expect([
      ...store.routes(),
    ]).toEqual(['one'])

    record(off, unavailable)
    expect([
      ...store.routes(),
    ]).toEqual(['one'])
    record(unavailable, healthy)
    expect(store.routes().size).toBe(0)
  })

  it('discards prior issues when verification finds a different installation on the same route', () => {
    const store = devtoolsAttention(new AbortController().signal)
    store.record(row('one'))
    expect([
      ...store.routes(),
    ]).toEqual(['one'])

    store.record({
      ...row('one'),
      status: setupHost('different', {
        terminal: { state: SetupCapabilityState.UNAVAILABLE },
        agents: { state: SetupCapabilityState.UNAVAILABLE },
      }),
    })
    expect(store.routes().size).toBe(0)
  })

  it('carries verified issues for unreadable capabilities when Desktop absorbs a Worker alias', () => {
    const store = devtoolsAttention(new AbortController().signal)
    store.record(row('worker'))
    store.replace([
      {
        ...row('desktop'),
        status: setupHost('worker', {
          terminal: { state: SetupCapabilityState.UNAVAILABLE },
        }),
        aliasWorkerIds: ['worker'],
      },
    ], true)
    expect([
      ...store.routes(),
    ]).toEqual(['desktop'])
  })

  it('retries passive check after a transient read rejection', async () => {
    const store = devtoolsAttention(new AbortController().signal)
    const read = vi.fn<() => Promise<ReturnType<typeof row>[]>>()
      .mockRejectedValueOnce(new Error('temporary hub failure'))
      .mockResolvedValueOnce([
        row('recovered'),
      ])

    await store.check(read)
    expect(store.routes().size).toBe(0)

    await store.check(read)
    expect(read).toHaveBeenCalledTimes(2)
    expect([
      ...store.routes(),
    ]).toEqual(['recovered'])
  })

  it('retains destination attention while any Worker route for that destination remains present', () => {
    const store = devtoolsAttention(new AbortController().signal)
    const issueTerminal = {
      state: SetupCapabilityState.ON,
      notes: [
        { severity: SetupNoteSeverity.WARNING },
      ],
    }
    const w1 = {
      ...row('w1'),
      workerId: 'w1',
      status: setupHost('shared-dest', { workerId: 'w1', terminal: issueTerminal }),
    }
    const w2 = {
      ...row('w2'),
      workerId: 'w2',
      status: setupHost('shared-dest', { workerId: 'w2', terminal: issueTerminal }),
    }

    store.replace([w1, w2], true)
    expect([
      ...store.routes(),
    ]).toEqual(['w2'])

    // w2 leaves the listing while w1 is still present (e.g. mid-refresh without status yet).
    store.replace([
      { ...w1, status: undefined, loading: true },
    ], true)
    expect([
      ...store.routes(),
    ]).toEqual(['w1'])

    // Once all routes for shared-dest are gone, attention clears.
    store.replace([], true)
    expect(store.routes().size).toBe(0)
  })
})
