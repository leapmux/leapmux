import type { Component } from 'solid-js'
import type { Tab, TabItemOps } from '~/stores/tab.types'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { DragDropProvider, useDragDropContext } from '@thisbeyond/solid-dnd'
import { createSignal } from 'solid-js'
import { afterEach, expect, it, vi } from 'vitest'
import { SectionDragProvider } from '~/components/shell/SectionDragContext'
import { SIDEBAR_TOP_LEVEL_PREFIX } from '~/components/shell/sectionDragUtils'
import { TabDragProvider } from '~/components/shell/TabDragContext'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { CheckoutPinsContext, createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { settle } from '~/test-support/async'
import { pointerEvent } from '~/test-support/pointer'
import { withPreferences } from '~/test-support/preferencesProvider'
import { TestWorkspaceTabTree } from '~/test-support/TestWorkspaceTabTree'
import { directoryPlaceKey } from './branchKeys'
import { setTabSortOrder } from './workspaceListState'
import { createWorkspaceTabOrder } from './workspaceTabOrder'
import { leafNode, placeRow } from './workspaceTabTree.css'

afterEach(() => vi.restoreAllMocks())

it('registers a populated place with the drag provider until its last tab leaves', async () => {
  const workspaceId = 'workspace'
  const workerId = 'worker'
  const path = '/docs'
  const tab: Tab = {
    id: 'tab',
    type: TabType.TERMINAL,
    workspaceId,
    workerId,
    workingDir: path,
  }
  const [tabs, setTabs] = createSignal<Tab[]>([tab])
  const dropId = `${SIDEBAR_TOP_LEVEL_PREFIX}${workspaceId}:${directoryPlaceKey(workerId, path)}`
  let registered = () => undefined as HTMLElement | undefined
  const ObserveDrop: Component = () => {
    const [state] = useDragDropContext()!
    registered = () => Object.values(state.droppables).find(drop => drop.data.sidebarTarget === dropId)?.node
    return null
  }
  render(withPreferences(() => {
    const repoGitStore = createRepoGitStore()
    const pins = createCheckoutPinsStore({
      online: () => true,
      visible: () => false,
      repoGit: repoGitStore,
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    pins.forWorkspace = () => [
      {
        pinId: 'pin',
        workerId,
        path,
        state: 'ready',
      },
    ]
    return (
      <DragDropProvider>
        <ObserveDrop />
        <CheckoutPinsContext.Provider value={pins}>
          <TestWorkspaceTabTree
            tabs={tabs()}
            workspaceId={workspaceId}
            activeTabKey={null}
            onTabClick={vi.fn()}
            repoGitStore={repoGitStore}
            isLocalWorkerFn={() => false}
            isWorkerStreamOnline={() => true}
          />
        </CheckoutPinsContext.Provider>
      </DragDropProvider>
    )
  }))

  const row = screen.getByTestId('tab-tree-directory-group')
  expect(registered()).toBe(row)
  setTabs([])
  // The drag provider removes registrations in a microtask.
  await Promise.resolve()
  expect(screen.getByTestId('tab-tree-directory-group')).toBe(row)
  expect(registered()).toBeUndefined()
  setTabs([tab])
  expect(screen.getByTestId('tab-tree-directory-group')).toBe(row)
  expect(registered()).toBe(row)
})

function renderArrangement(tabs: Tab[], archived = false, canDetach = false) {
  const onReorder = vi.fn()
  const repoGitStore = createRepoGitStore()
  const [rows, setRows] = createSignal(tabs)
  const workspaceId = 'workspace'
  const pending = () => 'offline' as const
  render(withPreferences(() => {
    const order = createWorkspaceTabOrder({
      workspaceId,
      repoGitStore,
      get tabs() { return rows() },
      resolvePendingReason: pending,
    })
    return (
      <SectionDragProvider sections={() => []} activeWorkspaceId={() => workspaceId} onMoveSection={() => {}} onMoveSectionServer={() => {}}>
        <TabDragProvider
          archived={() => archived}
          getOrder={() => order}
          announce={vi.fn()}
          onReorder={onReorder}
          onReparent={vi.fn()}
          createReparentEligibility={(_workspace, key) => parent => canDetach && key === '1:two' && !parent}
        >
          <TestWorkspaceTabTree
            tabs={rows()}
            order={order}
            workspaceId={workspaceId}
            archived={archived}
            activeTabKey={null}
            onTabClick={vi.fn()}
            repoGitStore={repoGitStore}
            resolvePendingReason={pending}
            isLocalWorkerFn={() => false}
            isWorkerStreamOnline={() => true}
          />
        </TabDragProvider>
      </SectionDragProvider>
    )
  }))
  return { onReorder, setRows }
}

it('omits the grip for a single active root without any drag intent', () => {
  setTabSortOrder({ key: 'title', direction: 'asc' })
  renderArrangement([{ id: 'one', title: 'One', type: TabType.AGENT, workspaceId: 'workspace', workerId: 'w', workingDir: '/docs' }])
  expect(screen.queryByTestId('sidebar-tab-drag-handle')).toBeNull()
})

it('keeps a child grip for detach under automatic sorting', () => {
  setTabSortOrder({ key: 'title', direction: 'asc' })
  const parent = { id: 'one', title: 'One', type: TabType.AGENT as const, workspaceId: 'workspace', workerId: 'w', workingDir: '/docs' }
  renderArrangement([parent, { ...parent, id: 'two', title: 'Two', parentTabId: 'one' }], false, true)
  expect(screen.queryAllByTestId('sidebar-tab-drag-handle')).toHaveLength(1)
})

it('keeps cold archived roots in Pending without permitting their reorder', async () => {
  setTabSortOrder({ key: 'manual', direction: 'asc' })
  const tabs = ['one', 'two'].map((id): Tab => ({ id, title: id, type: TabType.AGENT, workspaceId: 'workspace', workerId: 'w' }))
  const { onReorder, setRows } = renderArrangement(tabs, true)
  const first = screen.getByText('one').closest<HTMLElement>('[data-tab-key]')!
  fireEvent.keyDown(first, { key: 'ArrowDown', altKey: true })
  expect(onReorder).not.toHaveBeenCalled()
  expect(screen.queryAllByTestId('sidebar-tab-drag-handle')).toHaveLength(0)

  setRows(tabs.map(tab => ({ ...tab, workingDir: '/docs' })))
  await settle()
  const resolved = screen.getByText('one').closest<HTMLElement>('[data-tab-key]')!
  fireEvent.keyDown(resolved, { key: 'ArrowDown', altKey: true })
  expect(onReorder).toHaveBeenCalledExactlyOnceWith('workspace', 'tab', '1:one', '1:two', true)
  expect(screen.queryAllByTestId('sidebar-tab-drag-handle')).toHaveLength(2)
})

it('holds the painted layout through a peer rank edit and commits against the same anchor', async () => {
  setTabSortOrder({ key: 'manual', direction: 'asc' })
  const tabs = ['a', 'b', 'c', 'd'].map((id): Tab => ({
    id,
    type: TabType.AGENT,
    workspaceId: 'workspace',
    workerId: 'w',
    workingDir: '/docs',
    position: id,
  }))
  const { onReorder, setRows } = renderArrangement(tabs)
  await settle()
  const tree = screen.getByTestId('workspace-tab-tree')
  const rendered = () => Array.from(tree.querySelectorAll<HTMLElement>('[data-tab-id]'))
  // Model the browser's layout from the DOM order, including after a rank edit.
  for (const row of rendered()) {
    row.getBoundingClientRect = () => new DOMRect(0, rendered().indexOf(row) * 28, 100, 28)
  }
  vi.spyOn(document, 'elementFromPoint').mockImplementation((_x, y) => rendered()[Math.floor(y / 28)] ?? null)
  const [, anchor,, source] = rendered()
  source!.dispatchEvent(pointerEvent('pointerdown', { x: 50, y: 93 }))
  document.dispatchEvent(pointerEvent('pointermove', { x: 50, y: 30 }))
  expect(anchor).toHaveAttribute('data-insert', 'before')
  setRows(tabs.map(tab => tab.id === 'c' ? { ...tab, position: 'an' } : tab))
  expect(rendered().map(row => row.dataset.tabId)).toEqual(['a', 'b', 'c', 'd'])
  document.dispatchEvent(pointerEvent('pointermove', { x: 51, y: 31 }))
  expect(anchor).toHaveAttribute('data-insert', 'before')
  document.dispatchEvent(pointerEvent('pointerup', { x: 51, y: 31 }))
  expect(onReorder).toHaveBeenCalledExactlyOnceWith('workspace', 'tab', '1:d', '1:b', false)
  expect(rendered().map(row => row.dataset.tabId)).toEqual(['a', 'c', 'b', 'd'])
})

it.each(['before', 'parent', 'after'] as const)('renders the real %s cue on the activating move before layout changes', async (cue) => {
  const workspaceId = 'workspace'
  const repoGitStore = createRepoGitStore()
  const tab = (id: string, position: string, parentTabId?: string): Tab => ({
    id,
    title: id,
    type: TabType.AGENT,
    workspaceId,
    workerId: 'w',
    workingDir: '/docs',
    position,
    ...(parentTabId && { parentTabId }),
  })
  const parent = tab('parent', 'b')
  const source = tab('source', 'a')
  const children = Array.from({ length: 60 }, (_, i) => tab(`child-${i}`, 'm', parent.id))
  const [tabs, setTabs] = createSignal([source, parent, ...children, tab('last', 'z')])
  const [focusRequest, setFocusRequest] = createSignal<TabItemOps['sidebarFocusRequest']>()
  const scroller = document.createElement('div')
  Object.defineProperty(scroller, 'clientHeight', { value: 175 })
  const order = () => screen.getByTestId('workspace-tab-tree')
  const row = (id: string) => order().querySelector<HTMLElement>(`[data-tab-id="${id}"]`)
  const visible = (event: string, y: number) => document.dispatchEvent(pointerEvent(event, { x: 50, y }))
  const onReorder = vi.fn((_workspaceId, _kind, _key, _anchor, after: boolean) => {
    setTabs(all => all.map(entry => entry.id === 'source' ? { ...entry, position: after ? 'c' : 'a' } : entry))
    setFocusRequest({ workspaceId, tabKey: '1:source', focus: true })
  })
  const onReparent = vi.fn(() => setTabs(all => all.map(entry =>
    entry.id === 'source' ? { ...entry, parentTabId: parent.id } : entry)))
  const announce = vi.fn()
  setTabSortOrder({ key: 'manual', direction: 'asc' })
  render(withPreferences(() => {
    const ordered = createWorkspaceTabOrder({
      workspaceId,
      get tabs() { return tabs() },
      repoGitStore,
    })
    return (
      <SectionDragProvider sections={() => []} activeWorkspaceId={() => workspaceId} onMoveSection={() => {}} onMoveSectionServer={() => {}}>
        <TabDragProvider
          archived={() => false}
          getOrder={() => ordered}
          announce={announce}
          onReorder={onReorder}
          onReparent={onReparent}
          createReparentEligibility={() => id => id === parent.id}
        >
          <TestWorkspaceTabTree
            workspaceId={workspaceId}
            tabs={tabs()}
            order={ordered}
            scroller={() => scroller}
            activeTabKey="1:parent"
            onTabClick={vi.fn()}
            tabItemOps={{
              get sidebarFocusRequest() { return focusRequest() },
              onSidebarRevealHandled: () => setFocusRequest(undefined),
            }}
            repoGitStore={repoGitStore}
            isLocalWorkerFn={() => false}
            isWorkerStreamOnline={() => true}
          />
        </TabDragProvider>
      </SectionDragProvider>
    )
  }))
  await settle()
  const anchor = row('parent')!
  const dragged = row('source')!
  expect(anchor).toHaveClass(leafNode)
  expect(order().querySelector(`.${placeRow}`)).toBeInTheDocument()
  expect(order().querySelector('[data-tab-id="child-59"]')).toBeNull()
  anchor.getBoundingClientRect = () => new DOMRect(0, 30.6, 110, 28)
  dragged.getBoundingClientRect = () => new DOMRect(0, 100, 110, 28)
  const rects = Object.assign([dragged.getBoundingClientRect()], { item: (i: number) => i === 0 ? dragged.getBoundingClientRect() : null })
  vi.spyOn(HTMLElement.prototype, 'getClientRects').mockReturnValue(rects)
  vi.spyOn(document, 'elementFromPoint').mockReturnValue(anchor)
  dragged.dispatchEvent(pointerEvent('pointerdown', { x: 50, y: 110 }))
  const y = { before: 37.3, parent: 40, after: 57 }[cue]
  visible('pointermove', y)
  expect(onReorder).not.toHaveBeenCalled()
  expect(onReparent).not.toHaveBeenCalled()
  if (cue === 'parent') {
    expect(anchor).toHaveAttribute('data-parent-drop')
    expect(anchor).toHaveTextContent('Make Child')
  }
  else if (cue === 'before') {
    expect(anchor).toHaveAttribute('data-insert', 'before')
  }
  else {
    const gap = order().querySelector<HTMLElement>('[data-unmounted-drop-cue]')
    // Manual rank ties use bytewise IDs, so child-9 is the last descendant.
    expect(gap).toHaveAttribute('data-unmounted-drop-cue', 'tab:1:child-9')
    expect(gap!.style.top).not.toBe('0px')
    expect(order().querySelectorAll('[data-insert], [data-unmounted-drop-cue]')).toHaveLength(1)
  }
  visible('pointerup', y)
  expect(order().querySelector('[data-insert], [data-unmounted-drop-cue], [data-parent-drop]')).toBeNull()
  expect(row('parent')).toBe(anchor)
  expect(anchor).toHaveAttribute('aria-current', 'true')
  if (cue === 'parent') {
    expect(onReparent).toHaveBeenCalledExactlyOnceWith(workspaceId, '1:source', 'parent')
    expect(row('source')).toHaveAttribute('data-parent-tab-id', 'parent')
    expect(onReorder).not.toHaveBeenCalled()
  }
  else {
    expect(onReorder).toHaveBeenCalledExactlyOnceWith(workspaceId, 'tab', '1:source', '1:parent', cue === 'after')
    await waitFor(() => expect(row('source')).toHaveFocus())
    expect(onReparent).not.toHaveBeenCalled()
  }
})

it('retains the dragged directory while the row window scrolls and releases it on cancellation', async () => {
  const scroller = document.createElement('div')
  Object.defineProperty(scroller, 'clientHeight', { value: 175 })
  const workspaceId = 'workspace'
  const tabs = Array.from({ length: 60 }, (_, index): Tab => ({
    id: String(index),
    type: TabType.FILE,
    workspaceId,
    workerId: 'worker',
    workingDir: `/folder-${String(index).padStart(2, '0')}`,
  }))
  const onReorder = vi.fn()
  render(withPreferences(() => {
    const repoGitStore = createRepoGitStore()
    const order = createWorkspaceTabOrder({ workspaceId, tabs, repoGitStore })
    order.locations = { identity: () => undefined, movable: () => true, order: () => new Map(), move: vi.fn() }
    return (
      <SectionDragProvider sections={() => []} activeWorkspaceId={() => workspaceId} onMoveSection={() => {}} onMoveSectionServer={() => {}}>
        <TabDragProvider getOrder={() => order} archived={() => false} announce={vi.fn()} onReorder={onReorder}>
          <TestWorkspaceTabTree
            tabs={tabs}
            workspaceId={workspaceId}
            order={order}
            repoGitStore={repoGitStore}
            activeTabKey={null}
            scroller={() => scroller}
            onTabClick={vi.fn()}
            isLocalWorkerFn={() => false}
            isWorkerStreamOnline={() => true}
          />
        </TabDragProvider>
      </SectionDragProvider>
    )
  }))
  await settle()
  const [first, source, peer] = screen.getAllByTestId('tab-tree-directory-group')
  source!.getBoundingClientRect = () => new DOMRect(0, 60, 100, 28)
  first!.getBoundingClientRect = () => new DOMRect(0, 0, 100, 28)
  vi.spyOn(document, 'elementFromPoint').mockReturnValue(first!)
  source!.dispatchEvent(pointerEvent('pointerdown', { x: 50, y: 70 }))
  document.dispatchEvent(pointerEvent('pointermove', { x: 50, y: 5 }))
  expect(first).toHaveAttribute('data-insert', 'before')
  scroller.scrollTop = 1400
  fireEvent.scroll(scroller)
  expect(peer).not.toBeInTheDocument()
  expect(source).toBeInTheDocument()
  document.dispatchEvent(pointerEvent('pointercancel'))
  await waitFor(() => expect(source).not.toBeInTheDocument())
  expect(onReorder).not.toHaveBeenCalled()
})
