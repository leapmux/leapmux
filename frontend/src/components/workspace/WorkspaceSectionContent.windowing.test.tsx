import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { render, screen, within } from '@solidjs/testing-library'
import { DragDropProvider } from '@thisbeyond/solid-dnd'
import { createSignal } from 'solid-js'
import { expect, it, onTestFinished, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { spaced } from '~/lib/lexorank'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { withPreferences } from '~/test-support/preferencesProvider'
import { installControllableResizeObserver, triggerResizeObservers } from '~/test-support/resizeObserverStub'
import { setWorkspacesExpanded } from './expandedWorkspaces'
import { WorkspaceSectionContent } from './WorkspaceSectionContent'
import { createWorkspaceTabOrder } from './workspaceTabOrder'

it.each([2, 3])('remeasures %i keyed workspace trees after a reorder without a resize', async (count) => {
  const original = globalThis.ResizeObserver
  installControllableResizeObserver()
  onTestFinished(() => {
    globalThis.ResizeObserver = original
  })
  const sizes = new Map([['short', 60], ['long', 150], ['middle', 240]] as const)
  const ids = [...sizes.keys()].slice(0, count)
  const ranks = spaced(240)
  const tabs = new Map<string, Tab[]>(ids.map(id => [id, Array.from({ length: sizes.get(id)! }, (_, i): Tab => ({
    type: TabType.AGENT,
    id: `${id}-${i}`,
    workerId: 'worker',
    workspaceId: id,
    workingDir: '/repo',
    tileId: 'tile',
    position: ranks[i]!,
  }))]))
  const [order, reorder] = createSignal(ids)
  const scroller = document.createElement('div')
  Object.defineProperty(scroller, 'clientHeight', { value: 200 })
  document.body.append(scroller)
  onTestFinished(() => scroller.remove())
  setWorkspacesExpanded(ids, true)
  const git = createRepoGitStore()
  render(withPreferences(() => (
    <DragDropProvider>
      <WorkspaceSectionContent
        workspaces={order().map(id => create(WorkspaceSchema, { id }))}
        titleOf={ws => ({ kind: 'known', title: ws.id, changeId: '' })}
        sectionId="workspaces"
        sectionName="Workspaces"
        scroller={() => scroller}
        activeWorkspaceId={null}
        displayedTabKey={null}
        getTabsForWorkspace={id => tabs.get(id)!}
        getWorkspaceTabOrder={id => createWorkspaceTabOrder({ workspaceId: id, get tabs() { return tabs.get(id)! }, repoGitStore: git })}
        getTabMru={() => undefined}
        repoGitStore={git}
        isArchived={() => false}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        isWorkspaceLoading={() => false}
        onRename={() => {}}
        onSetPinned={() => {}}
        onArchive={() => {}}
        onUnarchive={() => {}}
        onDelete={() => {}}
        onSelect={() => {}}
        onTabClick={() => {}}
      />
    </DragDropProvider>
  )), { container: scroller })
  const tree = (id: string) => within(screen.getByTestId(`workspace-children-${id}`)).getByTestId('workspace-tab-tree')
  const trees = ids.map(tree)
  const height = (i: number) => 28 * (tabs.get(ids[i]!)!.length + 1)
  const reads = trees.map((el, i) => vi.spyOn(el, 'getBoundingClientRect').mockImplementation(() => {
    let top = 28 - scroller.scrollTop
    for (const sibling of screen.getAllByTestId('workspace-tab-tree')) {
      if (sibling === el)
        break
      top += height(trees.indexOf(sibling))
    }
    return new DOMRect(0, top, 300, height(i) - 28)
  }))
  const scrollTo = (top: number) => {
    scroller.scrollTop = top
    scroller.dispatchEvent(new Event('scroll'))
  }
  const mounted = (i: number) => within(trees[i]!).queryAllByTestId('tab-tree-leaf').length
  await triggerResizeObservers()
  expect(mounted(0)).toBeGreaterThan(0)
  expect(mounted(1)).toBe(0)
  // No measurement notification follows the keyed move. With three trees
  // the long tree keeps its index while the preceding height changes.
  reorder([...ids].reverse())
  for (const [i, id] of ids.entries())
    expect(tree(id)).toBe(trees[i])
  expect(mounted(count - 1)).toBeGreaterThan(0)
  expect(mounted(0)).toBe(0)
  for (const read of reads)
    read.mockClear()
  const second = count - 2
  scrollTo(height(count - 1) + 28 * 18)
  const leaf = (index: number) => trees[second]!.querySelector(`[data-tab-id="${ids[second]}-${index}"]`)
  expect(leaf(18)).toBeInTheDocument()
  // Index 0 stays pinned as the tree's first Tab boundary; index 1 unmounts once scrolled above the overscan window.
  expect(leaf(1)).toBeNull()
  scrollTo(height(count - 1) + 28 * 40)
  expect(leaf(40)).toBeInTheDocument()
  expect(leaf(18)).toBeNull()
  for (const read of reads)
    expect(read).not.toHaveBeenCalled()
})
