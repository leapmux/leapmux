import { render } from '@solidjs/testing-library'
import { createDroppable, SortableProvider } from '@thisbeyond/solid-dnd'
import { describe, expect, it, vi } from 'vitest'
import { createWorkspaceTabOrder } from '~/components/workspace/workspaceTabOrder'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { attachDragActivators } from '~/lib/dragActivators'
import { createGuardedSortableRow } from '~/lib/dragRow'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { flush } from '~/test-support/async'
import { pointerEvent } from '~/test-support/pointer'

import { SectionDragProvider } from './SectionDragContext'
import { SIDEBAR_PARENT_PREFIX, SIDEBAR_TAB_PREFIX } from './sectionDragUtils'
import { TabDragProvider, useTabDrag } from './TabDragContext'

describe('sidebar activation', () => {
  it.each([31, 40, 49])('shows and commits the intent on the activating move alone at y=%i', async (y) => {
    const onReorder = vi.fn()
    const order = createWorkspaceTabOrder({
      workspaceId: 'ws',
      repoGitStore: createRepoGitStore(),
      tabs: ['parent', 'child'].map(id => ({ id, type: TabType.AGENT, workspaceId: 'ws', workerId: 'w', workingDir: '/repo' })),
    })
    const sourceId = `${SIDEBAR_TAB_PREFIX}ws:1:child`
    const parentId = `${SIDEBAR_PARENT_PREFIX}ws:parent`
    const onReparent = vi.fn()
    let source!: HTMLElement
    let cue!: () => string | null | undefined
    function Rows() {
      const drag = useTabDrag()
      cue = () => drag.parentDropId() ?? drag.intent()?.kind
      const row = createGuardedSortableRow(sourceId, {}, 'y')
      const target = createDroppable(parentId)
      attachDragActivators(() => source, row.bodyActivators, { touch: 'block' })
      return (
        <>
          <div ref={(el) => {
            source = el
            el.getBoundingClientRect = () => new DOMRect(0, 100, 100, 20)
            row.ref(el)
          }}
          />
          <div
            data-tab-key="1:parent"
            ref={(el) => {
              el.getBoundingClientRect = () => new DOMRect(0, 30, 100, 20)
              target(el)
            }}
          />
        </>
      )
    }
    render(() => (
      <SectionDragProvider sections={() => []} activeWorkspaceId={() => 'ws'} onMoveSection={() => {}} onMoveSectionServer={() => {}}>
        <TabDragProvider
          archived={() => false}
          announce={vi.fn()}
          getOrder={() => order}
          onReorder={onReorder}
          onReparent={onReparent}
          createReparentEligibility={() => id => id === 'parent'}
        >
          <SortableProvider ids={[sourceId]}><Rows /></SortableProvider>
        </TabDragProvider>
      </SectionDragProvider>
    ))
    await flush()
    source.dispatchEvent(pointerEvent('pointerdown', { x: 50, y: 110, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 50, y, pointerType: 'mouse' }))
    expect(cue()).toBe(y === 40 ? parentId : 'insert')
    document.dispatchEvent(pointerEvent('pointerup', { x: 50, y, pointerType: 'mouse' }))
    if (y !== 40) {
      expect(onReorder).toHaveBeenCalledExactlyOnceWith('ws', 'tab', '1:child', '1:parent', y > 40)
      expect(onReparent).not.toHaveBeenCalled()
      return
    }
    expect(onReparent).toHaveBeenCalledExactlyOnceWith('ws', '1:child', 'parent')
  })
})
