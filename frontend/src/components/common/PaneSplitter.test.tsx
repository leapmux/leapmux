import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { PaneSplitter } from './PaneSplitter'

describe('PaneSplitter', () => {
  /** A pane with a saved width of 480 px in a tab that limits it to 300 px. */
  function mount() {
    const [width, setWidth] = createSignal(480)
    const onCommit = vi.fn()
    const onWidthChange = vi.fn(setWidth)
    render(() => (
      <PaneSplitter aria-label="Width" width={Math.min(width(), 300)} min={200} max={300} onWidthChange={onWidthChange} onCommit={onCommit} />
    ))
    const drag = (...positions: number[]) => {
      fireEvent.pointerDown(screen.getByRole('separator'), { clientX: 100 })
      for (const clientX of positions)
        fireEvent.pointerMove(document, { clientX })
      fireEvent.pointerUp(document)
    }
    return { drag, onCommit, onWidthChange }
  }

  it('saves no width after a drag that changed nothing', () => {
    const { drag, onCommit, onWidthChange } = mount()
    drag(150)
    expect(onWidthChange).not.toHaveBeenCalled()
    expect(onCommit).not.toHaveBeenCalled()
  })

  it('saves the last width of a drag once, within the limits', () => {
    const { drag, onCommit } = mount()
    drag(80, 50)
    expect(onCommit).toHaveBeenCalledExactlyOnceWith(250)
    drag(-500)
    expect(onCommit).toHaveBeenLastCalledWith(200)
  })

  it('saves the width that shows after a drag that moved away and came back', () => {
    vi.useFakeTimers({ toFake: ['requestAnimationFrame', 'cancelAnimationFrame'] })
    try {
      const { onCommit, onWidthChange } = mount()
      fireEvent.pointerDown(screen.getByRole('separator'), { clientX: 100 })
      fireEvent.pointerMove(document, { clientX: 50 })
      vi.advanceTimersToNextFrame()
      fireEvent.pointerMove(document, { clientX: 100 })
      fireEvent.pointerUp(document)
      expect(onWidthChange.mock.calls).toEqual([[250], [300]])
      expect(onCommit).toHaveBeenCalledExactlyOnceWith(300)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('saves a width that the keys changed, and none at a limit', () => {
    const { onCommit } = mount()
    const press = (key: string) => fireEvent.keyDown(screen.getByRole('separator'), { key })
    press('ArrowRight')
    press('End')
    expect(onCommit).not.toHaveBeenCalled()
    press('ArrowLeft')
    expect(onCommit).toHaveBeenCalledExactlyOnceWith(284)
    press('Home')
    expect(onCommit).toHaveBeenLastCalledWith(200)
  })
})
