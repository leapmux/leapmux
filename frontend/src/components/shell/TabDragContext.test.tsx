import { render } from '@solidjs/testing-library'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { clippedText } from '~/styles/shared.css'
import { classSelector } from '~/test-support/composedClass'
import { dragPreviewTooltip } from './AppShell.css'
import { SIDEBAR_PARENT_PREFIX, SIDEBAR_TAB_PREFIX, WORKSPACE_DROP_PREFIX } from './sectionDragUtils'
import { createEligibleParentDropId, renderSidebarTabOverlay, TabDragProvider, useOptionalTabDrag } from './TabDragContext'

let externalStart: ((e: { draggable: { id: string } | null }) => void) | undefined
let externalEnd: ((e: { draggable: { id: string } | null, droppable: { id: string } | null }) => void) | undefined

vi.mock('./SectionDragContext', () => ({
  useOptionalSectionDrag: () => ({
    hit: () => ({ id: `${WORKSPACE_DROP_PREFIX}ws-1`, fraction: 0.5 }),
    pointerInScroller: () => true,
    addExternalDragStartHandler: (fn: typeof externalStart) => {
      externalStart = fn
      return () => {
        externalStart = undefined
      }
    },
    addExternalDragHandler: (fn: typeof externalEnd) => {
      externalEnd = fn
      return () => {
        externalEnd = undefined
      }
    },
    addExternalOverlayRenderer: () => () => {},
  }),
}))

const LONG_TITLE = 'a-terminal-tab-title-far-wider-than-the-drag-preview-can-show'

describe('renderSidebarTabOverlay', () => {
  it('shows the tab title', () => {
    const { container } = render(() => renderSidebarTabOverlay('My tab'))
    expect(container.textContent).toBe('My tab')
  })

  it('wears the shared drag-preview chrome instead of an inline copy', () => {
    const { container } = render(() => renderSidebarTabOverlay('My tab'))
    expect(container.querySelector(classSelector(dragPreviewTooltip))).toBeTruthy()
  })

  /**
   * The clip belongs to the LABEL, not to the box around it.
   *
   * The inline copy this replaced put `text-overflow: ellipsis` on the flex
   * container, where the property does nothing -- it acts on a block
   * container's own inline content, never on a flex item. A long title was
   * therefore cut with no ellipsis to mark it.
   */
  it('puts the clip on the label, not on the flex container', () => {
    const { container } = render(() => renderSidebarTabOverlay(LONG_TITLE))

    const box = container.querySelector(classSelector(dragPreviewTooltip))!
    expect(box.className).not.toMatch(/clippedText/)

    const label = container.querySelector(classSelector(clippedText))!
    expect(label.tagName).toBe('SPAN')
    expect(label.textContent).toBe(LONG_TITLE)
  })
})

describe('createEligibleParentDropId', () => {
  it('withdraws a hovered target when a new state revision refuses it', () => {
    createRoot((dispose) => {
      const [allowed, setAllowed] = createSignal(true)
      const raw = () => `${SIDEBAR_PARENT_PREFIX}workspace:parent`
      const target = createEligibleParentDropId(
        raw,
        () => 'workspace',
        () => () => allowed(),
      )

      expect(target()).toBe(raw())
      setAllowed(false)
      expect(target()).toBeNull()
      dispose()
    })
  })
})

describe('TabDragProvider', () => {
  it('detaches a child tab to top level when dropped onto its own workspace row', () => {
    const onReparent = vi.fn()
    const onCrossWorkspaceMove = vi.fn()

    render(() => (
      <TabDragProvider
        archived={() => false}
        getOrder={() => ({
          row: () => ({ parent: 'parent', place: 'place', pinned: false, known: true, siblings: [] }),
          reorderPeers: () => [],
        }) as never}
        onReorder={vi.fn()}
        announce={vi.fn()}
        onCrossWorkspaceMove={onCrossWorkspaceMove}
        onReparent={onReparent}
        createReparentEligibility={() => parentId => parentId === ''}
      >
        <div />
      </TabDragProvider>
    ))

    externalStart!({
      draggable: { id: `${SIDEBAR_TAB_PREFIX}ws-1:1:child-tab` },
    })
    externalEnd!({
      draggable: { id: `${SIDEBAR_TAB_PREFIX}ws-1:1:child-tab` },
      droppable: { id: `${WORKSPACE_DROP_PREFIX}ws-1` },
    })

    expect(onReparent).toHaveBeenCalledWith('ws-1', '1:child-tab', '')
    expect(onCrossWorkspaceMove).not.toHaveBeenCalled()
  })

  it('uses O(1) hasReparentTarget in canStartTab without scanning order.tabs or calling createReparentEligibility', () => {
    const tabsSpy = vi.fn(() => ['1:a', '1:b'])
    const eligibilitySpy = vi.fn(() => () => true)
    const hasReparentTarget = vi.fn((_wsId: string, tabKey: string) => tabKey === '1:eligible')
    let drag!: ReturnType<typeof useOptionalTabDrag>

    function Capture() {
      drag = useOptionalTabDrag()
      return <div />
    }

    render(() => (
      <TabDragProvider
        archived={() => false}
        getOrder={() => ({
          row: () => undefined,
          reorderPeers: () => [],
          tabs: tabsSpy,
        }) as never}
        onReorder={vi.fn()}
        announce={vi.fn()}
        onReparent={vi.fn()}
        hasReparentTarget={hasReparentTarget}
        createReparentEligibility={eligibilitySpy}
      >
        <Capture />
      </TabDragProvider>
    ))

    expect(drag!.canStartTab('ws-1', '1:eligible')).toBe(true)
    expect(drag!.canStartTab('ws-1', '1:ineligible')).toBe(false)
    expect(hasReparentTarget).toHaveBeenCalledTimes(2)
    expect(eligibilitySpy).not.toHaveBeenCalled()
    expect(tabsSpy).not.toHaveBeenCalled()
  })
})
