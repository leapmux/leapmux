import { describe, expect, it } from 'vitest'
import { createKeyedReload } from './keyedReload'

/** A loader whose loads end when the test says so. */
function heldLoads(maximum = 4) {
  const started: { key: string, current: () => boolean, end: () => void }[] = []
  const reload = createKeyedReload<string>((key, current) => new Promise<void>((end) => {
    started.push({ key, current, end })
  }), maximum)
  const settle = async () => {
    for (let i = 0; i < 10; i++)
      await Promise.resolve()
  }
  return { reload, started, settle }
}

describe('createKeyedReload', () => {
  it('runs one load for a key, and one more for all requests that arrive meanwhile', async () => {
    const { reload, started, settle } = heldLoads()
    const first = reload.request('a')
    await settle()
    const second = reload.request('a')
    void reload.request('a')
    await settle()
    expect(started).toHaveLength(1)

    let ended = 0
    void first.then(() => ended++)
    void second.then(() => ended++)
    started[0]!.end()
    await settle()
    expect(started).toHaveLength(2)
    expect(ended).toBe(0)
    started[1]!.end()
    await settle()
    expect(ended).toBe(2)
    expect(started).toHaveLength(2)

    void reload.request('a')
    await settle()
    expect(started).toHaveLength(3)
  })

  it('limits the loads of all keys together, and passes a free place on', async () => {
    const { reload, started, settle } = heldLoads(2)
    for (const key of ['a', 'b', 'c', 'd'])
      void reload.request(key)
    await settle()
    expect(started.map(load => load.key)).toEqual(['a', 'b'])
    started[1]!.end()
    await settle()
    expect(started.map(load => load.key)).toEqual(['a', 'b', 'c'])
    started[0]!.end()
    started[2]!.end()
    await settle()
    expect(started.map(load => load.key)).toEqual(['a', 'b', 'c', 'd'])
  })

  it('tells a load that its key is gone, and starts again for the same key', async () => {
    const { reload, started, settle } = heldLoads()
    void reload.request('a')
    void reload.request('b')
    await settle()
    expect(started[0]!.current()).toBe(true)
    reload.drop('a')
    expect(started[0]!.current()).toBe(false)
    expect(started[1]!.current()).toBe(true)
    void reload.request('a')
    await settle()
    expect(started).toHaveLength(3)
    started[0]!.end()
    await settle()
    expect(started[2]!.current()).toBe(true)
    reload.clear()
    expect(started[1]!.current()).toBe(false)
    expect(started[2]!.current()).toBe(false)
  })

  it('skips a load that waits when its key is gone', async () => {
    const { reload, started, settle } = heldLoads(1)
    void reload.request('a')
    const waiting = reload.request('b')
    await settle()
    reload.drop('b')
    started[0]!.end()
    await waiting
    expect(started).toHaveLength(1)
    void reload.request('c')
    await settle()
    expect(started).toHaveLength(2)
  })
})
