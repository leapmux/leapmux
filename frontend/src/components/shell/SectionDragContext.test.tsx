import type { JSX } from 'solid-js'
import type { GuardedDragRow } from '~/lib/dragRow'
import { render } from '@solidjs/testing-library'
import { SortableProvider } from '@thisbeyond/solid-dnd'
import { For } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { attachDragActivators } from '~/lib/dragActivators'
import { createGuardedSortableRow } from '~/lib/dragRow'
import { flush } from '~/test-support/async'
import { pointerEvent } from '~/test-support/pointer'
import { SectionDragProvider } from './SectionDragContext'
import { TabDragProvider } from './TabDragContext'

const ROW_WIDTH_PX = 100

/**
 * Renders one strip per tile, side by side, with real drag wiring. happy-dom has no
 * layout, so each row states its own box. A test must send all of its pointer events
 * in one tick: the drag overlay measures itself in a microtask, and it has no box here.
 */
async function renderStrips(tiles: Record<string, { id: string, pinned: boolean }[]>) {
  const rows = new Map<string, { row: GuardedDragRow, el: HTMLElement }>()
  const tileOf = new Map(Object.entries(tiles).flatMap(([tileId, tabs]) => tabs.map(tab => [tab.id, tileId] as const)))
  const onIntraTileReorder = vi.fn()
  const onCrossTileMove = vi.fn()
  let slot = 0

  function Row(props: { tileId: string, tab: { id: string, pinned: boolean } }): JSX.Element {
    /* oxlint-disable solid/reactivity -- the rows of this test never change */
    const { id, pinned } = props.tab
    const row = createGuardedSortableRow(id, { tileId: props.tileId, pinned }, 'x')
    /* oxlint-enable solid/reactivity */
    const left = slot++ * ROW_WIDTH_PX
    let rowEl!: HTMLDivElement
    attachDragActivators(() => rowEl, row.bodyActivators, { touch: 'block' })
    return (
      <div
        ref={(el) => {
          rowEl = el
          el.getBoundingClientRect = () => new DOMRect(left, 0, ROW_WIDTH_PX, 20)
          row.ref(el)
          rows.set(id, { row, el })
        }}
      />
    )
  }

  render(() => (
    <SectionDragProvider sections={() => []} onMoveSection={() => {}} onMoveSectionServer={() => {}}>
      <TabDragProvider
        onIntraTileReorder={onIntraTileReorder}
        onCrossTileMove={onCrossTileMove}
        lookupTileIdForTab={id => tileOf.get(id)}
        renderDragOverlay={() => <span />}
      >
        <For each={Object.entries(tiles)}>
          {([tileId, tabs]) => (
            <SortableProvider ids={tabs.map(tab => tab.id)}>
              <For each={tabs}>{tab => <Row tileId={tileId} tab={tab} />}</For>
            </SortableProvider>
          )}
        </For>
      </TabDragProvider>
    </SectionDragProvider>
  ))
  await flush()

  const centerOf = (id: string) => {
    const { left } = rows.get(id)!.el.getBoundingClientRect()
    return left + ROW_WIDTH_PX / 2
  }
  return {
    onIntraTileReorder,
    onCrossTileMove,
    hold: (id: string, over: string) => {
      const from = centerOf(id)
      const to = centerOf(over)
      const step = Math.sign(to - from) * 20
      rows.get(id)!.el.dispatchEvent(pointerEvent('pointerdown', { x: from, y: 10, pointerType: 'mouse' }))
      document.dispatchEvent(pointerEvent('pointermove', { x: from + step, y: 10, pointerType: 'mouse' }))
      document.dispatchEvent(pointerEvent('pointermove', { x: to, y: 10, pointerType: 'mouse' }))
      return () => document.dispatchEvent(pointerEvent('pointerup', { x: to, y: 10, pointerType: 'mouse' }))
    },
    /** The IDs of the rows that the preview moves, without the dragged one. */
    shifted: (dragged: string) => [...rows].filter(([id, { row }]) => id !== dragged && row.style().transform !== undefined).map(([id]) => id),
  }
}

const strip = [
  { id: 'p1', pinned: true },
  { id: 'p2', pinned: true },
  { id: 'u1', pinned: false },
  { id: 'u2', pinned: false },
  { id: 'u3', pinned: false },
]

describe('tab drags over the other pin group', () => {
  it.each([
    { name: 'an unpinned tab over the first pinned tab', dragged: 'u3', over: 'p1', target: 'u1', shifted: ['u1', 'u2'] },
    { name: 'a pinned tab over the last unpinned tab', dragged: 'p1', over: 'u3', target: 'p2', shifted: ['p2'] },
    { name: 'an unpinned tab over its own group', dragged: 'u3', over: 'u2', target: 'u2', shifted: ['u2'] },
  ])('previews the place that the drop uses for $name', async ({ dragged, over, target, shifted }) => {
    const strips = await renderStrips({ 'tile-1': strip })

    const drop = strips.hold(dragged, over)
    expect(strips.shifted(dragged)).toEqual(shifted)

    drop()
    expect(strips.onIntraTileReorder).toHaveBeenCalledExactlyOnceWith('tile-1', dragged, target)
  })

  it('leaves the target of a drop on another tile alone', async () => {
    const strips = await renderStrips({ 'tile-1': strip, 'tile-2': [{ id: 'q1', pinned: true }, { id: 'v1', pinned: false }] })

    strips.hold('u1', 'q1')()

    expect(strips.onCrossTileMove).toHaveBeenCalledExactlyOnceWith('tile-1', 'tile-2', 'u1', 'q1')
  })

  it('does not move the only tab of a group', async () => {
    const strips = await renderStrips({ 'tile-1': [{ id: 'p1', pinned: true }, { id: 'p2', pinned: true }, { id: 'u1', pinned: false }] })

    const drop = strips.hold('u1', 'p1')
    expect(strips.shifted('u1')).toEqual([])

    drop()
    expect(strips.onIntraTileReorder).not.toHaveBeenCalled()
  })
})
