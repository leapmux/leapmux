import type { JSX } from 'solid-js'
import type { WorkspaceGroupKey } from './workspaceGroups'
import type { WorkspaceSectionContentProps } from './WorkspaceSectionContent'
import type { Tab } from '~/stores/tab.types'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { resetBrowserStorageForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { stubRect } from '~/test-support/clipStub'
import { createManualFrames } from '~/test-support/manualFrames'
import { pointerEvent } from '~/test-support/pointer'
import { withPreferences } from '~/test-support/preferencesProvider'
import { fakeTitleOf, titledWorkspace } from '~/test-support/workspaceTitles'
import { resetExpandedWorkspacesForTests, setWorkspacesExpanded } from './expandedWorkspaces'
import { resetWorkspaceListStateForTests, setSectionFilterQuery, toggleSectionFilter } from './workspaceListState'
import { isWorkspaceGroupCollapsed, setWorkspaceGroupCollapsed } from './workspaceRepositories'
import { WorkspaceSectionContent } from './WorkspaceSectionContent'
import { createWorkspaceTabOrder } from './workspaceTabOrder'

const drag = vi.hoisted(() => ({ ids: [] as readonly string[], active: undefined as undefined | (() => unknown), data: new Map<string, any>(), mounted: [] as string[] }))
vi.mock('@thisbeyond/solid-dnd', () => ({
  createDroppable: () => Object.assign((_el: HTMLElement) => {}, { isActiveDroppable: false, ref: undefined }),
  createDraggable: () => ({ ref: () => {}, dragActivators: {}, isActiveDraggable: false, transform: { x: 0, y: 0 } }),
  createSortable: (id: string, data: unknown) => {
    drag.data.set(id, data)
    drag.mounted.push(id)
    return { ref: () => {}, dragActivators: {}, isActiveDraggable: false, transform: { x: 0, y: 0 } }
  },
  maybeTransformStyle: () => ({}),
  useDragDropContext: () => [{ active: { get draggable() { return drag.active?.() ?? null } } }],
  SortableProvider: (props: { ids: readonly string[], children: JSX.Element }) => {
    Object.defineProperty(drag, 'ids', { get: () => props.ids, configurable: true })
    return <>{props.children}</>
  },
}))

const revealOnLoad = vi.hoisted(() => vi.fn())
vi.mock('./revealCurrentTabOnLoad', () => ({ revealCurrentTabOnLoad: revealOnLoad }))

function noop() {}
const APP: WorkspaceGroupKey = 'repository:github.com/acme/app'
const WEB: WorkspaceGroupKey = 'repository:github.com/acme/web'

function open(first: Record<string, WorkspaceGroupKey>, more: Partial<WorkspaceSectionContentProps> & { pinned?: string[], archive?: boolean } = {}) {
  const { pinned = [], archive = false, ...props } = more
  const [groups, setGroups] = createSignal(first)
  const [active, setActive] = createSignal<string | null>(null)
  const [focusRequest, setFocusRequest] = createSignal<{ workspaceId: string, tabKey: string | null, focus: boolean }>()
  const [enabled, setEnabled] = createSignal(true)
  const tabs: Tab[] = []
  render(withPreferences(() => (
    <WorkspaceSectionContent
      workspaces={Object.keys(groups()).map(id => titledWorkspace(id, id, { pinned: pinned.includes(id) }))}
      titleOf={fakeTitleOf}
      sectionId="section-1"
      sectionName="Workspaces"
      activeWorkspaceId={active()}
      onSelect={noop}
      onRename={noop}
      onArchive={noop}
      onUnarchive={noop}
      onDelete={noop}
      onSetPinned={noop}
      isArchived={() => archive}
      isWorkspaceLoading={() => false}
      getTabsForWorkspace={id => tabs.filter(tab => tab.workspaceId === id)}
      getTabMru={() => undefined}
      displayedTabKey={null}
      getWorkspaceTabOrder={id => createWorkspaceTabOrder({ workspaceId: id, get tabs() { return props.getTabsForWorkspace?.(id) ?? tabs.filter(tab => tab.workspaceId === id) }, repoGitStore: props.repoGitStore ?? createRepoGitStore() })}
      onTabClick={noop}
      tabItemOps={{ get sidebarFocusRequest() { return focusRequest() } }}
      isLocalWorkerFn={() => false}
      isWorkerStreamOnline={() => true}
      repoGitStore={createRepoGitStore()}
      repositories={archive
        ? undefined
        : {
            enabled,
            groupOf: id => groups()[id]!,
            nameOf: key => key.split('/').at(-1)!,
            searchableNames: () => [],
            hasResolvedFolders: () => true,
            reveal: noop,
          }}
      {...props}
    />
  )))
  return { groups, setGroups, setActive, setFocusRequest, setEnabled, tabs }
}

/** The headers and the workspaces from the top, a header as "[name count]". */
function list() {
  return [...document.querySelectorAll<HTMLElement>('[data-testid="workspace-repository-group"], [data-testid^="workspace-item-"]')].map(row => row.dataset.group
    ? `[${within(row).getByRole('button').textContent} ${within(row).getByTestId('workspace-repository-group-count').textContent}]`
    : row.dataset.testid!.replace('workspace-item-', ''))
}
const header = (key: WorkspaceGroupKey) => document.querySelector<HTMLElement>(`[data-group="${key}"]`)!
const toggle = (key: WorkspaceGroupKey) => within(header(key)).getByRole('button')
const listElement = () => screen.getByTestId('workspace-list')

beforeEach(async () => {
  drag.active = undefined
  drag.data.clear()
  drag.mounted.length = 0
  revealOnLoad.mockClear()
  resetExpandedWorkspacesForTests()
  await resetBrowserStorageForTests()
  setStorageAccountForTests('groups')
  resetWorkspaceListStateForTests()
  for (const key of [APP, WEB, 'several', 'none', 'unknown'] as const)
    setWorkspaceGroupCollapsed(key, false)
})

describe('the groups of the workspaces', () => {
  it('fits a repository group below its header and cancels the scroll on user input', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    onTestFinished(() => {
      vi.unstubAllGlobals()
    })
    const scroller = document.createElement('div')
    stubRect(scroller, { top: 0, bottom: 100 })
    Object.defineProperty(scroller, 'clientHeight', { value: 100 })
    document.body.append(scroller)
    onTestFinished(() => scroller.remove())
    scroller.style.scrollPaddingTop = '10px'
    open({ a: APP, b: APP }, { scroller: () => scroller })
    stubRect(header(APP), { top: 70, bottom: 98 })
    const reopen = () => {
      fireEvent.click(toggle(APP))
      fireEvent.keyDown(toggle(APP), { key: 'ArrowRight' })
      stubRect(screen.getByTestId('workspace-children-b'), { bottom: 200 })
    }
    reopen()
    fireEvent.wheel(scroller)
    frames.runFrames()
    expect(scroller.scrollTop).toBe(0)
    reopen()
    frames.runFrames()
    expect(scroller.scrollTop).toBe(60)
  })

  it('follow the pinned group and its divider without repeating pinned workspaces', () => {
    open({ pin: APP, w: WEB, a: APP, s: 'several', n: 'none', b: APP, u: 'unknown' }, { pinned: ['pin'] })
    expect(list()).toEqual(['pin', '[app 2]', 'a', 'b', '[web 1]', 'w', '[Several repositories 1]', 's', '[No repository 1]', 'n', '[Repository not known 1]', 'u'])
    const divider = screen.getByRole('separator')
    expect(divider.previousElementSibling).toBe(screen.getByTestId('workspace-pinned'))
    expect(divider.nextElementSibling).toBe(header(APP))
  })

  it('go away with the option, and mount no row again', () => {
    const { setEnabled } = open({ w: WEB, a: APP })
    const row = screen.getByTestId('workspace-item-a')
    drag.mounted.length = 0
    setEnabled(false)
    expect(list()).toEqual(['w', 'a'])
    setEnabled(true)
    expect(list()).toEqual(['[app 1]', 'a', '[web 1]', 'w'])
    expect(screen.getByTestId('workspace-item-a')).toBe(row)
    expect(drag.mounted).toEqual([])
  })

  it('are absent in the archive', () => {
    open({ a: APP }, { archive: true })
    expect(list()).toEqual(['a'])
  })

  it('close and open with a click and with the arrow keys', () => {
    open({ a: APP, w: WEB })
    fireEvent.click(toggle(APP))
    expect(list()).toEqual(['[app 1]', '[web 1]', 'w'])
    expect(toggle(APP)).toHaveAttribute('aria-expanded', 'false')
    expect(isWorkspaceGroupCollapsed(APP)).toBe(true)
    fireEvent.keyDown(toggle(APP), { key: 'ArrowRight' })
    expect(list()).toEqual(['[app 1]', 'a', '[web 1]', 'w'])
    fireEvent.keyDown(toggle(APP), { key: 'ArrowRight' })
    expect(toggle(APP)).toHaveAttribute('aria-expanded', 'true')
    fireEvent.keyDown(toggle(APP), { key: 'ArrowLeft' })
    expect(toggle(APP)).toHaveAttribute('aria-expanded', 'false')
  })

  it('take the focus from a closed workspace with ArrowLeft, and an open one closes first', () => {
    const { tabs } = open({ a: APP })
    tabs.push({ type: TabType.AGENT, id: 't', title: 't', workspaceId: 'a', workerId: 'w1', workingDir: '/x', tileId: 'tile', position: 'a' } as Tab)
    const label = screen.getByTestId('workspace-item-a').querySelector<HTMLElement>('[data-drag-row-body]')!
    label.focus()
    fireEvent.keyDown(label, { key: 'ArrowLeft' })
    expect(toggle(APP)).toHaveFocus()
  })

  it('show the current workspace in the header while they are closed', () => {
    const { setActive } = open({ a: APP, w: WEB })
    setActive('a')
    expect(header(APP)).not.toHaveAttribute('data-contains-current')
    fireEvent.click(toggle(APP))
    expect(header(APP)).toHaveAttribute('data-contains-current')
    fireEvent.click(toggle(WEB))
    expect(header(WEB)).not.toHaveAttribute('data-contains-current')
  })

  it('show the dot of their workspaces while they are closed', () => {
    const asks = { type: TabType.AGENT, id: 't', title: 't', workspaceId: 'a', workerId: 'w1', workingDir: '/x', hasNotification: true } as Tab
    open({ a: APP }, { getTabsForWorkspace: id => id === 'a' ? [asks] : [] })
    setWorkspacesExpanded(['a'], true)
    expect(within(header(APP)).queryByTestId('sidebar-tab-notification')).toBeNull()
    fireEvent.click(toggle(APP))
    expect(within(header(APP)).getByTestId('sidebar-tab-notification')).toBeInTheDocument()
  })

  it('are open while the filter has a text, and closed again after it', () => {
    open({ a: APP })
    setWorkspaceGroupCollapsed(APP, true)
    expect(list()).toEqual(['[app 1]'])
    toggleSectionFilter('section-1')
    expect(list(), 'an empty filter opens nothing').toEqual(['[app 1]'])
    setSectionFilterQuery('section-1', 'a')
    expect(list()).toEqual(['[app 1]', 'a'])
    fireEvent.click(toggle(APP))
    fireEvent.keyDown(toggle(APP), { key: 'ArrowLeft' })
    expect(list()).toEqual(['[app 1]', 'a'])
    toggleSectionFilter('section-1')
    expect(list()).toEqual(['[app 1]'])
  })

  it('open for Locate and for a jump to a tab', () => {
    const { setFocusRequest } = open({ a: APP, w: WEB })
    setWorkspaceGroupCollapsed(APP, true)
    setWorkspaceGroupCollapsed(WEB, true)
    setFocusRequest({ workspaceId: 'a', tabKey: null, focus: false })
    expect(list()).toEqual(['[app 1]', 'a', '[web 1]'])
  })
})

