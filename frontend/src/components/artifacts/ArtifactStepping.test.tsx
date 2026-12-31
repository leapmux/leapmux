import type { ArtifactStepping } from './ArtifactStepping'
import { describe, expect, it, vi } from 'vitest'
import { handleArtifactStepKey } from './ArtifactStepping'

function createStepping(index = 1, total = 3) {
  const onSelect = vi.fn()
  const stepping: ArtifactStepping = {
    index,
    total,
    hasPrev: index > 0,
    hasNext: index < total - 1,
    onSelect,
  }
  return { stepping, onSelect }
}

function dispatchStepKey(
  init: KeyboardEventInit,
  stepping: ArtifactStepping,
  allowAltArrows?: boolean,
): KeyboardEvent {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const ev = new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init })
  host.addEventListener('keydown', (event) => {
    handleArtifactStepKey(event, stepping, allowAltArrows)
  })
  host.dispatchEvent(ev)
  host.remove()
  return ev
}

describe('handleArtifactStepKey', () => {
  it('steps with bracket keys regardless of allowAltArrows', () => {
    const first = createStepping(1, 3)
    const prev = dispatchStepKey({ key: '[' }, first.stepping, false)
    expect(prev.defaultPrevented).toBe(true)
    expect(first.onSelect).toHaveBeenCalledWith(0)

    const second = createStepping(1, 3)
    const next = dispatchStepKey({ key: ']' }, second.stepping, true)
    expect(next.defaultPrevented).toBe(true)
    expect(second.onSelect).toHaveBeenCalledWith(2)
  })

  it('ignores Alt+ArrowLeft and Alt+ArrowRight by default and when allowAltArrows is false', () => {
    const { stepping, onSelect } = createStepping(1, 3)

    const defaultLeft = dispatchStepKey({ key: 'ArrowLeft', altKey: true }, stepping)
    expect(defaultLeft.defaultPrevented).toBe(false)

    const explicitRight = dispatchStepKey({ key: 'ArrowRight', altKey: true }, stepping, false)
    expect(explicitRight.defaultPrevented).toBe(false)
    expect(onSelect).not.toHaveBeenCalled()
  })

  it('steps on Alt+ArrowLeft and Alt+ArrowRight when allowAltArrows is true', () => {
    const left = createStepping(1, 3)
    const leftEv = dispatchStepKey({ key: 'ArrowLeft', altKey: true }, left.stepping, true)
    expect(leftEv.defaultPrevented).toBe(true)
    expect(left.onSelect).toHaveBeenCalledWith(0)

    const right = createStepping(1, 3)
    const rightEv = dispatchStepKey({ key: 'ArrowRight', altKey: true }, right.stepping, true)
    expect(rightEv.defaultPrevented).toBe(true)
    expect(right.onSelect).toHaveBeenCalledWith(2)
  })
})
