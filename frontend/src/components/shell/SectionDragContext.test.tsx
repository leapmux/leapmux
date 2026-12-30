import type { SidebarDropIntent } from './sidebarDropIntent'
import { render, screen } from '@solidjs/testing-library'
import { SortableProvider } from '@thisbeyond/solid-dnd'
import { createSignal, Show } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createWorkspaceTabOrder } from '~/components/workspace/workspaceTabOrder'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { attachDragActivators } from '~/lib/dragActivators'
import { createGuardedSortableRow } from '~/lib/dragRow'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { flush } from '~/test-support/async'
import { pointerEvent } from '~/test-support/pointer'

import { createSidebarDroppable, SectionDragProvider } from './SectionDragContext'
import { findTabDroppableUnderPointer, SIDEBAR_PARENT_PREFIX, SIDEBAR_TAB_PREFIX, SIDEBAR_TOP_LEVEL_PREFIX, WORKSPACE_DROP_PREFIX } from './sectionDragUtils'
import { TabDragProvider, useTabDrag } from './TabDragContext'

async function setup(obstruction?: 'collapsed' | 'duplicate') {
  const [parentPinned, setParentPinned] = createSignal(false)
  const order = createWorkspaceTabOrder({
    workspaceId: 'ws',
    repoGitStore: createRepoGitStore(),
    get tabs() {
      return ['parent', 'child'].map(id => ({
        id,
        type: TabType.AGENT as const,
        workspaceId: 'ws',
        workerId: 'w',
        workingDir: '/repo',
        pinned: id === 'parent' && parentPinned(),
      }))
    },
  })
  const sourceId = `${SIDEBAR_TAB_PREFIX}ws:1:child`
  const parentId = `${SIDEBAR_PARENT_PREFIX}ws:parent`
  const onReorder = vi.fn()
  const onReparent = vi.fn()
  const announce = vi.fn()
  const [showParent, setShowParent] = createSignal(true)
  let source!: HTMLElement
  let visible!: HTMLElement
  let scroller!: HTMLDivElement
  let tabBar!: HTMLDivElement
  let intent!: () => SidebarDropIntent | undefined
  let parentCue!: () => string | null
  function Target(props: { id: string, hidden?: boolean }) {
    // oxlint-disable-next-line solid/reactivity -- each fixture's target identity is constant for its lifetime
    const target = createSidebarDroppable(props.id)
    return (
      <div
        data-tab-key="1:parent"
        ref={(el) => {
          if (!props.hidden)
            visible = el
          el.getBoundingClientRect = () => new DOMRect(0, 30.6, 100, 28)
          target(el)
        }}
      >
        <span>Parent</span>
      </div>
    )
  }
  function Rows() {
    const drag = useTabDrag()
    intent = drag.intent
    parentCue = drag.parentDropId
    const row = createGuardedSortableRow(sourceId, {}, 'y')
    attachDragActivators(() => source, row.bodyActivators, { touch: 'block' })
    return (
      <div ref={scroller} data-sidebar-scroller>
        <div ref={(el) => {
          source = el
          el.getBoundingClientRect = () => new DOMRect(0, 100, 100, 20)
          row.ref(el)
        }}
        />
        <Show when={obstruction === 'collapsed'}>
          <div style={{ visibility: 'hidden', overflow: 'clip' }}>
            <Target id={`${SIDEBAR_PARENT_PREFIX}collapsed:hidden`} hidden />
          </div>
        </Show>
        <Show when={showParent()}>
          <Target id={parentId} />
        </Show>
        <Show when={obstruction === 'duplicate'}>
          <div hidden><Target id={parentId} hidden /></div>
        </Show>
      </div>
    )
  }
  // Happy DOM reports no paint hit. Supply the browser's visible child while
  // the overlapping rows still report their measured rectangles.
  // oxlint-disable-next-line solid/reactivity -- the browser invokes the hit test at pointer events
  vi.spyOn(document, 'elementFromPoint').mockImplementation((x, y) => {
    if (x >= 100)
      return tabBar
    return showParent() && y >= 30.6 && y < 58.6 ? visible.firstElementChild : scroller
  })
  render(() => (
    <SectionDragProvider sections={() => []} activeWorkspaceId={() => 'active'} onMoveSection={() => {}} onMoveSectionServer={() => {}}>
      <TabDragProvider
        archived={() => false}
        announce={announce}
        getOrder={() => order}
        onReorder={onReorder}
        onReparent={onReparent}
        createReparentEligibility={() => id => id === 'parent'}
      >
        <SortableProvider ids={[sourceId]}><Rows /></SortableProvider>
        <div ref={tabBar} />
      </TabDragProvider>
    </SectionDragProvider>
  ))
  await flush()

  return {
    start: () => source.dispatchEvent(pointerEvent('pointerdown', { x: 50, y: 110 })),
    move: (y: number, pointerId = 1, x = 50) => document.dispatchEvent(pointerEvent('pointermove', { x, y, pointerId, isPrimary: pointerId === 1 })),
    release: (y: number) => document.dispatchEvent(pointerEvent('pointerup', { x: 50, y })),
    cancel: () => document.dispatchEvent(pointerEvent('pointercancel')),
    target: visible,
    removeAnchor: () => setShowParent(false),
    pinAnchor: () => setParentPinned(true),
    intent: () => intent(),
    parentCue: () => parentCue(),
    parentId,
    onReorder,
    onReparent,
    announce,
  }
}