describe('a workspace that gets another repository', () => {
  it('moves at once, without a new row', () => {
    const { setGroups } = open({ a: APP, b: APP })
    const row = screen.getByTestId('workspace-item-a')
    setGroups({ a: 'several', b: APP })
    expect(list()).toEqual(['[app 1]', 'b', '[Several repositories 1]', 'a'])
    expect(screen.getByTestId('workspace-item-a')).toBe(row)
  })

  it('opens the new group for the current workspace only', () => {
    const { setGroups, setActive } = open({ a: APP, b: APP })
    setActive('a')
    setWorkspaceGroupCollapsed('several', true)
    setWorkspaceGroupCollapsed(WEB, true)
    setGroups({ a: 'several', b: WEB })
    expect(isWorkspaceGroupCollapsed('several')).toBe(false)
    expect(isWorkspaceGroupCollapsed(WEB)).toBe(true)
    // Another workspace becomes current. No group changed, so none opens.
    setActive('b')
    expect(isWorkspaceGroupCollapsed(WEB)).toBe(true)
  })

  it('keeps a closed group closed when the page only learns the repository', () => {
    const { setGroups, setActive } = open({ a: 'unknown' })
    setActive('a')
    setWorkspaceGroupCollapsed(APP, true)
    setGroups({ a: APP })
    expect(isWorkspaceGroupCollapsed(APP)).toBe(true)
  })

  it('stays while the pointer is over the list, and a new workspace does not wait', () => {
    const { setGroups } = open({ a: APP })
    fireEvent.pointerEnter(listElement())
    setGroups({ a: 'several', w: WEB })
    expect(list()).toEqual(['[app 1]', 'a', '[web 1]', 'w'])
    fireEvent.pointerLeave(listElement())
    expect(list()).toEqual(['[web 1]', 'w', '[Several repositories 1]', 'a'])
  })

  it('stays while a rename or a drag is open', () => {
    const { setGroups } = open({ a: APP, b: APP })
    fireEvent.dblClick(screen.getByTestId('workspace-item-b'))
    setGroups({ a: 'several', b: APP })
    expect(list()).toEqual(['[app 2]', 'a', 'b'])
    fireEvent.keyDown(screen.getByRole('textbox'), { key: 'Escape' })
    expect(list()).toEqual(['[app 1]', 'b', '[Several repositories 1]', 'a'])
  })

  it('stays while a menu of the list is open', () => {
    const { setGroups } = open({ a: APP })
    const menu = listElement().appendChild(document.createElement('div'))
    menu.setAttribute('popover', 'auto')
    menu.showPopover()
    menu.dispatchEvent(new Event('toggle'))
    setGroups({ a: 'several' })
    expect(list()).toEqual(['[app 1]', 'a'])
    menu.hidePopover()
    menu.dispatchEvent(new Event('toggle'))
    expect(list()).toEqual(['[Several repositories 1]', 'a'])
    // A menu can go away with its row, without an event of its own.
    menu.showPopover()
    menu.dispatchEvent(new Event('toggle'))
    menu.remove()
    setGroups({ a: APP })
    expect(list()).toEqual(['[Several repositories 1]', 'a'])
    fireEvent.pointerEnter(listElement())
    fireEvent.pointerLeave(listElement())
    expect(list()).toEqual(['[app 1]', 'a'])
  })
})

