import { describe, expect, it } from 'vitest'
import { deferred } from '~/test-support/async'
import { createConcurrencyLimit } from './concurrencyLimit'

describe('createConcurrencyLimit', () => {
  it('starts at most the maximum number of tasks, in the order of the calls', async () => {
    const limit = createConcurrencyLimit(2)
    const gates = [deferred<string>(), deferred<string>(), deferred<string>()]
    const started: number[] = []
    const results = gates.map((gate, index) => limit(() => {
      started.push(index)
      return gate.promise
    }))
    await Promise.resolve()
    await Promise.resolve()
    expect(started).toEqual([0, 1])

    gates[1]!.resolve('b')
    await results[1]
    await Promise.resolve()
    expect(started).toEqual([0, 1, 2])
    gates[0]!.resolve('a')
    gates[2]!.resolve('c')
    await expect(Promise.all(results)).resolves.toEqual(['a', 'b', 'c'])
  })

  it('releases the place of a failed task', async () => {
    const limit = createConcurrencyLimit(1)
    await expect(limit(() => Promise.reject(new Error('failed')))).rejects.toThrow('failed')
    await expect(limit(() => Promise.resolve('next'))).resolves.toBe('next')
  })

  it('never starts a task that aborts while it waits', async () => {
    const limit = createConcurrencyLimit(1)
    const gate = deferred<string>()
    const first = limit(() => gate.promise)
    const controller = new AbortController()
    let started = false
    const second = limit(() => {
      started = true
      return Promise.resolve('second')
    }, controller.signal)
    controller.abort(new Error('gone'))
    await expect(second).rejects.toThrow('gone')
    gate.resolve('first')
    await expect(first).resolves.toBe('first')
    await expect(limit(() => Promise.resolve('third'))).resolves.toBe('third')
    expect(started).toBe(false)
  })

  it('refuses an aborted signal and an invalid maximum', async () => {
    const controller = new AbortController()
    controller.abort(new Error('gone'))
    await expect(createConcurrencyLimit(1)(() => Promise.resolve(1), controller.signal)).rejects.toThrow('gone')
    for (const maximum of [0, -1, 1.5, Number.NaN])
      expect(() => createConcurrencyLimit(maximum)).toThrow(RangeError)
  })
})
