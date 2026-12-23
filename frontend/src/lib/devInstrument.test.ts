import { afterEach, describe, expect, it, vi } from 'vitest'
import { emitDevEvent } from './devInstrument'

interface DevWindow extends Window {
  __LEAPMUX_DEV__?: boolean
}

describe('emitDevEvent', () => {
  afterEach(() => {
    vi.unstubAllEnvs()
    delete (window as DevWindow).__LEAPMUX_DEV__
  })

  it('does not invoke detail or dispatch when neither build nor runtime flag is enabled', () => {
    vi.stubEnv('LEAPMUX_DEV', '')
    const detail = vi.fn(() => ({ ok: true }))
    const listener = vi.fn()
    window.addEventListener('leapmux:test-dev-event', listener)
    try {
      emitDevEvent('leapmux:test-dev-event', detail)
      expect(detail).not.toHaveBeenCalled()
      expect(listener).not.toHaveBeenCalled()
    }
    finally {
      window.removeEventListener('leapmux:test-dev-event', listener)
    }
  })

  it('does not dispatch in a release build, whatever the page sets', () => {
    vi.stubEnv('LEAPMUX_TEST_HOOKS', '')
    ;(window as DevWindow).__LEAPMUX_DEV__ = true
    const detail = vi.fn(() => ({ ok: true }))
    emitDevEvent('leapmux:test-dev-event', detail)
    expect(detail).not.toHaveBeenCalled()
  })

  it('dispatches the event when window.__LEAPMUX_DEV__ is true even without LEAPMUX_DEV env', () => {
    vi.stubEnv('LEAPMUX_DEV', '')
    ;(window as DevWindow).__LEAPMUX_DEV__ = true
    const received: unknown[] = []
    const listener = (event: Event) => {
      received.push((event as CustomEvent).detail)
    }
    window.addEventListener('leapmux:test-dev-event', listener)
    try {
      emitDevEvent('leapmux:test-dev-event', () => ({ phase: 'runtime' }))
      expect(received).toEqual([
        { phase: 'runtime' },
      ])
    }
    finally {
      window.removeEventListener('leapmux:test-dev-event', listener)
    }
  })

  it('dispatches the event when LEAPMUX_DEV build env is set', () => {
    vi.stubEnv('LEAPMUX_DEV', '1')
    const received: unknown[] = []
    const listener = (event: Event) => {
      received.push((event as CustomEvent).detail)
    }
    window.addEventListener('leapmux:test-dev-event', listener)
    try {
      emitDevEvent('leapmux:test-dev-event', () => ({ phase: 'env' }))
      expect(received).toEqual([
        { phase: 'env' },
      ])
    }
    finally {
      window.removeEventListener('leapmux:test-dev-event', listener)
    }
  })
})
