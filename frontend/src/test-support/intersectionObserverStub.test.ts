import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  installControllableIntersectionObserver,
  intersectionObservedCount,
  removeControllableIntersectionObserver,
  revealObservedElements,
  triggerIntersectionEntries,
} from './intersectionObserverStub'

describe('intersectionObserverStub', () => {
  afterEach(() => {
    removeControllableIntersectionObserver()
  })

  it('delivers targeted entries only to observers watching each element and applies defaults', () => {
    installControllableIntersectionObserver()
    const elA = document.createElement('div')
    const elB = document.createElement('div')
    const elC = document.createElement('div')
    const cbA = vi.fn()
    const cbB = vi.fn()

    const obsA = new IntersectionObserver(cbA)
    const obsB = new IntersectionObserver(cbB)
    obsA.observe(elA)
    obsA.observe(elA) // idempotent observe
    obsB.observe(elB)

    expect(intersectionObservedCount()).toBe(2)

    triggerIntersectionEntries([
      { target: elA, intersectionRatio: 0.75 },
      { target: elB, isIntersecting: false },
      { target: elC, isIntersecting: true, intersectionRatio: 1 },
    ])

    expect(cbA).toHaveBeenCalledTimes(1)
    expect(cbA.mock.calls[0]?.[0]).toEqual([
      { target: elA, isIntersecting: true, intersectionRatio: 0.75 },
    ])
    expect(cbB).toHaveBeenCalledTimes(1)
    expect(cbB.mock.calls[0]?.[0]).toEqual([
      { target: elB, isIntersecting: false, intersectionRatio: 0 },
    ])
  })

  it('respects unobserve, disconnect, callback-time disconnect, and revealObservedElements batching', () => {
    installControllableIntersectionObserver()
    const el1 = document.createElement('div')
    const el2 = document.createElement('div')
    const batches: IntersectionObserverEntry[][] = []

    const obs = new IntersectionObserver((entries, instance) => {
      batches.push(entries)
      instance.disconnect()
    })
    obs.observe(el1)
    obs.observe(el2)
    expect(intersectionObservedCount()).toBe(2)

    obs.unobserve(el2)
    expect(intersectionObservedCount()).toBe(1)

    revealObservedElements()
    expect(batches).toEqual([
      [
        { target: el1, isIntersecting: true, intersectionRatio: 1 },
      ],
    ])
    expect(intersectionObservedCount()).toBe(0)

    // Subsequent trigger after disconnect delivers nothing.
    triggerIntersectionEntries([
      { target: el1 },
    ])
    expect(batches).toHaveLength(1)
    expect(obs.takeRecords()).toEqual([])
  })
})
