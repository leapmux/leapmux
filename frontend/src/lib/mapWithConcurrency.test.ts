import { describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { mapWithConcurrency } from './mapWithConcurrency'

describe('mapWithConcurrency', () => {
  it('fills a freed slot and preserves the input order', async () => {
    const items = [
      deferred<string>(),
      deferred<string>(),
      deferred<string>(),
    ]
    const thirdStarted = deferred<void>()
    const visit = vi.fn((index: number) => {
      if (index === 2)
        thirdStarted.resolve()
      return items[index]!.promise
    })
    const results = mapWithConcurrency([0, 1, 2], 2, visit)
    expect(visit.mock.calls).toEqual([
      [0],
      [1],
    ])
    items[1]!.resolve('second')
    await thirdStarted.promise
    expect(visit.mock.calls).toEqual([
      [0],
      [1],
      [2],
    ])
    items[2]!.resolve('third')
    items[0]!.resolve('first')
    expect(await results).toEqual(['first', 'second', 'third'])
  })

  it('rejects an invalid maximum and leaves empty input empty', async () => {
    const visit = vi.fn(async (item: number) => item)
    await expect(mapWithConcurrency([1], 0, visit)).rejects.toThrow(RangeError)
    expect(await mapWithConcurrency([], 4, visit)).toEqual([])
    expect(visit).not.toHaveBeenCalled()
  })
})
