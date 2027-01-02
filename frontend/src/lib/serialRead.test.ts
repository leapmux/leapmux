import { describe, expect, it } from 'vitest'
import { deferred, settle } from '~/test-support/async'
import { createSerialRead } from './serialRead'

describe('createSerialRead', () => {
  it('runs one more call after a burst of requests', async () => {
    const calls: Array<ReturnType<typeof deferred<void>>> = []
    const refresh = createSerialRead(() => {
      const call = deferred<void>()
      calls.push(call)
      return call.promise
    }, () => false)
    refresh()
    refresh()
    refresh()
    expect(calls).toHaveLength(1)
    calls[0]!.resolve()
    await settle()
    expect(calls).toHaveLength(2)
    calls[1]!.resolve()
    await settle()
    expect(calls).toHaveLength(2)
    refresh()
    expect(calls).toHaveLength(3)
  })

  it('reads again after a call that failed', async () => {
    let calls = 0
    const refresh = createSerialRead(async () => {
      calls++
      throw new Error('refused')
    }, () => false)
    refresh()
    await settle()
    refresh()
    await settle()
    expect(calls).toBe(2)
  })

  it('stops after the reader is gone', async () => {
    let disposed = false
    let calls = 0
    const pending = deferred<void>()
    const refresh = createSerialRead(() => {
      calls++
      return pending.promise
    }, () => disposed)
    refresh()
    refresh()
    disposed = true
    pending.resolve()
    await settle()
    refresh()
    expect(calls).toBe(1)
  })
})
