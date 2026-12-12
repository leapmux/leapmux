import { describe, expect, it } from 'vitest'
import { createScrollVelocity, VELOCITY_IDLE_MS } from './chatScrollVelocity'

/** A tracker over a clock that the test advances. */
function tracker() {
  let t = 0
  const velocity = createScrollVelocity({
    now: () => t,
    idleMs: VELOCITY_IDLE_MS,
  })
  return {
    velocity,
    at: (ms: number) => {
      t = ms
    },
  }
}

describe('createScrollVelocity', () => {
  it('carries displacement in the seed tick into the next interval', () => {
    const { velocity, at } = tracker()
    velocity.sampleDelta(1)
    velocity.sampleDelta(200)
    expect(velocity.speed()).toBe(0)
    at(100)
    velocity.sampleDelta(100)
    expect(velocity.speed()).toBe(3)
  })

  it.each([
    [10, 0.1],
    [100, 1],
  ])('measures an independent second displacement of %i', (delta, speed) => {
    const { velocity, at } = tracker()
    velocity.sampleDelta(1)
    at(100)
    velocity.sampleDelta(200)
    expect(velocity.speed()).toBe(2)
    at(200)
    velocity.sampleDelta(delta)
    expect(velocity.speed()).toBe(speed)
  })

  it.each([true, false])('resets carried distance only on an actual write, with write %s', (write) => {
    const { velocity, at } = tracker()
    velocity.sampleDelta(1)
    if (write)
      velocity.sampleDelta(200)
    at(40)
    if (write)
      velocity.noteWrite()
    at(100)
    velocity.sampleDelta(write ? 60 : 100)
    expect(velocity.speed()).toBe(1)
  })

  it('returns 0 before two samples', () => {
    const { velocity } = tracker()
    expect(velocity.speed()).toBe(0)
    velocity.sampleDelta(100)
    expect(velocity.speed()).toBe(0)
  })

  it('measures the speed between two samples', () => {
    const { velocity, at } = tracker()
    velocity.sampleDelta(1)
    at(16)
    velocity.sampleDelta(160)
    expect(velocity.speed()).toBe(10)
  })

  it('measures an upward move as a positive speed', () => {
    const { velocity, at } = tracker()
    velocity.sampleDelta(1000)
    at(10)
    velocity.sampleDelta(-100)
    expect(velocity.speed()).toBe(10)
  })

  it('returns 0 after the idle time', () => {
    const { velocity, at } = tracker()
    velocity.sampleDelta(1)
    at(16)
    velocity.sampleDelta(160)
    at(16 + VELOCITY_IDLE_MS)
    expect(velocity.speed()).toBe(10)
    at(16 + VELOCITY_IDLE_MS + 1)
    expect(velocity.speed()).toBe(0)
  })

  it('keeps the speed unchanged without an interval', () => {
    const { velocity, at } = tracker()
    velocity.sampleDelta(1)
    at(10)
    velocity.sampleDelta(100)
    expect(velocity.speed()).toBe(10)
    velocity.sampleDelta(50)
    expect(velocity.speed()).toBe(10)
    at(20)
    velocity.sampleDelta(-50)
    expect(velocity.speed()).toBe(0)
    at(30)
    velocity.sampleDelta(-10)
    expect(velocity.speed()).toBe(1)
  })

  it('coalesces a reversal within a clock tick', () => {
    const { velocity, at } = tracker()
    velocity.sampleDelta(1)
    velocity.sampleDelta(500)
    at(10)
    velocity.sampleDelta(-400)
    expect(velocity.speed()).toBe(10)
  })

  it('measures from a programmatic write', () => {
    const { velocity, at } = tracker()
    velocity.sampleDelta(1)
    at(100)
    velocity.noteWrite()
    at(116)
    velocity.sampleDelta(16)
    expect(velocity.speed()).toBe(1)
  })

  it('keeps the idle time measured from the last real sample after a write', () => {
    const { velocity, at } = tracker()
    velocity.sampleDelta(1)
    at(16)
    velocity.sampleDelta(160)
    at(100)
    velocity.noteWrite()
    at(16 + VELOCITY_IDLE_MS + 1)
    expect(velocity.speed()).toBe(0)
  })

  it('ignores a programmatic write before the first sample', () => {
    const { velocity, at } = tracker()
    velocity.noteWrite()
    at(16)
    velocity.sampleDelta(600)
    expect(velocity.speed()).toBe(0)
  })
})