describe('sidebar activation', () => {
  afterEach(() => vi.restoreAllMocks())

  it.each([
    { y: 37.3, expected: { kind: 'insert', anchor: '1:parent', after: false } },
    { y: 40, expected: { kind: 'parent', parentId: 'parent' } },
    { y: 57, expected: { kind: 'insert', anchor: '1:parent', after: true } },
  ])('shows and commits the intent on the activating move alone at y=$y', async ({ y, expected }) => {
    const drag = await setup()
    drag.start()
    drag.move(y)
    expect(drag.intent()).toEqual(expected)
    expect(drag.parentCue()).toBe(expected.kind === 'parent' ? drag.parentId : null)
    drag.release(y)
    if (expected.kind === 'parent') {
      expect(drag.onReparent).toHaveBeenCalledExactlyOnceWith('ws', '1:child', 'parent')
      expect(drag.onReorder).not.toHaveBeenCalled()
    }
    else {
      expect(drag.onReorder).toHaveBeenCalledExactlyOnceWith('ws', 'tab', '1:child', '1:parent', expected.after)
      expect(drag.onReparent).not.toHaveBeenCalled()
    }
  })

  it.each(['collapsed', 'duplicate'] as const)('uses the visible inactive sidebar row over a %s copy and ignores a secondary pointer', async (obstruction) => {
    const drag = await setup(obstruction)
    drag.start()
    drag.move(40)
    expect(drag.parentCue()).toBe(drag.parentId)
    drag.move(57, 2)
    expect(drag.parentCue()).toBe(drag.parentId)
    drag.release(40)
    expect(drag.onReparent).toHaveBeenCalledExactlyOnceWith('ws', '1:child', 'parent')
    expect(drag.onReorder).not.toHaveBeenCalled()
  })

  it('keeps a visible row and preview active over an aria-hidden grip', async () => {
    const drag = await setup()
    const grip = drag.target.firstElementChild!
    grip.setAttribute('aria-hidden', 'true')
    grip.setAttribute('data-drag-handle', '')
    drag.start()
    drag.move(57)
    expect(screen.getByTestId('sidebar-drag-preview')).toHaveTextContent('After')
    expect(drag.intent()).toMatchObject({ kind: 'insert', after: true })
    drag.release(57)
    expect(drag.onReorder).toHaveBeenCalledExactlyOnceWith('ws', 'tab', '1:child', '1:parent', true)
  })

  it('announces when the anchor disappears under a stationary pointer', async () => {
    const drag = await setup()
    drag.start()
    drag.move(57)
    expect(drag.intent()).toMatchObject({ kind: 'insert', anchor: '1:parent', after: true })
    drag.removeAnchor()
    drag.release(57)
    expect(drag.announce).toHaveBeenCalledExactlyOnceWith('The row changed. Try moving it again.')
    expect(drag.onReorder).not.toHaveBeenCalled()
  })

  it('refuses parenting when a hovered anchor changes pin state', async () => {
    const drag = await setup()
    drag.start()
    drag.move(40)
    expect(drag.parentCue()).toBe(drag.parentId)
    drag.pinAnchor()
    drag.release(40)
    expect(drag.announce).toHaveBeenCalledExactlyOnceWith('The row changed. Try moving it again.')
    expect(drag.onReparent).not.toHaveBeenCalled()
  })

  it('suspends the preview over the tab bar and restores it on reentry', async () => {
    const drag = await setup()
    drag.start()
    drag.move(40)
    const preview = () => screen.queryByTestId('sidebar-drag-preview')
    expect(preview()).toHaveTextContent('Make Child of')
    const initialTransform = preview()!.style.transform
    expect(initialTransform).toContain('translateX')
    drag.move(65)
    expect(preview()).toHaveTextContent('Tab')
    drag.move(40, 1, 150)
    expect(preview()).not.toBeInTheDocument()
    drag.move(40)
    expect(preview()).toHaveTextContent('Make Child of')
    expect(preview()?.style.transform).toBe(initialTransform)
    drag.release(40)
    expect(preview()).not.toBeInTheDocument()
    expect(drag.onReparent).toHaveBeenCalledExactlyOnceWith('ws', '1:child', 'parent')
  })

  it.each(['whitespace', 'cancel'])('clears the cue without committing after %s', async (exit) => {
    const drag = await setup()
    drag.start()
    drag.move(40)
    expect(drag.parentCue()).toBe(drag.parentId)
    if (exit === 'whitespace') {
      drag.move(65)
      expect(drag.intent()).toBeUndefined()
      drag.release(65)
    }
    else {
      drag.cancel()
    }
    expect(drag.parentCue()).toBeNull()
    expect(drag.onReorder).not.toHaveBeenCalled()
    expect(drag.onReparent).not.toHaveBeenCalled()
    expect(drag.announce).not.toHaveBeenCalled()
  })
})

