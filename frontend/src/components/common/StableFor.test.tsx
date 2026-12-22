import { render } from '@solidjs/testing-library'
import { createSignal, onCleanup } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { placeKeepingNodes, StableFor } from './StableFor'

interface Row {
  id: number
}

const rows = Array.from({ length: 20 }, (_, id): Row => ({ id }))

function pick(...ids: number[]): Row[] {
  return ids.map(id => rows[id]!)
}

/** Every node that leaves `parent` while `run` runs, including one that a move takes out and puts back. */
async function removedDuring(parent: Node, run: () => void): Promise<Node[]> {
  const removed: Node[] = []
  const observer = new MutationObserver((records) => {
    for (const record of records)
      removed.push(...record.removedNodes)
  })
  observer.observe(parent, { childList: true })
  run()
  removed.push(...observer.takeRecords().flatMap(record => [...record.removedNodes]))
  observer.disconnect()
  return removed
}

describe('stableFor', () => {
  afterEach(() => {
    window.getSelection()?.removeAllRanges()
  })

  function mount(initial: Row[]) {
    const [each, setEach] = createSignal(initial)
    const disposed = vi.fn<(id: number) => void>()
    const view = render(() => (
      <div data-testid="parent">
        <StableFor each={each()}>
          {(row) => {
            onCleanup(() => disposed(row.id))
            return <p data-id={row.id}>{`row ${row.id}`}</p>
          }}
        </StableFor>
      </div>
    ))
    const list = view.getByTestId('parent').firstElementChild as HTMLElement
    const node = (id: number) => list.querySelector(`[data-id="${id}"]`)
    const order = () => [...list.children].map(child => Number((child as HTMLElement).dataset.id))
    return { setEach, list, node, order, disposed }
  }

  it('renders the items in order, inside a wrapper that takes no box', () => {
    const { list, order } = mount(pick(3, 4, 5))
    expect(order()).toEqual([3, 4, 5])
    expect(list.style.display).toBe('contents')
  })

  // The jump that the chat list makes when the reader scrolls far from a selected row:
  // the window moves to the top, and the selected row stays. `<For>` takes that row out
  // and puts it back, which collapses the selection inside it.
  it('keeps a node in place when new items go in front of it', async () => {
    const { setEach, list, node, order } = mount(pick(15, 16, 17))
    const kept = node(16)!
    const removed = await removedDuring(list, () => setEach(pick(0, 1, 16)))
    expect(order()).toEqual([0, 1, 16])
    expect(node(16)).toBe(kept)
    expect(removed).not.toContain(kept)
  })

  it('keeps a selection inside a kept node through the jump', () => {
    const { setEach, node } = mount(pick(15, 16, 17))
    const selection = window.getSelection()!
    selection.selectAllChildren(node(16)!)
    setEach(pick(0, 1, 16))
    expect(selection.toString()).toBe('row 16')
    // And back: the window returns around the kept row.
    setEach(pick(15, 16, 17))
    expect(selection.toString()).toBe('row 16')
  })

  it('keeps a node in place while the items around it scroll past', async () => {
    const { setEach, list, node, order } = mount(pick(10, 11, 12, 13, 14, 15, 16))
    const kept = node(16)!
    const removed = await removedDuring(list, () => setEach(pick(9, 10, 11, 12, 13, 14, 15, 16)))
    expect(order()).toEqual([9, 10, 11, 12, 13, 14, 15, 16])
    expect(removed).not.toContain(kept)
  })

  it('removes the items that leave, and disposes what they rendered', () => {
    const { setEach, order, disposed } = mount(pick(1, 2, 3))
    setEach(pick(2))
    expect(order()).toEqual([2])
    expect(disposed.mock.calls.map(([id]) => id).sort()).toEqual([1, 3])
  })

  it('renders nothing for an empty list, and fills it again', () => {
    const { setEach, order } = mount(pick(1, 2))
    setEach([])
    expect(order()).toEqual([])
    setEach(pick(4, 5))
    expect(order()).toEqual([4, 5])
  })

  // The order stays correct when an item changes its place among the others. That is
  // the one case that moves a node.
  it('moves an item that changes its place among the others', () => {
    const { setEach, node, order } = mount(pick(1, 2, 3))
    const moved = node(1)!
    setEach(pick(2, 3, 1))
    expect(order()).toEqual([2, 3, 1])
    expect(node(1)).toBe(moved)
  })

  it('rejects a child that renders no element', () => {
    expect(() => render(() => (
      <StableFor each={pick(1)}>
        {row => `text ${row.id}`}
      </StableFor>
    ))).toThrow(TypeError)
  })
})

describe('placeKeepingNodes', () => {
  it('appends new nodes after the nodes that stay', () => {
    const parent = document.createElement('div')
    const a = document.createElement('i')
    const b = document.createElement('b')
    parent.append(a)
    placeKeepingNodes(parent, [a], [a, b])
    expect([...parent.childNodes]).toEqual([a, b])
  })

  it('leaves a node that is already gone alone', () => {
    const parent = document.createElement('div')
    const a = document.createElement('i')
    const b = document.createElement('b')
    parent.append(b)
    placeKeepingNodes(parent, [a, b], [b])
    expect([...parent.childNodes]).toEqual([b])
  })
})
