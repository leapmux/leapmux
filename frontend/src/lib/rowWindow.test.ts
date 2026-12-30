import { createRoot } from 'solid-js'
import { expect, it, vi } from 'vitest'
import { createRowWindow, syncRowWindowScroll } from './rowWindow'

it('shares the scroller and moves windows without reading each list on every scroll', () => {
  const scroller = document.createElement('div')
  Object.defineProperty(scroller, 'clientHeight', { value: 100 })
  const added = vi.spyOn(scroller, 'addEventListener')
  const removed = vi.spyOn(scroller, 'removeEventListener')
  const keys = Array.from({ length: 100 }, (_, i) => String(i))
  const mount = (top: number) => createRoot((dispose) => {
    const list = document.createElement('div')
    const measure = vi.fn(() => new DOMRect(0, top - scroller.scrollTop, 300, 2000))
    list.getBoundingClientRect = measure
    const rows = createRowWindow({ list: () => list, scroller: () => scroller, rowHeight: 20, keys: () => keys, retain: () => [] })
    return { rows, measure, dispose }
  })
  const first = mount(0)
  const second = mount(2000)
  const scroll = (top: number) => {
    scroller.scrollTop = top
    scroller.dispatchEvent(new Event('scroll'))
  }
  try {
    expect(first.rows.keys()).toContain('0')
    expect(second.rows.keys()).toEqual([])
    first.measure.mockClear()
    second.measure.mockClear()
    scroller.scrollTop = 2600
    syncRowWindowScroll(scroller)
    const beforeEvent = second.rows.keys()
    expect(beforeEvent).toContain('30')
    scroll(2600)
    expect(second.rows.keys()).toEqual(beforeEvent)
    expect(second.rows.keys()).toContain('30')
    expect(first.rows.keys()).toEqual([])
    expect(added.mock.calls.filter(([type]) => type === 'scroll')).toHaveLength(1)
    expect(first.measure).not.toHaveBeenCalled()
    expect(second.measure).not.toHaveBeenCalled()
    first.dispose()
    scroll(3000)
    expect(second.rows.keys()).toContain('50')
    expect(removed).not.toHaveBeenCalled()
  }
  finally {
    first.dispose()
    second.dispose()
  }
  expect(removed).toHaveBeenCalledOnce()
  syncRowWindowScroll(scroller)
  syncRowWindowScroll(document.createElement('div'))
})
