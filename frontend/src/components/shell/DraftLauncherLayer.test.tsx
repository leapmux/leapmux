import type { DraftTab } from '~/stores/draftTabs.store'
import { fireEvent, render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { DraftLauncherLayer, DraftLauncherSlot } from './DraftLauncherLayer'

describe('DraftLauncherLayer', () => {
  it('keeps DraftLauncherSlot tileId and activate reactively synced on prop updates', () => {
    const [tileId, setTileId] = createSignal('tile-1')
    const firstActivate = vi.fn()
    const secondActivate = vi.fn()
    const [activate, setActivate] = createSignal<() => void>(() => firstActivate)
    const draft = { id: 'draft-1' } as DraftTab

    const { container } = render(() => (
      <DraftLauncherLayer>
        <DraftLauncherSlot
          draft={draft}
          tileId={tileId()}
          activate={() => activate()()}
          render={() => <div data-testid="editor">editor</div>}
        />
      </DraftLauncherLayer>
    ))

    const host = container.querySelector('[data-draft-id="draft-1"]') as HTMLElement
    expect(host).not.toBeNull()
    expect(host.dataset.launcherTileId).toBe('tile-1')

    setTileId('tile-2')
    setActivate(() => secondActivate)

    expect(host.dataset.launcherTileId).toBe('tile-2')
    fireEvent.pointerDown(host)
    expect(firstActivate).not.toHaveBeenCalled()
    expect(secondActivate).toHaveBeenCalledOnce()
  })

  it('ignores scroll events from unrelated elements and coalesces ancestor scroll measurements', () => {
    const draft = { id: 'draft-scroll' } as DraftTab
    const rafCallbacks: FrameRequestCallback[] = []
    const rafSpy = vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
      rafCallbacks.push(cb)
      return rafCallbacks.length
    })
    const cancelSpy = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
    try {
      const { container } = render(() => (
        <div>
          <div data-testid="unrelated-scroller" />
          <div data-testid="ancestor-scroller">
            <DraftLauncherLayer>
              <DraftLauncherSlot
                draft={draft}
                tileId="tile-1"
                activate={() => {}}
                render={() => <div>editor</div>}
              />
            </DraftLauncherLayer>
          </div>
        </div>
      ))

      const slot = container.querySelector('[data-launcher-slot="draft-scroll"]') as HTMLElement
      const measureSpy = vi.spyOn(slot, 'getBoundingClientRect').mockReturnValue(new DOMRect(10, 20, 300, 200))
      const unrelated = container.querySelector('[data-testid="unrelated-scroller"]') as HTMLElement
      const ancestor = container.querySelector('[data-testid="ancestor-scroller"]') as HTMLElement

      // Scroll on an unrelated container must not measure or schedule a frame.
      unrelated.dispatchEvent(new Event('scroll'))
      expect(measureSpy).not.toHaveBeenCalled()
      expect(rafCallbacks).toHaveLength(0)

      // Multiple ancestor scrolls coalesce into one animation frame.
      ancestor.dispatchEvent(new Event('scroll'))
      ancestor.dispatchEvent(new Event('scroll'))
      expect(measureSpy).not.toHaveBeenCalled()
      expect(rafCallbacks).toHaveLength(1)

      rafCallbacks.shift()!(16)
      expect(measureSpy).toHaveBeenCalledTimes(1)
    }
    finally {
      rafSpy.mockRestore()
      cancelSpy.mockRestore()
    }
  })
})
