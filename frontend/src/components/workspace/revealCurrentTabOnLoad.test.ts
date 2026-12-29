import type { Setter } from 'solid-js'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { deferred } from '~/test-support/async'
import { installControllableResizeObserver, triggerResizeObservers } from '~/test-support/resizeObserverStub'
import { revealCurrentTabOnLoad } from './revealCurrentTabOnLoad'

const viewHeight = 100
const rowHeight = 20

interface Harness {
  scroller: HTMLElement
  row: HTMLElement
  /** Put the top of the row at `top` pixels in the list. */
  placeRow: (top: number) => void
  setLoaded: Setter<boolean>
  setRow: Setter<HTMLElement | undefined>
  setTabKey: Setter<string | null>
  setHeight: (height: number) => void
}

let dispose: (() => void) | undefined
const originalResizeObserver = globalThis.ResizeObserver

function mount(opts: { loaded: boolean, top: number }): Harness {
  const scroller = document.createElement('div')
  const list = document.createElement('div')
  const row = document.createElement('div')
  list.append(row)
  scroller.append(list)
  document.body.append(scroller)

  let height = viewHeight
  let top = opts.top
  Object.defineProperty(scroller, 'clientHeight', {
    get: () => height,
  })
  scroller.getBoundingClientRect = () => new DOMRect(0, 0, 200, height)
  row.getBoundingClientRect = () => new DOMRect(0, top - scroller.scrollTop, 200, rowHeight)

  const [loaded, setLoaded] = createSignal(opts.loaded)
  const [currentRow, setRow] = createSignal<HTMLElement | undefined>(row)
  const [currentTabKey, setTabKey] = createSignal<string | null>('tab')
  dispose = createRoot((disposeRoot) => {
    revealCurrentTabOnLoad({
      scroller: () => scroller,
      list: () => list,
      currentRow,
      currentTabKey,
      loaded,
    })
    return disposeRoot
  })
  return {
    scroller,
    row,
    placeRow: (next) => { top = next },
    setLoaded,
    setRow,
    setTabKey,
    setHeight: (next) => { height = next },
  }
}

/** The scroll position that puts a row at `top` in the middle of the view. */
const centered = (top: number) => top - (viewHeight - rowHeight) / 2

describe('revealCurrentTabOnLoad', () => {
  beforeEach(installControllableResizeObserver)

  afterEach(() => {
    dispose?.()
    dispose = undefined
    document.body.replaceChildren()
    globalThis.ResizeObserver = originalResizeObserver
  })

  it('centers a current row that is out of view, and then leaves the list alone', async () => {
    const list = mount({ loaded: true, top: 500 })
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(centered(500))

    list.placeRow(900)
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(centered(500))
  })

  it('puts the current row below the header that covers the top of the list', async () => {
    const list = mount({ loaded: true, top: 500 })
    list.scroller.style.scrollPaddingTop = '30px'
    list.scroller.scrollTop = 490
    await triggerResizeObservers()
    // The middle of the 70 pixels below the header.
    expect(list.scroller.scrollTop).toBe(500 - 30 - (viewHeight - 30 - rowHeight) / 2)
  })

  it('does not move a list that already shows the current row', async () => {
    const list = mount({ loaded: true, top: viewHeight - rowHeight })
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(0)
  })

  it('follows the current row while later rows still move it', async () => {
    const list = mount({ loaded: false, top: 40 })
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(0)

    list.placeRow(300)
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(centered(300))

    list.placeRow(700)
    list.setLoaded(true)
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(centered(700))

    list.placeRow(1200)
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(centered(700))
  })

  it('reveals the new current row when the restored tab changes during the load', async () => {
    const list = mount({ loaded: false, top: 300 })
    await triggerResizeObservers()
    list.placeRow(600)
    list.setTabKey('other')
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(centered(600))
  })

  it.each([
    'wheel',
    'touchstart',
    'pointerdown',
    'keydown',
    'focusin',
  ])('stops at the first %s in the list', async (event) => {
    const list = mount({ loaded: false, top: 300 })
    await triggerResizeObservers()
    list.row.dispatchEvent(new Event(event, { bubbles: true }))
    list.scroller.scrollTop = 0
    list.placeRow(700)
    list.setLoaded(true)
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(0)
  })

  it('waits for a list that has no height, and scrolls when it opens', async () => {
    const list = mount({ loaded: true, top: 500 })
    list.setHeight(0)
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(0)

    list.setHeight(viewHeight)
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(centered(500))
  })

  it('waits for the current row while the rows load, and gives up when another section holds it', async () => {
    const list = mount({ loaded: false, top: 500 })
    list.setRow(undefined)
    await triggerResizeObservers()
    list.setRow(list.row)
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(centered(500))

    dispose?.()
    const other = mount({ loaded: true, top: 500 })
    other.setRow(undefined)
    await triggerResizeObservers()
    other.setRow(other.row)
    await triggerResizeObservers()
    expect(other.scroller.scrollTop).toBe(0)
  })

  it('scrolls again after the expansion of a row above ends', async () => {
    const list = mount({ loaded: true, top: 300 })
    const expansion = deferred<void>()
    let running = true
    list.row.parentElement!.getAnimations = () => running
      ? [
          { transitionProperty: 'grid-template-rows', finished: expansion.promise } as unknown as CSSTransition,
        ]
      : []
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(centered(300))

    list.placeRow(650)
    running = false
    expansion.resolve()
    await expect.poll(() => list.scroller.scrollTop).toBe(centered(650))
  })

  it('does not wait for an animation that moves no row', async () => {
    const list = mount({ loaded: true, top: 300 })
    list.row.parentElement!.getAnimations = () => [
      {
        transitionProperty: 'opacity',
        finished: new Promise(() => {}),
      } as unknown as CSSTransition,
    ]
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(centered(300))

    // The reveal is complete, so the next change of the layout moves nothing.
    list.placeRow(900)
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(centered(300))
  })

  it('does nothing after its owner is disposed', async () => {
    const list = mount({ loaded: true, top: 500 })
    dispose?.()
    await triggerResizeObservers()
    expect(list.scroller.scrollTop).toBe(0)
  })
})
