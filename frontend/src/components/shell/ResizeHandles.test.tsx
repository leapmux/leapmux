import type { ResizeDir } from './ResizeHandles'
import { cleanup, fireEvent, render } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ResizeHandles, resizeRect } from './ResizeHandles'

const start = { left: 100, top: 200, width: 400, height: 300 }
const min = { width: 320, height: 240 }

describe('resizeRect', () => {
  it.each<[ResizeDir, typeof start]>([
    ['n', { left: 100, top: 220, width: 400, height: 280 }],
    ['s', { left: 100, top: 200, width: 400, height: 320 }],
    ['e', { left: 100, top: 200, width: 410, height: 300 }],
    ['w', { left: 110, top: 200, width: 390, height: 300 }],
    ['ne', { left: 100, top: 220, width: 410, height: 280 }],
    ['nw', { left: 110, top: 220, width: 390, height: 280 }],
    ['se', { left: 100, top: 200, width: 410, height: 320 }],
    ['sw', { left: 110, top: 200, width: 390, height: 320 }],
  ])('moves only the edges of %s', (dir, expected) => {
    expect(resizeRect(dir, start, 10, 20, min)).toEqual(expected)
  })

  it('keeps the opposite edge at the smallest size', () => {
    expect(resizeRect('nw', start, 1000, 1000, min)).toEqual({ left: 180, top: 260, width: 320, height: 240 })
    expect(resizeRect('se', start, -1000, -1000, min)).toEqual({ left: 100, top: 200, width: 320, height: 240 })
  })
})

describe('ResizeHandles', () => {
  afterEach(cleanup)

  it('reports the direction of each pressed handle', () => {
    const onStart = vi.fn()
    const { container } = render(() => <ResizeHandles onStart={onStart} />)
    const handles = [...container.querySelectorAll('[data-resize-handle]')]
    handles.forEach(handle => fireEvent.pointerDown(handle))
    expect(onStart.mock.calls.map(([dir]) => dir).sort()).toEqual(['e', 'n', 'ne', 'nw', 's', 'se', 'sw', 'w'])
  })
})
