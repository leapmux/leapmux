import type { JSX } from 'solid-js'
import type { GuardedDragRow } from '~/lib/dragRow'
import { render } from '@solidjs/testing-library'
import { createDroppable, SortableProvider } from '@thisbeyond/solid-dnd'
import { createSignal, For } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { attachDragActivators } from '~/lib/dragActivators'
import { createGuardedSortableRow } from '~/lib/dragRow'
import { flush } from '~/test-support/async'
import { pointerEvent } from '~/test-support/pointer'
import { SectionDragProvider } from './SectionDragContext'
import { SIDEBAR_TAB_PREFIX, TABBAR_ZONE_PREFIX } from './sectionDragUtils'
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
    <SectionDragProvider sections={() => []} activeWorkspaceId={() => 'ws-1'} onMoveSection={() => {}} onMoveSectionServer={() => {}}>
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

  it('excludes hidden warm workspace tab bars and sortables from drag collision hit-testing', async () => {
    const [activeWorkspaceId, setActiveWorkspaceId] = createSignal<string | null>('ws-active')
    const onIntraTileReorder = vi.fn()
    const onCrossTileMove = vi.fn()
    const tileOf = new Map<string, string>([
      ['active-u1', 'tile-active'],
      ['active-u2', 'tile-active'],
      ['hidden-u1', 'tile-hidden'],
      ['hidden-u2', 'tile-hidden'],
    ])
    const rows = new Map<string, HTMLElement>()

    function OverlappingRow(props: { id: string, tileId: string, workspaceId: string, left: number }): JSX.Element {
      /* oxlint-disable solid/reactivity -- test row identity and geometry are static */
      const left = props.left
      const row = createGuardedSortableRow(props.id, {
        tileId: props.tileId,
        workspaceId: props.workspaceId,
        pinned: false,
      }, 'x')
      /* oxlint-enable solid/reactivity */
      let rowEl!: HTMLDivElement
      attachDragActivators(() => rowEl, row.bodyActivators, { touch: 'block' })
      return (
        <div
          ref={(el) => {
            rowEl = el
            el.getBoundingClientRect = () => new DOMRect(left, 0, ROW_WIDTH_PX, 20)
            row.ref(el)
            rows.set(props.id, el)
          }}
        />
      )
    }

    function TabBarZone(props: { tileId: string, workspaceId: string }): JSX.Element {
      /* oxlint-disable solid/reactivity -- test zone identity is static */
      const droppable = createDroppable(`${TABBAR_ZONE_PREFIX}${props.tileId}`, {
        workspaceId: props.workspaceId,
      })
      /* oxlint-enable solid/reactivity */
      return (
        <div
          ref={(el) => {
            el.getBoundingClientRect = () => new DOMRect(0, 0, ROW_WIDTH_PX * 2, 20)
            droppable(el)
          }}
        />
      )
    }

    function SidebarDragItem(props: { id: string, workspaceId: string }): JSX.Element {
      // oxlint-disable-next-line solid/reactivity -- test item identity is static
      const key = `${SIDEBAR_TAB_PREFIX}${props.workspaceId}:${props.id}`
      const row = createGuardedSortableRow(key, {}, 'y')
      let el!: HTMLDivElement
      attachDragActivators(() => el, row.bodyActivators, { touch: 'block' })
      return (
        <div
          ref={(node) => {
            el = node
            node.getBoundingClientRect = () => new DOMRect(0, 100, ROW_WIDTH_PX, 20)
            row.ref(node)
            rows.set(key, node)
          }}
        />
      )
    }

    render(() => (
      <SectionDragProvider sections={() => []} activeWorkspaceId={activeWorkspaceId} onMoveSection={() => {}} onMoveSectionServer={() => {}}>
        <TabDragProvider
          onIntraTileReorder={onIntraTileReorder}
          onCrossTileMove={onCrossTileMove}
          lookupTileIdForTab={id => tileOf.get(id)}
          renderDragOverlay={() => <span />}
        >
          {/* Mount the hidden warm workspace FIRST so naive hit-testing would pick it before the active layer. */}
          <TabBarZone tileId="tile-hidden" workspaceId="ws-hidden" />
          <SortableProvider ids={['hidden-u1', 'hidden-u2']}>
            <OverlappingRow id="hidden-u1" tileId="tile-hidden" workspaceId="ws-hidden" left={0} />
            <OverlappingRow id="hidden-u2" tileId="tile-hidden" workspaceId="ws-hidden" left={ROW_WIDTH_PX} />
          </SortableProvider>

          <TabBarZone tileId="tile-active" workspaceId="ws-active" />
          <SortableProvider ids={['active-u1', 'active-u2']}>
            <OverlappingRow id="active-u1" tileId="tile-active" workspaceId="ws-active" left={0} />
            <OverlappingRow id="active-u2" tileId="tile-active" workspaceId="ws-active" left={ROW_WIDTH_PX} />
          </SortableProvider>

          <SortableProvider ids={[`${SIDEBAR_TAB_PREFIX}ws-other:sidebar-tab`]}>
            <SidebarDragItem id="sidebar-tab" workspaceId="ws-other" />
          </SortableProvider>
        </TabDragProvider>
      </SectionDragProvider>
    ))
    await flush()

    // Drag active-u1 onto x=150 (shared by hidden-u2 and active-u2): must reorder within tile-active, never cross-move to tile-hidden.
    const activeU1 = rows.get('active-u1')!
    activeU1.dispatchEvent(pointerEvent('pointerdown', { x: 50, y: 10, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 70, y: 10, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 150, y: 10, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 150, y: 10, pointerType: 'mouse' }))

    expect(onCrossTileMove).not.toHaveBeenCalled()
    expect(onIntraTileReorder).toHaveBeenCalledExactlyOnceWith('tile-active', 'active-u1', 'active-u2')

    // Drag a sidebar tab onto the overlapping tabbar zones (x=50, y=10): must hit tile-active, not tile-hidden.
    tileOf.set('sidebar-tab', 'tile-other')
    const sidebarEl = rows.get(`${SIDEBAR_TAB_PREFIX}ws-other:sidebar-tab`)!
    sidebarEl.dispatchEvent(pointerEvent('pointerdown', { x: 50, y: 110, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 50, y: 90, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 50, y: 10, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 50, y: 10, pointerType: 'mouse' }))

    expect(onCrossTileMove).toHaveBeenCalledExactlyOnceWith('tile-other', 'tile-active', 'sidebar-tab', null)

    // Flipping active workspace switches collision eligibility to ws-hidden.
    setActiveWorkspaceId('ws-hidden')
    onCrossTileMove.mockClear()
    sidebarEl.dispatchEvent(pointerEvent('pointerdown', { x: 50, y: 110, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 50, y: 90, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 50, y: 10, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 50, y: 10, pointerType: 'mouse' }))

    expect(onCrossTileMove).toHaveBeenCalledExactlyOnceWith('tile-other', 'tile-hidden', 'sidebar-tab', null)
  })
})
