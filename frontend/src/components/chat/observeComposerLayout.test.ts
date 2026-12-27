import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { installControllableResizeObserver, triggerResizeObserverFor } from '~/test-support/resizeObserverStub'
import { observeComposerLayout } from './observeComposerLayout'

const originalResizeObserver = globalThis.ResizeObserver

beforeAll(() => {
  installControllableResizeObserver()
})

afterEach(() => {
  vi.restoreAllMocks()
  document.body.innerHTML = ''
})

afterAll(() => {
  globalThis.ResizeObserver = originalResizeObserver
})

function mountPanel(initialHeight: number) {
  let height = initialHeight
  const el = document.createElement('div')
  document.body.appendChild(el)
  vi.spyOn(el, 'getBoundingClientRect').mockImplementation(() => new DOMRect(0, 0, 800, height))
  return {
    el,
    setHeight: (next: number) => {
      height = next
    },
  }
}

describe('observeComposerLayout', () => {
  it('notifies when DOM child or layout-attribute mutations change panel height', async () => {
    const { el, setHeight } = mountPanel(80)
    const onLayoutChange = vi.fn()
    const dispose = observeComposerLayout(el, onLayoutChange)

    // Mounting a control banner grows the panel.
    setHeight(300)
    const banner = document.createElement('div')
    el.appendChild(banner)
    await Promise.resolve()
    expect(onLayoutChange).toHaveBeenCalledTimes(1)

    // Removing the banner shrinks the panel back.
    setHeight(80)
    banner.remove()
    await Promise.resolve()
    expect(onLayoutChange).toHaveBeenCalledTimes(2)

    // Toggling a layout attribute that changes height notifies too.
    setHeight(124)
    el.setAttribute('data-expanded', '')
    await Promise.resolve()
    expect(onLayoutChange).toHaveBeenCalledTimes(3)

    dispose()
  })

  it('skips notifications when DOM mutations leave panel height unchanged', async () => {
    const { el } = mountPanel(80)
    const onLayoutChange = vi.fn()
    const dispose = observeComposerLayout(el, onLayoutChange)

    // Swapping an icon for a spinner inside a fixed-height button keeps panel height identical.
    const spinner = document.createElement('span')
    el.appendChild(spinner)
    el.setAttribute('data-expanded', '')
    await Promise.resolve()
    expect(onLayoutChange).not.toHaveBeenCalled()

    dispose()
  })

  it('skips getBoundingClientRect reads when mutations occur only inside data-layout-probe nodes', async () => {
    const { el } = mountPanel(80)
    const probe = document.createElement('span')
    probe.setAttribute('data-layout-probe', '')
    el.appendChild(probe)
    const onLayoutChange = vi.fn()
    const dispose = observeComposerLayout(el, onLayoutChange)
    const rectSpy = vi.mocked(el.getBoundingClientRect)
    rectSpy.mockClear()

    probe.replaceChildren(document.createTextNode('typing on one line'))
    await Promise.resolve()
    expect(rectSpy).not.toHaveBeenCalled()
    expect(onLayoutChange).not.toHaveBeenCalled()

    dispose()
  })

  it('tracks CSS-transition height changes via ResizeObserver so a later collapse back notifies', async () => {
    const { el, setHeight } = mountPanel(80)
    const onLayoutChange = vi.fn()
    const dispose = observeComposerLayout(el, onLayoutChange)

    // A CSS padding-bottom transition grows the panel from 80 to 124 without DOM mutations.
    setHeight(124)
    await triggerResizeObserverFor(el)
    expect(onLayoutChange).not.toHaveBeenCalled()

    // A later DOM mutation collapses the panel back to 80; without ResizeObserver
    // updating the baseline height to 124, 80 === 80 would look unchanged.
    setHeight(80)
    el.removeAttribute('data-expanded')
    el.appendChild(document.createElement('span'))
    await Promise.resolve()
    expect(onLayoutChange).toHaveBeenCalledTimes(1)

    dispose()
  })

  it('notifies once in a microtask on disposal when the panel had non-zero height', async () => {
    const { el } = mountPanel(120)
    const onLayoutChange = vi.fn()
    const dispose = observeComposerLayout(el, onLayoutChange)

    el.remove()
    dispose()
    expect(onLayoutChange).not.toHaveBeenCalled()
    await Promise.resolve()
    expect(onLayoutChange).toHaveBeenCalledTimes(1)
  })

  it('skips the disposal notification when the panel height was zero', async () => {
    const { el } = mountPanel(0)
    const onLayoutChange = vi.fn()
    const dispose = observeComposerLayout(el, onLayoutChange)

    el.remove()
    dispose()
    await Promise.resolve()
    expect(onLayoutChange).not.toHaveBeenCalled()
  })

  it('ignores non-layout attributes, disconnected elements, and mutations after disposal', async () => {
    const { el, setHeight } = mountPanel(80)
    const onLayoutChange = vi.fn()
    const dispose = observeComposerLayout(el, onLayoutChange)

    // Unfiltered attributes do not trigger layout observation.
    setHeight(120)
    el.setAttribute('aria-busy', 'true')
    await Promise.resolve()
    expect(onLayoutChange).not.toHaveBeenCalled()

    // Multiple mutations in one turn collapse into one height-change notification.
    el.appendChild(document.createElement('div'))
    el.appendChild(document.createElement('div'))
    await Promise.resolve()
    expect(onLayoutChange).toHaveBeenCalledTimes(1)

    // Detaching the element before the microtask runs skips notifications and
    // preserves the non-zero baseline height across a disconnected ResizeObserver tick.
    setHeight(0)
    el.appendChild(document.createElement('span'))
    el.remove()
    await triggerResizeObserverFor(el)
    await Promise.resolve()
    expect(onLayoutChange).toHaveBeenCalledTimes(1)

    // Disposing still notifies once in a microtask because lastHeight stayed 120.
    dispose()
    await Promise.resolve()
    expect(onLayoutChange).toHaveBeenCalledTimes(2)

    // Mutations after disposal never notify again.
    document.body.appendChild(el)
    setHeight(200)
    el.appendChild(document.createElement('div'))
    await Promise.resolve()
    expect(onLayoutChange).toHaveBeenCalledTimes(2)
  })
})
