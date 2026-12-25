import { render } from '@solidjs/testing-library'
import { useContext } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { floatingToolbarClearancePx } from '~/styles/tokens'
import { installControllableResizeObserver, triggerResizeObserverForSync } from '~/test-support/resizeObserverStub'
import { createTopBarHeight, TopBarClearanceContext } from './topBarClearance'

const originalResizeObserver = globalThis.ResizeObserver

function mountBar() {
  let topBar!: ReturnType<typeof createTopBarHeight>
  let element!: HTMLDivElement
  const view = render(() => {
    topBar = createTopBarHeight()
    return (
      <div
        ref={(el) => {
          element = el
          topBar.observe(el)
        }}
      />
    )
  })
  const resize = (height: number) => {
    Object.defineProperty(element, 'offsetHeight', { configurable: true, value: height })
    triggerResizeObserverForSync(element)
  }
  return { ...view, topBar, resize }
}

describe('createTopBarHeight', () => {
  beforeEach(installControllableResizeObserver)
  afterEach(() => {
    globalThis.ResizeObserver = originalResizeObserver
  })

  it('reserves one row before the first measurement', () => {
    const { topBar } = mountBar()
    expect(topBar.clearance()).toBe(floatingToolbarClearancePx)
  })

  it('follows a bar that wraps, and keeps its height while a hidden tab has no layout', () => {
    const { topBar, resize } = mountBar()
    resize(64)
    expect(topBar.height()).toBe(64)
    expect(topBar.clearance()).toBe(64 + floatingToolbarClearancePx - 28)
    resize(0)
    expect(topBar.height()).toBe(64)
    resize(28)
    expect(topBar.clearance()).toBe(floatingToolbarClearancePx)
  })
})

describe('TopBarClearanceContext', () => {
  it('assumes one row outside a viewer', () => {
    let clearance = 0
    render(() => {
      clearance = useContext(TopBarClearanceContext)()
      return null
    })
    expect(clearance).toBe(floatingToolbarClearancePx)
  })
})