describe('the first scroll of the list', () => {
  const options = () => revealOnLoad.mock.calls[0]![0] as { currentRow: () => HTMLElement | undefined, loaded: () => boolean }

  it('goes to the header of a closed group, and otherwise to the row', () => {
    const { setActive } = open({ a: APP, w: WEB })
    setActive('a')
    expect(options().currentRow()).toBe(screen.getByTestId('workspace-item-a'))
    setWorkspaceGroupCollapsed(APP, true)
    expect(options().currentRow()).toBe(header(APP))
  })

  it('waits for the entries of Needs Attention, which push the list down', () => {
    const [settled, setSettled] = createSignal(false)
    const { setActive } = open({ a: APP }, { attentionSettled: settled })
    setActive('a')
    expect(options().loaded()).toBe(false)
    setSettled(true)
    expect(options().loaded()).toBe(true)
  })
})

describe('the drag of a workspace in a group', () => {
  it('moves only between the rows of its group', () => {
    const [active, setActive] = createSignal<{ id: string, data: unknown } | null>(null)
    drag.active = active
    const { setGroups } = open({ a: APP, w: WEB, b: APP, pin: APP }, { pinned: ['pin'] })
    const press = (key: string) => {
      screen.getByTestId(`workspace-item-${key}`).dispatchEvent(pointerEvent('pointerdown'))
      const id = `ws-${key}`
      setActive({ id, data: drag.data.get(id) })
    }
    expect(drag.ids).toEqual(['ws-a', 'ws-w', 'ws-b', 'ws-pin'])
    press('b')
    expect(drag.ids).toEqual(['ws-a', 'ws-b'])
    expect(drag.data.get('ws-b').groupRows()).toEqual(['a', 'b'])
    expect(drag.data.get('ws-pin').groupRows()).toBeUndefined()
    setGroups({ a: APP, w: WEB, b: WEB, pin: APP })
    expect(drag.data.get('ws-b').groupRows()).toEqual(['a', 'b'])
    expect(drag.ids).toEqual([])
    press('pin')
    expect(drag.ids).toEqual(['ws-pin'])
  })
})
