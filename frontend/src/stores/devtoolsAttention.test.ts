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
})
