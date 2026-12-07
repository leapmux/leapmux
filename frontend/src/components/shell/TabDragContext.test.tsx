import { render } from '@solidjs/testing-library'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { clippedText } from '~/styles/shared.css'
import { classSelector } from '~/test-support/composedClass'
import { dragPreviewTooltip } from './AppShell.css'
import { SIDEBAR_PARENT_PREFIX, SIDEBAR_TAB_PREFIX } from './sectionDragUtils'
import { createEligibleParentDropId, renderSidebarTabOverlay, TabDragProvider, WORKSPACE_DROP_PREFIX } from './TabDragContext'

let externalStart: ((e: { draggable: { id: string } | null }) => void) | undefined
let externalEnd: ((e: { draggable: { id: string } | null, droppable: { id: string } | null }) => void) | undefined

vi.mock('./SectionDragContext', () => ({
  useOptionalSectionDrag: () => ({
    addExternalDragStartHandler: (fn: typeof externalStart) => {
      externalStart = fn
      return () => {
        externalStart = undefined
      }
    },
    addExternalDragOverHandler: () => () => {},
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
  it('reorders tabs within a tile and passes nearTabKey on cross-tile tab-bar drops when lookupWorkspaceIdForTab is set', () => {
    const onIntraTileReorder = vi.fn()
    const onCrossTileMove = vi.fn()
    const onCrossWorkspaceMove = vi.fn()
    const tileMap: Record<string, string> = {
      '1:tab-a': 'tile-1',
      '1:tab-b': 'tile-1',
      '1:tab-c': 'tile-2',
    }

    render(() => (
      <TabDragProvider
        onIntraTileReorder={onIntraTileReorder}
        onCrossTileMove={onCrossTileMove}
        onCrossWorkspaceMove={onCrossWorkspaceMove}
        lookupTileIdForTab={key => tileMap[key]}
        lookupWorkspaceIdForTab={() => 'ws-1'}
        renderDragOverlay={() => <span />}
      >
        <div />
      </TabDragProvider>
    ))

    externalStart!({
      draggable: { id: '1:tab-a' },
    })
    externalEnd!({
      draggable: { id: '1:tab-a' },
      droppable: { id: '1:tab-b' },
    })
    expect(onIntraTileReorder).toHaveBeenCalledWith('tile-1', '1:tab-a', '1:tab-b')

    externalStart!({
      draggable: { id: '1:tab-a' },
    })
    externalEnd!({
      draggable: { id: '1:tab-a' },
      droppable: { id: '1:tab-c' },
    })
    expect(onCrossTileMove).toHaveBeenCalledWith('tile-1', 'tile-2', '1:tab-a', '1:tab-c')
    expect(onCrossWorkspaceMove).not.toHaveBeenCalled()
  })

  it('detaches a child tab to top level when dropped onto its own workspace row', () => {
    const onReparent = vi.fn()
    const onCrossWorkspaceMove = vi.fn()

    render(() => (
      <TabDragProvider
        onIntraTileReorder={vi.fn()}
        onCrossTileMove={vi.fn()}
        onCrossWorkspaceMove={onCrossWorkspaceMove}
        onReparent={onReparent}
        createReparentEligibility={() => parentId => parentId === ''}
        lookupTileIdForTab={() => 'tile-1'}
        lookupWorkspaceIdForTab={() => 'ws-1'}
        renderDragOverlay={() => <span />}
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
})
