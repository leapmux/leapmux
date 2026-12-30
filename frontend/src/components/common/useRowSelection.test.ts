import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it } from 'vitest'
import { useRowSelection } from './useRowSelection'

let dispose: (() => void) | undefined

function selectionOf(...keys: string[]) {
  return createRoot((end) => {
    dispose = end
    const [order, setOrder] = createSignal(keys)
    return { selection: useRowSelection(order), setOrder }
  })
}

const plain = { shiftKey: false, metaKey: false, ctrlKey: false }

afterEach(() => dispose?.())

describe('useRowSelection', () => {
  it('selects one row with a click, and nothing with a second click on it', () => {
    const { selection } = selectionOf('a', 'b', 'c')
    selection.click('a', plain)
    selection.click('b', plain)
    expect([...selection.selected()]).toEqual(['b'])
    selection.click('b', plain)
    expect(selection.selected().size).toBe(0)
  })

  it('keeps only the clicked row of several', () => {
    const { selection } = selectionOf('a', 'b', 'c')
    selection.check('a', true)
    selection.check('b', true)
    selection.click('b', plain)
    expect([...selection.selected()]).toEqual(['b'])
  })

  it.each(['metaKey', 'ctrlKey'] as const)('adds and removes one row with %s', (key) => {
    const { selection } = selectionOf('a', 'b', 'c')
    selection.click('a', plain)
    selection.click('c', { ...plain, [key]: true })
    expect([...selection.selected()]).toEqual(['a', 'c'])
    selection.click('a', { ...plain, [key]: true })
    expect([...selection.selected()]).toEqual(['c'])
  })

  it('adds a range with Shift in both directions', () => {
    const { selection } = selectionOf('a', 'b', 'c', 'd')
    selection.click('b', plain)
    selection.click('a', { ...plain, shiftKey: true })
    expect([...selection.selected()].sort()).toEqual(['a', 'b'])
    selection.click('d', { ...plain, shiftKey: true })
    expect([...selection.selected()].sort()).toEqual(['a', 'b', 'c', 'd'])
  })

  it('changes each checkbox of a range', () => {
    const { selection } = selectionOf('a', 'b', 'c', 'd')
    selection.check('b', true)
    selection.check('d', true, true)
    expect([...selection.selected()]).toEqual(['b', 'c', 'd'])
    selection.check('c', false, true)
    expect([...selection.selected()]).toEqual(['b'])
  })

  it('forgets the rows that left the list, and a click with Shift is then a plain one', () => {
    const { selection, setOrder } = selectionOf('a', 'b', 'c', 'd')
    selection.check('a', true)
    selection.check('b', true)
    setOrder(['a', 'c', 'd'])
    selection.prune()
    expect([...selection.selected()]).toEqual(['a'])
    selection.click('d', { ...plain, shiftKey: true })
    expect([...selection.selected()]).toEqual(['d'])
  })

  it('clears everything', () => {
    const { selection } = selectionOf('a', 'b', 'c')
    selection.check('a', true)
    selection.clear()
    expect(selection.isSelected('a')).toBe(false)
    selection.click('c', { ...plain, shiftKey: true })
    expect([...selection.selected()]).toEqual(['c'])
  })
})