describe('findTabDroppableUnderPointer', () => {
  const box = (sidebarTarget: string | undefined, top: number, height: number, left = 0, width = 249) => {
    const node = document.createElement('div')
    node.getBoundingClientRect = () => new DOMRect(left, top, width, height)
    return { node, data: { sidebarTarget } }
  }

  it('restricts exact containment to the painted sidebar target', () => {
    const workspace = box(`${WORKSPACE_DROP_PREFIX}ws-1`, 100, 28)
    const place = box(`${SIDEBAR_TOP_LEVEL_PREFIX}ws-1:repo`, 128, 28)
    const leaf = box(`${SIDEBAR_PARENT_PREFIX}ws-1:parent`, 156, 28)
    const tabBar = box(undefined, 40, 34, 250, 550)
    const tab = box(undefined, 40, 34, 256, 144)
    const all = [tab, tabBar, workspace, place, leaf]
    const hit = (x: number, y: number, painted: Element | null) => findTabDroppableUnderPointer(all, { x, y }, painted)?.target

    expect(hit(10, 114, workspace.node)).toBe(workspace)
    expect(hit(249, 100, workspace.node)).toBeUndefined()
    expect(hit(10, 128, workspace.node)).toBeUndefined()
    expect(hit(10, 128, place.node)).toBe(place)
    expect(hit(120, 140, place.node)).toBe(place)
    expect(hit(120, 170, leaf.node)).toBe(leaf)
    expect(hit(300, 50, tabBar.node)).toBeUndefined()
    expect(hit(300, 50, tab.node)).toBeUndefined()
    expect(hit(120, 170, null)).toBeUndefined()
    const icon = document.createElement('span')
    icon.setAttribute('aria-hidden', 'true')
    leaf.node.append(icon)
    expect(hit(120, 170, icon)).toBe(leaf)
    leaf.node.setAttribute('aria-hidden', 'true')
    expect(hit(120, 170, icon)).toBeUndefined()
  })
})
