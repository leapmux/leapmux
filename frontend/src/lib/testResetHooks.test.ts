import { describe, expect, it, vi } from 'vitest'
import { registerTestResetHook, runTestResetHooks } from './testResetHooks'

describe('testResetHooks', () => {
  it('runs hooks in their registered phase and unregisters cleanly', () => {
    const order: string[] = []
    const before = vi.fn(() => {
      order.push('before')
    })
    const after = vi.fn(() => {
      order.push('after')
    })
    const removeBefore = registerTestResetHook(before, 'beforeWorkers')
    const removeAfter = registerTestResetHook(after, 'afterWorkers')
    try {
      runTestResetHooks('beforeWorkers')
      expect(order).toEqual(['before'])
      runTestResetHooks('afterWorkers')
      expect(order).toEqual(['before', 'after'])
    }
    finally {
      removeBefore()
      removeAfter()
    }
    order.length = 0
    runTestResetHooks('beforeWorkers')
    runTestResetHooks('afterWorkers')
    expect(order).toEqual([])
  })
})
