import type { JSX } from 'solid-js'
import type { PendingReason } from './workspaceTabTree.model'
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { CheckoutPinsStore } from '~/stores/checkoutPins.store'
import type { Tab } from '~/stores/tab.types'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal, onCleanup, Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { AgentActivityState, AgentProvider, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { TerminalProgress_State, TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { GitMode } from '~/hooks/useGitModeState'
import { onStorageAccountChange, setStorageAccountForTests } from '~/lib/browserStorage'
import { measureRowWindows } from '~/lib/rowWindow'
import { CheckoutPinsContext, createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { tabKey } from '~/stores/tab.helpers'
import { TERMINAL_DISCONNECTED } from '~/stores/tab.types'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { createWorkerOnlineStore } from '~/stores/workerOnline.store'
import { deferred, settle } from '~/test-support/async'
import { stubBranchRefActions, stubWorkspaceStartActions } from '~/test-support/branchMenu'
import { hoverForTooltip, stubRect, unhoverTooltip } from '~/test-support/clipStub'
import { createManualFrames } from '~/test-support/manualFrames'
import { withPreferences } from '~/test-support/preferencesProvider'
import { TestWorkspaceTabTree } from '~/test-support/TestWorkspaceTabTree'
import { reasonOf } from '~/test-support/tooltipReason'
import * as iconButtonStyles from '../common/IconButton.css'
import { label as workingTreeLabel } from '../common/WorkingTree.css'
import * as terminalStatusStyles from '../shell/terminalStatus.css'
import { labelWithStats } from '../tree/sharedTree.css'
import {
  actionSlot,
  actionSlotResting,
  rowWithRestingAction,
  rowWithRestingClusterAction,
  sidebarActions,
} from '../tree/sidebarActions.css'
import { formatGitOriginUrl } from './branchKeys'
import { LEVEL_VAR } from './workspaceIndent'
import { buildTree } from './workspaceTabTree.model'

const repoGitStore = createRepoGitStore()

/**
 * The arguments of a spy's Nth call, as a value: every read site is
 * preceded by an assertion that the call happened, and this guard turns
 * that statement into arguments the assertions can take. Takes the
 * `mock.calls` array itself, so the arguments keep the spy's own types.
 */
function callAt<T>(calls: readonly T[], index = 0): T {
  const call = calls[index]
  if (call === undefined)
    throw new Error(`expected the spy's call at ${index} to exist`)
  return call
}

beforeEach(() => {
  repoGitStore.clearAll()
})

/**
 * Every tree here renders inside a Preferences provider.
 *
 * The branch row's menu carries a `Repository` section, and that section reads
 * the remembered external application from the preference -- so a bare render
 * throws the moment a test opens one.
 */
function renderTree(ui: () => JSX.Element) {
  return render(withPreferences(ui))
}

function seedRepo(
  workerId: string,
  toplevel: string,
  git: {
    branch?: string
    originUrl?: string
    isWorktree?: boolean
    diffAdded?: number
    diffDeleted?: number
    diffUntracked?: number
  } = {},
) {
  repoGitStore.upsert(repoKey(workerId, toplevel), {
    workerId,
    toplevel,
    branch: git.branch ?? '',
    originUrl: git.originUrl ?? '',
    repositoryKey: formatGitOriginUrl(git.originUrl ?? '').toLowerCase(),
    isWorktree: git.isWorktree ?? false,
    diffAdded: git.diffAdded ?? 0,
    diffDeleted: git.diffDeleted ?? 0,
    diffUntracked: git.diffUntracked ?? 0,
  })
}

// Captures the `data` object each row hands solid-dnd, so a test can read it
// back the way `TabDragContext`'s overlay renderer does.
const { draggableData } = vi.hoisted(() => ({ draggableData: [] as { title: string }[] }))

vi.mock('@thisbeyond/solid-dnd', () => ({
  useDragDropContext: () => null,
  createDraggable: (_id: string, data: { title: string }) => {
    draggableData.push(data)
    // The leaf registers its node through `.ref` and applies the transform
    // via style — the callable form is intentionally unused now.
    return {
      ref: () => {},
      isActiveDraggable: false,
      get dragActivators() {
        return {}
      },
      get transform() {
        return { x: 0, y: 0 }
      },
    }
  },
  // A no-op transform, which is what the leaf's `{ x: 0, y: 0 }` produces; the
  // real helper never answers undefined.
  maybeTransformStyle: () => ({}),
}))

// Stubbed rather than rendered: the real brand-mark SVGs say nothing a test can
// read without pinning path data. The stub still reports which provider it was
// asked for, so the icon's REACTIVITY is assertable -- an agent tab that reached
// the sidebar before its provider did must pick the icon up, not keep the
// generic bot fallback. `createRenderEffect` (not a JSX child) because a
// `vi.mock` factory is hoisted above this module's Solid template constants.
vi.mock('~/components/common/AgentProviderIcon', async () => {
  const { createRenderEffect } = await import('solid-js')
  return {
    AgentProviderIcon: (props: { provider?: number }) => {
      const el = document.createElement('span')
      el.setAttribute('data-testid', 'agent-provider-icon')
      createRenderEffect(() => el.setAttribute('data-provider', String(props.provider ?? '')))
      return el
    },
  }
})

function makeTab(type: TabType, id: string, title?: string): Tab {
  // The wide `TabType` parameter is narrowed to the union's literal
  // members via the explicit return-type cast; callers pass one of the
  // three discriminants so the runtime value is always a valid variant.
  return {
    type,
    id,
    title: title ?? id,
    workspaceId: 'ws-1',
    tileId: 'tile-1',
    position: '0|',
  } as Tab
}

describe('WorkspaceTabTree interactions', () => {
  it('preserves the rename input and selection across the windowing threshold', async () => {
    const [large, setLarge] = createSignal(false)
    const scroller = document.createElement('div')
    Object.defineProperty(scroller, 'clientHeight', { value: 200 })
    const tabs = [makeTab(TabType.AGENT, 'editing', 'Original title')]
    renderTree(() => (
      <TestWorkspaceTabTree
        tabs={tabs}
        workspaceId="threshold"
        repoGitStore={repoGitStore}
        scroller={() => scroller}
        largeSection={large()}
        activeTabKey={null}
        onTabClick={() => {}}
        tabItemOps={{ onRename: vi.fn() }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
      />
    ))
    await fireEvent.dblClick(screen.getByTestId('tab-tree-leaf'))
    const input = screen.getByDisplayValue<HTMLInputElement>('Original title')
    input.focus()
    input.setSelectionRange(2, 5)
    for (const enabled of [true, false]) {
      setLarge(enabled)
      expect(screen.getByDisplayValue('Original title')).toBe(input)
      expect(input).toHaveFocus()
      expect([input.selectionStart, input.selectionEnd]).toEqual([2, 5])
    }
  })

  it('keeps keyboard neighbors when a focused row scrolls out of the window', () => {
    const tabs = Array.from({ length: 120 }, (_, i) => makeTab(TabType.AGENT, String(i)))
    let scroller!: HTMLDivElement
    renderTree(() => (
      <div ref={(el) => {
        Object.defineProperty(el, 'clientHeight', { value: 200 })
        scroller = el
      }}
      >
        <TestWorkspaceTabTree
          repoGitStore={repoGitStore}
          tabs={tabs}
          scroller={() => scroller}
          activeTabKey={null}
          onTabClick={() => {}}
          isLocalWorkerFn={() => false}
          isWorkerStreamOnline={() => true}
          workspaceId="keyboard"
        />
      </div>
    ))
    const scroll = (offset: number) => {
      scroller.scrollTop = offset
      scroller.dispatchEvent(new Event('scroll'))
    }
    scroll(1400)
    const leaves = screen.getAllByTestId('tab-tree-leaf')
    const focused = leaves[9]!
    const previous = leaves[8]!
    focused.focus()
    expect(focused).toHaveFocus()
    scroll(3100)
    expect(focused).toHaveFocus()
    expect(previous).toBeInTheDocument()
    expect(leaves[10]).toBeInTheDocument()
    previous.focus()
    expect(previous).toHaveFocus()
    scroll(1400)
    expect(previous).toHaveFocus()
    expect(screen.getAllByTestId('tab-tree-leaf').length).toBeLessThan(40)
  })

  it('limits mounted rows across many folders and keeps the current and requested tabs reachable', () => {
    const tabs = Array.from({ length: 1000 }, (_, i) => ({
      ...makeTab(TabType.AGENT, String(i)),
      workingDir: `/repo/${Math.floor(i / 2)}`,
      workerId: 'w1',
    }))
    const [scroller, setScroller] = createSignal<HTMLDivElement>()
    const [target, setTarget] = createSignal<string>()
    renderTree(() => (
      <div ref={setScroller}>
        <TestWorkspaceTabTree
          repoGitStore={repoGitStore}
          tabs={tabs}
          scroller={scroller}
          activeTabKey={tabKey(tabs[600]!)}
          onTabClick={() => {}}
          tabItemOps={{
            get sidebarFocusRequest() {
              const key = target()
              return key ? { workspaceId: 'ws-1', tabKey: key, focus: true } : undefined
            },
          }}
          isLocalWorkerFn={() => false}
          isWorkerStreamOnline={() => true}
          workspaceId="ws-1"
        />
      </div>
    ))
    const tree = screen.getByTestId('workspace-tab-tree')
    expect(tree.querySelectorAll('[data-tab-key], [data-place]').length).toBeLessThan(60)
    expect(tree.querySelector('[aria-current="true"]')).toHaveAttribute('data-tab-id', '600')
    setTarget(tabKey(tabs[999]!))
    expect(tree.querySelector('[data-tab-id="999"]')).toBeInTheDocument()
  })

  it('renders only the rows at the new position when a workspace moves without resizing', () => {
    const initialDraggables = draggableData.length
    const tabs = Array.from({ length: 100 }, (_, i) => makeTab(TabType.AGENT, String(i)))
    const scroller = document.createElement('div')
    Object.defineProperty(scroller, 'clientHeight', { value: 200 })
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={tabs}
        scroller={() => scroller}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-moved"
      />
    ))
    const tree = screen.getByTestId('workspace-tab-tree')
    let top = 0
    tree.getBoundingClientRect = () => new DOMRect(0, top, 320, 2828)
    const mounted = screen.queryAllByTestId('tab-tree-leaf').length
    expect(mounted).toBeGreaterThan(0)
    expect(draggableData.length - initialDraggables).toBe(mounted)
    top = 3000
    measureRowWindows(scroller)
    expect(screen.queryAllByTestId('tab-tree-leaf')).toHaveLength(0)
    top = 0
    measureRowWindows(scroller)
    expect(screen.queryAllByTestId('tab-tree-leaf').length).toBeGreaterThan(0)
  })

  it('locates the new row when a tab changes places during expansion', async () => {
    const tab = makeTab(TabType.AGENT, 'moving', 'Moving')
    const [tabs, setTabs] = createSignal([tab])
    const handled = vi.fn()
    const request = {
      workspaceId: 'ws-1',
      tabKey: tabKey(tab),
      focus: true,
    }
    const [locate, setLocate] = createSignal<typeof request>()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={tabs()}
        activeTabKey={null}
        onTabClick={() => {}}
        tabItemOps={{
          get sidebarFocusRequest() { return locate() },
          onSidebarRevealHandled: handled,
        }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))
    const transition = deferred<Animation>()
    const tree = screen.getByTestId('workspace-tab-tree')
    tree.getAnimations = () => [
      { transitionProperty: 'grid-template-rows', finished: transition.promise } as CSSTransition,
    ]
    const original = screen.getByTestId('tab-tree-leaf')
    setLocate(request)
    expect(handled).not.toHaveBeenCalled()
    setTabs([
      { ...tab, workerId: 'w1', workingDir: '/repo' } as Tab,
    ])
    const replacement = screen.getByTestId('tab-tree-leaf')
    expect(replacement).not.toBe(original)
    replacement.getClientRects = () => [
      new DOMRect(),
    ] as unknown as DOMRectList
    transition.resolve({} as Animation)
    await settle()
    expect(replacement).toHaveFocus()
    expect(replacement).toHaveAttribute('data-located', 'true')
    expect(handled).toHaveBeenCalledTimes(1)
  })

  it('uses a 24px close button with a 14px icon', () => {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.AGENT, 'a1', 'Agent 1'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        tabItemOps={{
          onClose: () => {},
        }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    const button = screen.getByTestId('workspace-tab-close')
    expect(button.classList).toContain(iconButtonStyles.sizeMd)
    expect(button.classList).not.toContain(iconButtonStyles.sizeSm)

    const icon = button.querySelector('svg')
    expect(icon).toHaveAttribute('width', '14')
    expect(icon).toHaveAttribute('height', '14')
  })

  it('clicking the close button closes without selecting the tab', async () => {
    const onTabClick = vi.fn()
    const onTabClose = vi.fn()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.AGENT, 'a1', 'Agent 1'),
        ]}
        activeTabKey={null}
        onTabClick={onTabClick}
        tabItemOps={{ onClose: onTabClose }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    await fireEvent.click(screen.getByTestId('workspace-tab-close'))

    expect(onTabClose).toHaveBeenCalledTimes(1)
    expect(callAt(onTabClose.mock.calls)[0]).toMatchObject({ type: TabType.AGENT, id: 'a1', workspaceId: 'ws-1' })
    expect(onTabClick).not.toHaveBeenCalled()
  })

  it('opens the tab menu beside Close without selecting or closing the tab', async () => {
    const onTabClick = vi.fn()
    const onClose = vi.fn()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.TERMINAL, 't1'),
        ]}
        activeTabKey={null}
        onTabClick={onTabClick}
        tabItemOps={{ onClose }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    const close = screen.getByTestId('workspace-tab-close')
    const trigger = screen.getByTestId('workspace-tab-menu-trigger')
    expect(trigger.closest(`.${sidebarActions}`)).toBe(close.closest(`.${sidebarActions}`))
    expect(trigger.closest(`.${actionSlot}`)).not.toBeNull()
    await fireEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(onClose).not.toHaveBeenCalled()
    await fireEvent.click(screen.getByTestId('tab-menu-close'))
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(callAt(onClose.mock.calls)[0]).toMatchObject({ id: 't1' })
    expect(onTabClick).not.toHaveBeenCalled()
  })

  it('middle-clicking a tab row closes the tab', async () => {
    const onTabClose = vi.fn()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.TERMINAL, 't1', 'Terminal 1'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        tabItemOps={{ onClose: onTabClose }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    const leaf = screen.getByTestId('tab-tree-leaf')
    leaf.dispatchEvent(new MouseEvent('auxclick', { bubbles: true, cancelable: true, button: 1 }))

    expect(onTabClose).toHaveBeenCalledTimes(1)
    expect(callAt(onTabClose.mock.calls)[0]).toMatchObject({ type: TabType.TERMINAL, id: 't1', workspaceId: 'ws-1' })
  })

  it('hides close controls for every tab type in archived mode', () => {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.AGENT, 'a1', 'Agent 1'),
          makeTab(TabType.TERMINAL, 't1', 'Terminal 1'),
          makeTab(TabType.FILE, 'f1', 'readme.md'),
          makeTab(TabType.IMAGE, 'i1', 'image.png'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        archived
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    expect(screen.queryByTestId('workspace-tab-close')).not.toBeInTheDocument()
  })

  it('shows a leading closing spinner, marks the row closing, and disables close while a close is in flight', () => {
    const [closingKeys, setClosingKeys] = createSignal<Set<string>>(new Set([`${TabType.AGENT}:a1`]))
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          {
            ...makeTab(TabType.AGENT, 'a1', 'Agent 1'),
            agentStatus: AgentStatus.ACTIVE,
          } as Tab,
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        tabItemOps={{
          onClose: () => {},
          get closingKeys() { return closingKeys() },
        }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    const leaf = screen.getByTestId('tab-tree-leaf')
    const closeBtn = screen.getByTestId('workspace-tab-close')
    expect(leaf).toHaveAttribute('data-closing', 'true')
    expect(within(leaf).getByTestId('tab-closing-spinner')).toBeInTheDocument()
    expect(leaf.querySelector('[data-working]')).toBeNull()
    expect(closeBtn).toBeDisabled()
    expect(closeBtn.querySelector('.lucide-loader-circle')).toBeNull()

    setClosingKeys(new Set<string>())
    expect(leaf).not.toHaveAttribute('data-closing')
    expect(within(leaf).queryByTestId('tab-closing-spinner')).toBeNull()
    expect(closeBtn).not.toBeDisabled()
  })

  it('renames non-file tabs when tabItemOps.onRename is provided', async () => {
    const onRename = vi.fn()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.AGENT, 'a1', 'Agent 1'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        tabItemOps={{ onRename }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    await fireEvent.dblClick(screen.getByTestId('tab-tree-leaf'))
    await fireEvent.keyDown(screen.getByDisplayValue('Agent 1'), { key: 'Escape' })
    expect(onRename).not.toHaveBeenCalled()
    await fireEvent.dblClick(screen.getByTestId('tab-tree-leaf'))
    const input = screen.getByDisplayValue('Agent 1')
    await fireEvent.input(input, {
      target: { value: 'Renamed Agent' },
    })
    await fireEvent.keyDown(input, { key: 'Enter' })

    expect(onRename).toHaveBeenCalledTimes(1)
    expect(onRename).toHaveBeenCalledWith(expect.objectContaining({ type: TabType.AGENT, id: 'a1', workspaceId: 'ws-1' }), 'Renamed Agent')
  })

  it('does not enter rename mode without tabItemOps.onRename', async () => {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.AGENT, 'a1', 'Agent 1'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    await fireEvent.dblClick(screen.getByTestId('tab-tree-leaf'))

    expect(screen.queryByDisplayValue('Agent 1')).not.toBeInTheDocument()
  })

  it('keeps file tabs non-renamable even when onRename is provided', async () => {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.FILE, 'f1', 'readme.md'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        tabItemOps={{
          onRename: vi.fn(),
        }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    await fireEvent.dblClick(screen.getByTestId('tab-tree-leaf'))

    expect(screen.queryByDisplayValue('readme.md')).not.toBeInTheDocument()
  })

  it('registers editing state with tabItemOps.registerEditing, survives bare blur, and commits on outside pointerdown', () => {
    const onRename = vi.fn()
    let registeredReader: (() => boolean) | undefined
    const deregister = vi.fn(() => {
      registeredReader = undefined
    })
    const view = renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[makeTab(TabType.AGENT, 'a1', 'Agent 1')]}
        activeTabKey={null}
        onTabClick={() => {}}
        tabItemOps={{
          onRename,
          registerEditing: (fn) => {
            registeredReader = fn
            return deregister
          },
        }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    expect(registeredReader?.()).toBe(false)
    fireEvent.dblClick(screen.getByTestId('tab-tree-leaf'))
    expect(registeredReader?.()).toBe(true)

    const input = screen.getByDisplayValue('Agent 1') as HTMLInputElement
    fireEvent.input(input, { target: { value: 'Kept Across Blur' } })
    // Programmatic blur from a tab switch must not commit or close the rename.
    fireEvent.blur(input)
    expect(screen.getByDisplayValue('Kept Across Blur')).toBeInTheDocument()
    expect(onRename).not.toHaveBeenCalled()
    expect(registeredReader?.()).toBe(true)

    // A user gesture outside the input commits and clears the editing state.
    fireEvent.pointerDown(document.body)
    expect(onRename).toHaveBeenCalledOnce()
    expect(onRename).toHaveBeenCalledWith(expect.objectContaining({ id: 'a1' }), 'Kept Across Blur')
    expect(registeredReader?.()).toBe(false)

    view.unmount()
    expect(deregister).toHaveBeenCalledOnce()
  })

  it('activates immediately on tap and cancels active rename when tabItemOps.mobileDrawerOpen flips to false', () => {
    const onTabClick = vi.fn()
    const onRename = vi.fn()
    let registeredReader: (() => boolean) | undefined
    const [drawerOpen, setDrawerOpen] = createSignal(true)
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[makeTab(TabType.AGENT, 'a1', 'Agent 1')]}
        activeTabKey={null}
        onTabClick={onTabClick}
        tabItemOps={{
          onRename,
          registerEditing: (fn) => {
            registeredReader = fn
            return () => {}
          },
          get mobileDrawerOpen() { return drawerOpen() },
        }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    const leaf = screen.getByTestId('tab-tree-leaf')
    fireEvent.click(leaf, { detail: 1 })
    expect(onTabClick).toHaveBeenCalledExactlyOnceWith(TabType.AGENT, 'a1')

    fireEvent.dblClick(leaf)
    const input = screen.getByDisplayValue('Agent 1') as HTMLInputElement
    fireEvent.input(input, { target: { value: 'Abandoned Drawer Rename' } })
    expect(registeredReader?.()).toBe(true)

    setDrawerOpen(false)
    expect(registeredReader?.()).toBe(false)
    expect(screen.queryByDisplayValue('Abandoned Drawer Rename')).toBeNull()
    expect(onRename).not.toHaveBeenCalled()
  })

  it('opens inline rename on a touch double-tap in desktop layout without synthesizing dblclick', () => {
    vi.useFakeTimers()
    try {
      const onTabClick = vi.fn()
      const onRename = vi.fn()
      renderTree(() => (
        <TestWorkspaceTabTree
          repoGitStore={repoGitStore}
          tabs={[makeTab(TabType.AGENT, 'a1', 'Agent 1')]}
          activeTabKey={null}
          onTabClick={onTabClick}
          tabItemOps={{ onRename }}
          isLocalWorkerFn={() => false}
          isWorkerStreamOnline={() => true}
          workspaceId="ws-1"
        />
      ))

      const leaf = screen.getByTestId('tab-tree-leaf')
      const tap = (pointerId: number) => {
        leaf.dispatchEvent(new PointerEvent('pointerdown', {
          bubbles: true,
          isPrimary: true,
          button: 0,
          pointerId,
          pointerType: 'touch',
          clientX: 40,
          clientY: 20,
        }))
        vi.advanceTimersByTime(30)
        leaf.dispatchEvent(new PointerEvent('pointerup', {
          bubbles: true,
          isPrimary: true,
          button: 0,
          pointerId,
          pointerType: 'touch',
          clientX: 40,
          clientY: 20,
        }))
        leaf.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1, clientX: 40, clientY: 20 }))
      }

      tap(1)
      expect(onTabClick).toHaveBeenCalledTimes(1)
      expect(screen.queryByDisplayValue('Agent 1')).not.toBeInTheDocument()

      vi.advanceTimersByTime(140)
      tap(2)
      expect(onTabClick).toHaveBeenCalledTimes(1)
      expect(screen.getByDisplayValue('Agent 1')).toBeInTheDocument()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('activates renamable and non-renamable tabs immediately on single touch tap in the mobile drawer', () => {
    const onTabClick = vi.fn()
    const onRename = vi.fn()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.AGENT, 'a1', 'Agent 1'),
          makeTab(TabType.FILE, 'f1', 'readme.md'),
        ]}
        activeTabKey={null}
        onTabClick={onTabClick}
        tabItemOps={{ onRename, mobileDrawerOpen: true }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    const leaves = screen.getAllByTestId('tab-tree-leaf')
    const agentLeaf = leaves.find(el => el.dataset.tabId === 'a1')!
    const fileLeaf = leaves.find(el => el.dataset.tabId === 'f1')!

    const touchTap = (el: HTMLElement, pointerId: number) => {
      el.dispatchEvent(new PointerEvent('pointerdown', {
        bubbles: true,
        isPrimary: true,
        button: 0,
        pointerId,
        pointerType: 'touch',
        clientX: 40,
        clientY: 20,
      }))
      el.dispatchEvent(new PointerEvent('pointerup', {
        bubbles: true,
        isPrimary: true,
        button: 0,
        pointerId,
        pointerType: 'touch',
        clientX: 40,
        clientY: 20,
      }))
      el.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1, clientX: 40, clientY: 20 }))
    }

    // Single tap on a non-renamable file tab activates synchronously.
    touchTap(fileLeaf, 1)
    expect(onTabClick).toHaveBeenCalledExactlyOnceWith(TabType.FILE, 'f1')

    // Single tap on a renamable agent tab also activates synchronously with zero timer.
    touchTap(agentLeaf, 2)
    expect(onTabClick).toHaveBeenCalledTimes(2)
    expect(onTabClick).toHaveBeenLastCalledWith(TabType.AGENT, 'a1')

    // Keyboard activation stays immediate in the mobile drawer.
    fireEvent.keyDown(agentLeaf, { key: 'Enter' })
    expect(onTabClick).toHaveBeenCalledTimes(3)
    expect(onTabClick).toHaveBeenLastCalledWith(TabType.AGENT, 'a1')
  })

  it('ignores a browser dblclick on a sidebar tab after closing a sibling tab slides it under the pointer', () => {
    const onRename = vi.fn()
    const onClose = vi.fn()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.AGENT, 'a1', 'Alpha'),
          makeTab(TabType.AGENT, 'a2', 'Beta'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        tabItemOps={{ onRename, onClose }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    const leaves = screen.getAllByTestId('tab-tree-leaf')
    const alpha = leaves.find(el => el.dataset.tabId === 'a1')!
    const beta = leaves.find(el => el.dataset.tabId === 'a2')!

    fireEvent.click(within(alpha).getByTestId('workspace-tab-close'))
    expect(onClose).toHaveBeenCalledOnce()
    fireEvent.click(beta)
    fireEvent.dblClick(beta)
    expect(screen.queryByDisplayValue('Beta')).not.toBeInTheDocument()
  })

  it('ignores a browser dblclick whose preceding click landed on a different sidebar tab', () => {
    const onRename = vi.fn()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.AGENT, 'a1', 'Alpha'),
          makeTab(TabType.AGENT, 'a2', 'Beta'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        tabItemOps={{ onRename }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    const leaves = screen.getAllByTestId('tab-tree-leaf')
    const alpha = leaves.find(el => el.dataset.tabId === 'a1')!
    const beta = leaves.find(el => el.dataset.tabId === 'a2')!

    fireEvent.click(alpha)
    fireEvent.click(beta)
    fireEvent.dblClick(beta)
    expect(screen.queryByDisplayValue('Beta')).not.toBeInTheDocument()

    fireEvent.click(beta)
    fireEvent.dblClick(beta)
    expect(screen.getByDisplayValue('Beta')).toBeInTheDocument()
  })

  // ----- BranchContextMenu integration -----------------------------------

  function gitTab(id: string): Tab {
    const toplevel = '/home/user/Workspaces/r'
    seedRepo('w1', toplevel, { branch: 'feature', originUrl: 'https://github.com/o/r.git' })
    return {
      type: TabType.AGENT,
      workspaceId: 'ws-1',
      id,
      title: id,
      tileId: 'tile-1',
      position: '0',
      workerId: 'w1',
      gitToplevel: toplevel,
    } as Tab
  }

  it.each([false, true])('reveals a reopened checkout and child tab with windowing %s', (windowed) => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    onTestFinished(() => {
      vi.unstubAllGlobals()
    })
    const root = gitTab('root')
    const child = { ...root, id: 'child', parentTabId: root.id }
    const scroller = document.createElement('div')
    stubRect(scroller, { top: 0, bottom: 100, height: 100 })
    Object.defineProperty(scroller, 'clientHeight', { value: 100 })
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[root, child]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId={root.workspaceId}
        scroller={() => scroller}
        largeSection={windowed}
      />
    ))
    const group = screen.getByTestId('tab-tree-branch-group')
    const parent = () => screen.getAllByTestId('tab-tree-leaf')[0]!
    const disclosure = () => within(parent()).getByRole('button', { name: /Child Tabs of/ })
    fireEvent.click(disclosure())
    fireEvent.click(group)
    stubRect(group, { top: 72, bottom: 100 })
    fireEvent.click(group)
    stubRect(parent(), { top: 100, bottom: 128 })
    frames.runFrames()
    expect(scroller.scrollTop).toBe(28)
    stubRect(parent(), { top: 72, bottom: 100 })
    fireEvent.keyDown(parent(), { key: 'ArrowRight' })
    stubRect(screen.getAllByTestId('tab-tree-leaf')[1]!, { top: 100, bottom: 128 })
    frames.runFrames()
    expect(scroller.scrollTop).toBe(56)
  })

  it('distinguishes the current child from its collapsed ancestors and a draft', async () => {
    const root = gitTab('root')
    const child = {
      ...root,
      id: 'child',
      title: 'Child',
      parentTabId: root.id,
    }
    const [current, setCurrent] = createSignal<string | null>(tabKey(child))
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[root, child]}
        activeTabKey={current()}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId={root.workspaceId}
      />
    ))

    const group = screen.getByTestId('tab-tree-branch-group')
    const parent = screen.getAllByTestId('tab-tree-leaf')[0]!
    const toggle = within(parent).getByRole('button', { name: /Child Tabs of/ })
    const currentChild = () => screen.getByRole('group', { name: 'Child' })
    expect(currentChild()).toHaveAttribute('aria-current', 'true')
    await fireEvent.click(toggle)
    expect(parent).toHaveAttribute('data-contains-current', 'true')
    expect(parent).toHaveAttribute('data-active', 'false')
    expect(toggle).toHaveAccessibleDescription('Contains the current tab')
    await fireEvent.click(group)
    expect(group).toHaveAttribute('data-contains-current', 'true')
    expect(parent).not.toHaveAttribute('data-contains-current')
    const groupToggle = within(group).getByRole('button', { name: 'Toggle Group' })
    expect(groupToggle).toHaveAccessibleDescription('Contains the current tab')

    await fireEvent.click(groupToggle)
    expect(groupToggle).not.toHaveAccessibleDescription()
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(parent).toHaveAttribute('data-contains-current', 'true')
    await fireEvent.click(toggle)
    expect(toggle).not.toHaveAccessibleDescription()
    const reopened = currentChild()
    expect(reopened).toHaveAttribute('aria-current', 'true')

    // A draft can take focus while the entire checkout is folded.
    await fireEvent.click(groupToggle)
    expect(reopened).toBeInTheDocument()
    expect(reopened).not.toHaveAttribute('aria-current')
    expect(group).toHaveAttribute('data-contains-current', 'true')
    setCurrent(null)
    expect(group).not.toHaveAttribute('data-contains-current')
    await fireEvent.click(groupToggle)
    expect(currentChild()).toHaveAttribute('data-active', 'false')
    expect(parent).toHaveAttribute('data-active', 'false')
  })

  it('opens the branch menu and fires onChangeBranch with the row identity', async () => {
    const branchActions = stubBranchRefActions()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTab('a1'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        branchActions={branchActions}
      />
    ))

    // Branch row's icon button is the only button inside the row.
    const branchRow = screen.getByTestId('tab-tree-branch-group')
    const trigger = branchRow.querySelector('[data-dropdown-trigger]') as HTMLButtonElement
    await fireEvent.click(trigger)

    await fireEvent.click(screen.getByText('Switch to Branch…'))
    expect(branchActions.onChangeBranch).toHaveBeenCalledTimes(1)
    expect(callAt(branchActions.onChangeBranch.mock.calls)[0]).toMatchObject({
      workspaceId: 'ws-1',
      workerId: 'w1',
      gitToplevel: '/home/user/Workspaces/r',
      branchName: 'feature',
    })
    expect(branchActions.onDeleteBranch).not.toHaveBeenCalled()
  })

  // The mode is the whole reason there are three items: each opens the same
  // dialog on its own radio.
  it('fires each change item with its own git mode', async () => {
    const branchActions = stubBranchRefActions()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTab('a1'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        branchActions={branchActions}
      />
    ))
    const branchRow = screen.getByTestId('tab-tree-branch-group')
    await fireEvent.click(branchRow.querySelector('[data-dropdown-trigger]') as HTMLButtonElement)

    for (const [label, mode] of [
      ['Switch to Branch…', GitMode.SwitchBranch],
      ['Create New Branch…', GitMode.CreateBranch],
      ['Create New Worktree…', GitMode.CreateWorktree],
    ] as const) {
      await fireEvent.click(screen.getByText(label))
      expect(branchActions.onChangeBranch).toHaveBeenLastCalledWith(
        expect.objectContaining({ branchName: 'feature' }),
        mode,
      )
    }
    expect(branchActions.onChangeBranch).toHaveBeenCalledTimes(3)
  })

  // The new-tab items act on the ROW's checkout, not on the focused tab's, so
  // the checkout location reaches startActions.
  it('fires the new-tab items with the row identity', async () => {
    const branchActions = stubBranchRefActions()
    const startActions = stubWorkspaceStartActions()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTab('a1'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        branchActions={branchActions}
        startActions={startActions}
      />
    ))
    const branchRow = screen.getByTestId('tab-tree-branch-group')
    await fireEvent.click(branchRow.querySelector('[data-dropdown-trigger]') as HTMLButtonElement)

    await fireEvent.click(screen.getByText('New Agent…'))
    await fireEvent.click(screen.getByText('New Terminal…'))

    for (const spy of [startActions.onNewAgentAt, startActions.onNewTerminalAt]) {
      expect(spy).toHaveBeenCalledTimes(1)
      expect(callAt(spy.mock.calls)[0]).toMatchObject({
        workspaceId: 'ws-1',
        workerId: 'w1',
        workingDir: '/home/user/Workspaces/r',
      })
    }
  })

  it('fires onDeleteBranch with the tabs in the branch group', async () => {
    const branchActions = stubBranchRefActions()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTab('a1'),
          gitTab('a2'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        branchActions={branchActions}
      />
    ))

    const branchRow = screen.getByTestId('tab-tree-branch-group')
    await fireEvent.click(branchRow.querySelector('[data-dropdown-trigger]') as HTMLButtonElement)
    await fireEvent.click(screen.getByText('Delete Branch…'))

    expect(branchActions.onDeleteBranch).toHaveBeenCalledTimes(1)
    const ref = callAt(branchActions.onDeleteBranch.mock.calls)[0]
    expect(ref).toMatchObject({
      workerId: 'w1',
      gitToplevel: '/home/user/Workspaces/r',
      branchName: 'feature',
    })
    expect(ref.tabs.map((t: Tab) => t.id).toSorted()).toEqual(['a1', 'a2'])
    expect(branchActions.onChangeBranch).not.toHaveBeenCalled()
  })

  it('disables both branch actions when the row\'s worker is known offline', async () => {
    const branchActions = stubBranchRefActions()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTab('a1'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        isWorkerKnownOnline={() => false}
        branchActions={branchActions}
      />
    ))

    const branchRow = screen.getByTestId('tab-tree-branch-group')
    await fireEvent.click(branchRow.querySelector('[data-dropdown-trigger]') as HTMLButtonElement)

    // Disabled, not hidden: the row keeps its menu so the absence of the
    // action is explained rather than looking like a missing feature.
    const change = screen.getByText('Switch to Branch…') as HTMLButtonElement
    const del = screen.getByText('Delete Branch…') as HTMLButtonElement
    expect(change.disabled).toBe(true)
    expect(del.disabled).toBe(true)
    expect(reasonOf(change)).toContain('offline')
    expect(reasonOf(del)).toContain('offline')

    // And a click cannot get through to the dialog.
    await fireEvent.click(change)
    await fireEvent.click(del)
    expect(branchActions.onChangeBranch).not.toHaveBeenCalled()
    expect(branchActions.onDeleteBranch).not.toHaveBeenCalled()
  })

  it('leaves both branch actions enabled when the row\'s worker is online', async () => {
    const branchActions = stubBranchRefActions()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTab('a1'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        isWorkerKnownOnline={workerId => workerId === 'w1'}
        branchActions={branchActions}
      />
    ))

    const branchRow = screen.getByTestId('tab-tree-branch-group')
    await fireEvent.click(branchRow.querySelector('[data-dropdown-trigger]') as HTMLButtonElement)

    const change = screen.getByText('Switch to Branch…') as HTMLButtonElement
    expect(change.disabled).toBe(false)
    expect(change.title).toBe('')
    await fireEvent.click(change)
    expect(branchActions.onChangeBranch).toHaveBeenCalledTimes(1)
  })

  /**
   * Fail OPEN, not closed. The accessor is optional, and the Worker list it
   * reads is empty on first paint, so "no answer" must not read as "offline" --
   * greying out a working action is worse than letting one fail with an error
   * the user can act on.
   */
  it('leaves the branch actions enabled when worker liveness is unknown', async () => {
    const branchActions = stubBranchRefActions()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTab('a1'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        branchActions={branchActions}
      />
    ))

    const branchRow = screen.getByTestId('tab-tree-branch-group')
    await fireEvent.click(branchRow.querySelector('[data-dropdown-trigger]') as HTMLButtonElement)
    await fireEvent.click(screen.getByText('Switch to Branch…'))
    expect(branchActions.onChangeBranch).toHaveBeenCalledTimes(1)
  })

  /**
   * The gate has to track, not just read once. Its whole premise is that the
   * menu renders from the last Worker list the client fetched, so when a
   * `workersChanged` user event makes that list read a Worker online again, the
   * already-open menu must become usable without a remount.
   */
  it('re-enables the branch actions when the worker comes back online', async () => {
    const [online, setOnline] = createSignal(false)
    const branchActions = stubBranchRefActions()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTab('a1'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        isWorkerKnownOnline={() => online()}
        branchActions={branchActions}
      />
    ))

    const branchRow = screen.getByTestId('tab-tree-branch-group')
    await fireEvent.click(branchRow.querySelector('[data-dropdown-trigger]') as HTMLButtonElement)
    expect((screen.getByText('Switch to Branch…') as HTMLButtonElement).disabled).toBe(true)

    setOnline(true)
    expect((screen.getByText('Switch to Branch…') as HTMLButtonElement).disabled).toBe(false)
    await fireEvent.click(screen.getByText('Switch to Branch…'))
    expect(branchActions.onChangeBranch).toHaveBeenCalledTimes(1)
  })

  /**
   * The restriction is per branch row, not per tree. One offline Worker must
   * not disable the actions on a row hosted by a different, reachable one -- a
   * real shape, since a workspace's tabs can be spread across machines.
   */
  it('restricts each branch row on its own worker', async () => {
    const offlineToplevel = '/home/user/Workspaces/other'
    seedRepo('w2', offlineToplevel, { branch: 'feature', originUrl: 'https://github.com/o/r.git' })
    const offlineTab = {
      ...gitTab('a2'),
      workerId: 'w2',
      gitToplevel: offlineToplevel,
    } as Tab
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTab('a1'),
          offlineTab,
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        isWorkerKnownOnline={workerId => workerId === 'w1'}
        branchActions={stubBranchRefActions()}
      />
    ))

    const rows = screen.getAllByTestId('tab-tree-branch-group')
    expect(rows).toHaveLength(2)

    // Identified by BRANCH LABEL, not by position, and asserted per row rather
    // than by counting. Counting "one disabled, one enabled" passes an INVERTED
    // condition too, which is the whole property this test claims to check. The
    // earlier `items.find(...) ?? items[0]` fallback made it worse: a DOM change
    // that broke containment silently sampled the first row twice, and the
    // counts still held.
    const disabledByBranch = new Map<string, boolean>()
    for (const row of rows) {
      await fireEvent.click(row.querySelector('[data-dropdown-trigger]') as HTMLButtonElement)
      const items = screen.getAllByText('Switch to Branch…') as HTMLButtonElement[]
      const own = items.find(i => row.contains(i))
      expect(own, 'each row must render its own menu item').toBeTruthy()
      disabledByBranch.set(row.textContent ?? '', own!.disabled)
    }

    const entries = [
      ...disabledByBranch.entries(),
    ]
    expect(entries).toHaveLength(2)
    // w1 is online, w2 is not, so the row whose worktree path contains "other"
    // (the w2 tab) is the one that must be disabled.
    const offlineRow = entries.find(([label]) => label.includes('other'))
    const onlineRow = entries.find(([label]) => !label.includes('other'))
    expect(offlineRow?.[1], 'the row on the OFFLINE worker must be disabled').toBe(true)
    expect(onlineRow?.[1], 'the row on the ONLINE worker must stay enabled').toBe(false)
  })

  // An archived workspace takes no branch change and no new tab, and every item
  // of this menu is one or the other -- so there is nothing left to dim and the
  // row carries no menu, exactly as the `(no branch)` row does.
  describe('on an archived workspace', () => {
    function renderArchived(archived: boolean) {
      const branchActions = stubBranchRefActions()
      renderTree(() => (
        <TestWorkspaceTabTree
          repoGitStore={repoGitStore}
          tabs={[
            gitTab('a1'),
          ]}
          activeTabKey={null}
          onTabClick={() => {}}
          isLocalWorkerFn={() => false}
          isWorkerStreamOnline={() => true}
          workspaceId="ws-1"
          archived={archived}
          branchActions={branchActions}
        />
      ))
      return {
        branchActions,
        branchRow: screen.getByTestId('tab-tree-branch-group'),
      }
    }

    it('renders no branch menu at all', () => {
      const { branchRow } = renderArchived(true)
      expect(branchRow.querySelector('[data-dropdown-trigger]')).toBeNull()
      // Not merely the trigger: no item of any section may be reachable.
      for (const label of [
        'Switch to Branch…',
        'Create New Branch…',
        'Create New Worktree…',
        'Delete Branch…',
        'New Agent…',
        'New Terminal…',
      ])
        expect(screen.queryByText(label)).toBeNull()
    })

    it('keeps the row itself, with its label', () => {
      // The row is still worth reading -- it groups the workspace's tabs and
      // carries the diff badge. Only its actions go.
      const { branchRow } = renderArchived(true)
      expect(branchRow).toBeInTheDocument()
      expect(branchRow.textContent).toContain('feature')
    })

    it('keeps the menu while the workspace is not archived', () => {
      const { branchRow } = renderArchived(false)
      expect(branchRow.querySelector('[data-dropdown-trigger]')).not.toBeNull()
      expect(screen.getByText('Switch to Branch…')).toBeInTheDocument()
    })
  })

  it('hides the branch menu when no menu callbacks are supplied', () => {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTab('a1'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))
    const branchRow = screen.getByTestId('tab-tree-branch-group')
    expect(branchRow.querySelector('[data-dropdown-trigger]')).toBeNull()
  })

  // A partially-wired caller has no test of its own any more, and cannot have
  // one: `branchActions` is a single bundle whose two branch-mutation members
  // are both required (tab-creation lives separately in `startActions`), so a
  // caller that wires only one branch mutation does not compile.

  it('passes the unified BranchRef shape (workspaceId + tabs + isWorktree) to both handlers', async () => {
    // Pin the BranchRef unification contract: both onChangeBranch and
    // onDeleteBranch receive the same full shape. AppShell forwards only
    // the fields each dialog state actually needs, so the ref must carry
    // `workspaceId` (Change's requirement), `tabs` (Delete's requirement),
    // AND `isWorktree` (ChangeBranchDialog reads this to seed its
    // path-info shape) regardless of which handler fired.
    const branchActions = stubBranchRefActions()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTab('a1'),
          gitTab('a2'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        branchActions={branchActions}
      />
    ))

    const branchRow = screen.getByTestId('tab-tree-branch-group')
    await fireEvent.click(branchRow.querySelector('[data-dropdown-trigger]') as HTMLButtonElement)
    await fireEvent.click(screen.getByText('Switch to Branch…'))
    const changeRef = callAt(branchActions.onChangeBranch.mock.calls)[0]
    expect(changeRef.workspaceId).toBe('ws-1')
    expect(changeRef.tabs.map((t: Tab) => t.id).toSorted()).toEqual(['a1', 'a2'])
    expect(changeRef.isWorktree).toBe(false)

    await fireEvent.click(branchRow.querySelector('[data-dropdown-trigger]') as HTMLButtonElement)
    await fireEvent.click(screen.getByText('Delete Branch…'))
    const deleteRef = callAt(branchActions.onDeleteBranch.mock.calls)[0]
    expect(deleteRef.workspaceId).toBe('ws-1')
    expect(deleteRef.tabs.map((t: Tab) => t.id).toSorted()).toEqual(['a1', 'a2'])
    expect(deleteRef.isWorktree).toBe(false)
  })

  // The reason this whole change exists: two rows that looked identical while
  // one of them deletes as a directory and the other does not.
  describe('telling a branch row from a worktree row', () => {
    // The Popover API stubs come from `vitest.setup.ts`, which dispatches the
    // `toggle` event and answers `:popover-open`. This block used to replace
    // them with bare `vi.fn()`s and never put them back, so EVERY test after
    // it ran against stubs that could not report a menu opening.
    beforeEach(() => {
      vi.useFakeTimers()
    })

    afterEach(() => {
      vi.useRealTimers()
    })

    const workerInfo = () => ({
      name: 'worker-a',
      os: 'linux',
      arch: 'arm64',
      homeDir: '/home/user',
      version: '0',
      commitHash: '',
      buildTime: '',
      updatedAt: 0,
    })

    function renderRow(opts: { isWorktree: boolean, toplevel: string, noWorkerInfo?: boolean }) {
      seedRepo('w1', opts.toplevel, {
        branch: 'feature',
        originUrl: 'https://github.com/o/r.git',
        isWorktree: opts.isWorktree,
        diffAdded: 38,
        diffDeleted: 12,
      })
      renderTree(() => (
        <TestWorkspaceTabTree
          repoGitStore={repoGitStore}
          tabs={[
            {
              type: TabType.AGENT,
              workspaceId: 'ws-1',
              id: 'a1',
              title: 'a1',
              tileId: 'tile-1',
              position: '0',
              workerId: 'w1',
              gitToplevel: opts.toplevel,
            } as Tab,
          ]}
          activeTabKey={null}
          onTabClick={() => {}}
          isLocalWorkerFn={() => false}
          isWorkerStreamOnline={() => true}
          workspaceId="ws-1"
          {...(opts.noWorkerInfo
            ? {}
            : { workerInfoFn: workerInfo })}
        />
      ))
      return screen.getByTestId('tab-tree-branch-group')
    }

    it('marks a worktree row with the worktree glyph', () => {
      const row = renderRow({ isWorktree: true, toplevel: '/home/user/Workspaces/r-worktrees/feature' })

      expect(within(row).getByTestId('worktree-icon')).toBeInTheDocument()
      expect(within(row).queryByTestId('branch-icon')).toBeNull()
    })

    it('marks a main-repo row with the branch glyph', () => {
      const row = renderRow({ isWorktree: false, toplevel: '/home/user/Workspaces/r' })

      expect(within(row).getByTestId('branch-icon')).toBeInTheDocument()
      expect(within(row).queryByTestId('worktree-icon')).toBeNull()
    })

    // The row is a plain div with no tabindex, so its tooltip opens under a
    // pointer alone. The glyph is the ONLY thing on the row that states the
    // kind, so it carries the word too -- otherwise a screen-reader user cannot
    // tell the row that deletes a directory from the row that does not.
    it('names a worktree for a screen reader, which the tooltip cannot reach', () => {
      const row = renderRow({ isWorktree: true, toplevel: '/home/user/Workspaces/r-worktrees/feature' })

      expect(within(row).getByRole('img', { name: 'Worktree' })).toBeInTheDocument()
    })

    it('names a branch for a screen reader too', () => {
      const row = renderRow({ isWorktree: false, toplevel: '/home/user/Workspaces/r' })

      expect(within(row).getByRole('img', { name: 'Branch' })).toBeInTheDocument()
    })

    // On EVERY hover, not only when the label clips: the kind and the directory
    // are nowhere else on the row, so a clipped-only tooltip would hide both
    // whenever the branch name happened to fit.
    it('states the kind, the directory and the diff stats on hover', () => {
      const row = renderRow({ isWorktree: true, toplevel: '/home/user/Workspaces/r-worktrees/feature' })

      const tooltip = hoverForTooltip(row.querySelector(`.${labelWithStats}`)!)
      expect(tooltip).not.toBeNull()
      // The ROW label, which states the kind AND that the value is a branch.
      // `toContain` would pass on the bare kind too, so this is exact.
      expect(tooltip!.querySelector(`.${workingTreeLabel}`)!.textContent).toBe('Worktree branch')
      expect(tooltip!.textContent).toContain('~/Workspaces/r-worktrees/feature')
      // The badge the old tooltip already carried must survive the rewrite.
      expect(tooltip!.textContent).toContain('+38')
      expect(tooltip!.textContent).toContain('-12')
    })

    it('names the main working tree a branch on hover', () => {
      const row = renderRow({ isWorktree: false, toplevel: '/home/user/Workspaces/r' })

      const tooltip = hoverForTooltip(row.querySelector(`.${labelWithStats}`)!)
      expect(tooltip!.querySelector(`.${workingTreeLabel}`)!.textContent).toBe('Branch')
      expect(tooltip!.textContent).toContain('~/Workspaces/r')
    })

    // The row label and the GLYPH's accessible name are two different strings
    // on the same row: the label says what the value is ("Worktree branch"),
    // the glyph names the kind alone ("Worktree"). A later edit that collapses
    // the two functions would make a screen reader announce "Worktree branch"
    // for an icon that stands for the kind.
    it('keeps the glyph name and the row label distinct', () => {
      const row = renderRow({ isWorktree: true, toplevel: '/home/user/Workspaces/r-worktrees/feature' })

      expect(within(row).getByRole('img', { name: 'Worktree' })).toBeInTheDocument()
      const tooltip = hoverForTooltip(row.querySelector(`.${labelWithStats}`)!)
      expect(tooltip!.querySelector(`.${workingTreeLabel}`)!.textContent).toBe('Worktree branch')
    })

    // A worker whose system info has not arrived reports no home dir. The row
    // must still name its directory, absolute rather than wrong.
    it('shows an absolute directory when no worker info is available', () => {
      const row = renderRow({
        isWorktree: true,
        toplevel: '/home/user/Workspaces/r-worktrees/feature',
        noWorkerInfo: true,
      })

      const tooltip = hoverForTooltip(row.querySelector(`.${labelWithStats}`)!)
      expect(tooltip!.textContent).toContain('/home/user/Workspaces/r-worktrees/feature')
      expect(tooltip!.textContent).not.toContain('~/')
    })

    /**
     * Two workers, one branch, the same path under each home directory.
     *
     * The visible label disambiguates with `(worker-a)`, but it ellipsizes, and
     * the tooltip states the branch NAME rather than that label -- so without a
     * Worker row both rows read `Worktree feature` / `Directory ~/w/r` and the
     * user cannot tell which machine's directory Delete removes.
     */
    it('names the worker when two of them hold the same branch at the same path', () => {
      const toplevel = '/home/user/w/r'
      const lookup = (id: string) => ({
        name: id === 'w1'
          ? 'build-box'
          : 'mac-mini',
        os: 'linux',
        arch: 'arm64',
        homeDir: '/home/user',
        version: '0',
        commitHash: '',
        buildTime: '',
        updatedAt: 0,
      })
      for (const id of ['w1', 'w2'])
        seedRepo(id, toplevel, { branch: 'feature', originUrl: 'https://github.com/o/r.git', isWorktree: true })
      renderTree(() => (
        <TestWorkspaceTabTree
          repoGitStore={repoGitStore}
          tabs={(['w1', 'w2'] as const).map(id => ({
            type: TabType.AGENT,
            workspaceId: 'ws-1',
            id: `a-${id}`,
            title: `a-${id}`,
            tileId: 'tile-1',
            position: '0',
            workerId: id,
            gitToplevel: toplevel,
          } as Tab))}
          activeTabKey={null}
          onTabClick={() => {}}
          isLocalWorkerFn={() => false}
          isWorkerStreamOnline={() => true}
          workspaceId="ws-1"
          workerInfoFn={lookup}
        />
      ))

      const rows = screen.getAllByTestId('tab-tree-branch-group')
      expect(rows).toHaveLength(2)
      const workers = rows.map((row) => {
        const tip = hoverForTooltip(row.querySelector(`.${labelWithStats}`)!)
        const name = tip!.querySelector('[data-testid="working-tree-worker"]')!.textContent
        unhoverTooltip(row.querySelector(`.${labelWithStats}`)!)
        expect(within(row).getByTestId('checkout-label').textContent).toBe('r · feature')
        return name
      })

      expect(workers.toSorted()).toEqual(['build-box', 'mac-mini'])
    })

    // ...and it stays out of the way when one worker owns everything on screen,
    // where it would be noise on every hover.
    it('states no worker when a single worker owns the branch', () => {
      const row = renderRow({ isWorktree: true, toplevel: '/home/user/Workspaces/r-worktrees/feature' })

      const tooltip = hoverForTooltip(row.querySelector(`.${labelWithStats}`)!)
      expect(tooltip!.querySelector('[data-testid="working-tree-worker"]')).toBeNull()
    })

    // ...and it must SHORTEN once that answer lands. The home dir arrives on
    // the worker's own system-info RPC, which resolves after the first paint,
    // so the tree's `workerInfoFn` projection has to depend on `homeDir`. It
    // tracked the worker NAME alone, which is enough for the collision label
    // (that needs two workers) and not enough for this row (every row reads
    // the home dir, and one worker is the common case).
    it('shortens the directory when the worker system info arrives later', () => {
      const toplevel = '/home/user/Workspaces/r-worktrees/feature'
      const [info, setInfo] = createSignal<ReturnType<typeof workerInfo> | null>(null)
      seedRepo('w1', toplevel, { branch: 'feature', originUrl: 'https://github.com/o/r.git', isWorktree: true })
      renderTree(() => (
        <TestWorkspaceTabTree
          repoGitStore={repoGitStore}
          tabs={[
            {
              type: TabType.AGENT,
              workspaceId: 'ws-1',
              id: 'a1',
              title: 'a1',
              tileId: 'tile-1',
              position: '0',
              workerId: 'w1',
              gitToplevel: toplevel,
            } as Tab,
          ]}
          activeTabKey={null}
          onTabClick={() => {}}
          isLocalWorkerFn={() => false}
          isWorkerStreamOnline={() => true}
          workspaceId="ws-1"
          workerInfoFn={() => info()}
        />
      ))

      const label = () => screen.getByTestId('tab-tree-branch-group').querySelector(`.${labelWithStats}`)!
      expect(hoverForTooltip(label())!.textContent).toContain(toplevel)

      unhoverTooltip(label())
      setInfo(workerInfo())

      expect(hoverForTooltip(label())!.textContent).toContain('~/Workspaces/r-worktrees/feature')
    })
  })

  it('propagates gitIsWorktree from the repo store onto the BranchRef', async () => {
    const toplevel = '/home/user/Workspaces/r'
    seedRepo('w1', toplevel, { branch: 'feature', originUrl: 'https://github.com/o/r.git', isWorktree: true })
    const wtTab: Tab = {
      type: TabType.AGENT,
      workspaceId: 'ws-1',
      id: 'wt-a1',
      title: 'wt-a1',
      tileId: 'tile-1',
      position: '0',
      workerId: 'w1',
      gitToplevel: toplevel,
    } as Tab
    const branchActions = stubBranchRefActions()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[wtTab]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        branchActions={branchActions}
      />
    ))
    const branchRow = screen.getByTestId('tab-tree-branch-group')
    await fireEvent.click(branchRow.querySelector('[data-dropdown-trigger]') as HTMLButtonElement)
    // The menu names what it destroys, so a worktree row offers "Delete
    // worktree..." -- see BranchContextMenu.isWorktree.
    await fireEvent.click(screen.getByText('Delete Worktree…'))
    expect(callAt(branchActions.onDeleteBranch.mock.calls)[0].isWorktree).toBe(true)
  })

  // ----- Per-row DropdownMenu mount invariants --------------------------

  /**
   * Distinct gitTab variant: each call produces a tab in a separate
   * branch group inside the same repo (same gitOriginUrl + workerId,
   * different gitBranch + gitToplevel). buildTree groups by
   * (branchName, workerId, gitToplevel), so two distinct branches yield
   * two branch rows under one repo header.
   */
  function gitTabOnBranch(id: string, branchName: string): Tab {
    const toplevel = `/home/user/Workspaces/r-${branchName}`
    seedRepo('w1', toplevel, { branch: branchName, originUrl: 'https://github.com/o/r.git' })
    return {
      type: TabType.AGENT,
      workspaceId: 'ws-1',
      id,
      title: id,
      tileId: 'tile-1',
      position: '0',
      workerId: 'w1',
      gitToplevel: toplevel,
    } as Tab
  }

  /**
   * The branch rows' own menus. Scoped to the branch-group element rather than
   * counted document-wide: every tab leaf now mounts its own `TabContextMenu`
   * popover too, so a document-wide count no longer answers "did the BRANCH row
   * get a menu". The leaf menus live in the sibling children wrapper, outside this
   * element.
   */
  function branchRowMenus(): NodeListOf<Element> {
    return document.querySelectorAll('[data-testid="tab-tree-branch-group"] menu[popover]')
  }

  /** Every tab leaf's own context menu. */
  function leafRowMenus(): NodeListOf<Element> {
    return document.querySelectorAll('[data-testid="tab-tree-leaf"] menu[popover]')
  }

  it('mounts one BranchContextMenu per branch row', () => {
    // Each branch row owns its own DropdownMenu, so N rows = N menu
    // instances. The trade-off vs. the prior hoisted-singleton design:
    // a handful of extra <menu popover> elements (one per row, empty
    // markup when closed) in exchange for no shared menuRow signal,
    // no controlled-overlay API on BranchContextMenu, and no custom
    // toggle dance per row.
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTabOnBranch('a1', 'feature-1'),
          gitTabOnBranch('a2', 'feature-2'),
          gitTabOnBranch('a3', 'feature-3'),
          gitTabOnBranch('a4', 'feature-4'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        branchActions={stubBranchRefActions()}
        startActions={stubWorkspaceStartActions()}
      />
    ))
    expect(screen.getAllByTestId('tab-tree-branch-group')).toHaveLength(4)
    expect(screen.getAllByText('Switch to Branch…')).toHaveLength(4)
    expect(screen.getAllByText('Delete Branch…')).toHaveLength(4)
    expect(branchRowMenus()).toHaveLength(4)
  })

  it('does not mount a row menu when neither callback is supplied', () => {
    // The per-row <Show when={!archived && ... ? branchActions : undefined}>
    // gate keeps the BranchContextMenu out of the DOM when no bundle is wired.
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTabOnBranch('a1', 'feature-1'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))
    expect(branchRowMenus()).toHaveLength(0)
    expect(screen.queryByText('Switch to Branch…')).toBeNull()
  })

  it('mounts the row menu on the synthetic "(no branch)" group with branch mutations disabled', async () => {
    // Unborn / detached HEAD has branchName=null. Branch mutations stay
    // disabled while New Agent / terminal and Repository actions stay active.
    const toplevel = '/home/user/Workspaces/r'
    seedRepo('w1', toplevel, { branch: '' })
    const detachedTab: Tab = {
      $typeName: 'leapmux.v1.Tab',
      type: TabType.TERMINAL,
      id: 't-detached',
      title: 'detached',
      workspaceId: 'ws-1',
      tileId: 'tile-1',
      position: '0',
      workerId: 'w1',
      gitToplevel: toplevel,
    } as Tab
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[detachedTab]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        branchActions={stubBranchRefActions()}
        startActions={stubWorkspaceStartActions()}
      />
    ))
    const row = screen.getByTestId('tab-tree-branch-group')
    expect(branchRowMenus()).toHaveLength(1)
    await fireEvent.click(row.querySelector('[data-dropdown-trigger]') as HTMLButtonElement)
    expect(screen.getByText('Switch to Branch…').closest('button')).toBeDisabled()
    expect(screen.getByText('Delete Branch…').closest('button')).toBeDisabled()
    expect(screen.getByText('New Agent…').closest('button')).not.toBeDisabled()
  })

  it('does not mount any row menu in archived mode', () => {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTabOnBranch('a1', 'feature-1'),
          gitTabOnBranch('a2', 'feature-2'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        archived
        branchActions={stubBranchRefActions()}
      />
    ))
    expect(branchRowMenus()).toHaveLength(0)
    // Nor a leaf menu: a read-only tree can neither rename nor close a tab, and
    // `TabContextMenu` renders nothing rather than an empty popover.
    expect(leafRowMenus()).toHaveLength(0)
    expect(screen.queryByTestId('workspace-tab-menu-trigger')).toBeNull()
  })

  it('offers no Rename on a FILE leaf, whose title IS its path', () => {
    // The same guard `startEditing` applies, surfaced so the menu hides an item
    // that would do nothing rather than showing a dead one.
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.FILE, 'f1', 'readme.md'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        tabItemOps={{
          onClose: vi.fn(),
          onRename: vi.fn(),
        }}
      />
    ))

    expect(screen.queryByTestId('tab-menu-rename')).not.toBeInTheDocument()
    // Close still stands: a file tab closes like any other.
    expect(screen.getByTestId('tab-menu-close')).toBeInTheDocument()
  })

  it('offers no Rename when the tree has no rename handler', () => {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.AGENT, 'a1', 'Agent'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        tabItemOps={{
          onClose: vi.fn(),
        }}
      />
    ))

    expect(screen.queryByTestId('tab-menu-rename')).not.toBeInTheDocument()
    expect(screen.getByTestId('tab-menu-close')).toBeInTheDocument()
  })

  it('mounts a context menu on each tab leaf', () => {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTabOnBranch('a1', 'feature-1'),
          gitTabOnBranch('a2', 'feature-1'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        tabItemOps={{
          onClose: vi.fn(),
          onRename: vi.fn(),
        }}
      />
    ))
    expect(screen.getAllByTestId('tab-tree-leaf')).toHaveLength(2)
    expect(leafRowMenus()).toHaveLength(2)
    expect(screen.getAllByTestId('tab-menu-rename')).toHaveLength(2)
    expect(screen.getAllByTestId('tab-menu-close')).toHaveLength(2)
  })

  it('dispatches with each row’s own identity (closure capture, not shared state)', async () => {
    // Per-row menus close over their row's branch data via the <For>
    // loop's closure. Picking the same action from different rows must
    // dispatch with that row's gitToplevel — no shared menuRow signal
    // to misroute across rows.
    const branchActions = stubBranchRefActions()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          gitTabOnBranch('a1', 'feature-1'),
          gitTabOnBranch('a2', 'feature-2'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
        branchActions={branchActions}
      />
    ))
    const [rowA, rowB] = screen.getAllByTestId('tab-tree-branch-group')
    if (rowA === undefined || rowB === undefined)
      throw new Error('expected two branch rows')
    const dropdownA = rowA.querySelector('ot-dropdown') as HTMLElement
    const dropdownB = rowB.querySelector('ot-dropdown') as HTMLElement

    await fireEvent.click(within(dropdownB).getByRole('button'))
    await fireEvent.click(within(dropdownB).getByText('Switch to Branch…'))

    expect(branchActions.onChangeBranch).toHaveBeenCalledTimes(1)
    expect(callAt(branchActions.onChangeBranch.mock.calls)[0]).toMatchObject({
      workspaceId: 'ws-1',
      workerId: 'w1',
      gitToplevel: '/home/user/Workspaces/r-feature-2',
      branchName: 'feature-2',
    })

    // And row A's menu items, untouched, never fire B's handler.
    await fireEvent.click(within(dropdownA).getByRole('button'))
    await fireEvent.click(within(dropdownA).getByText('Switch to Branch…'))
    expect(branchActions.onChangeBranch).toHaveBeenCalledTimes(2)
    expect(callAt(branchActions.onChangeBranch.mock.calls, 1)[0]).toMatchObject({
      gitToplevel: '/home/user/Workspaces/r-feature-1',
      branchName: 'feature-1',
    })
  })

  // ----- Branch collapse-key independence --------------------------------

  /**
   * Two branch groups under the same repo whose composite keys would
   * collide under the legacy colon-joined format
   * (`${repoKey}:${branchName}:${workerId}:${gitToplevel}`):
   *   A: workerId="a:b", gitToplevel="/p"   → suffix `feature:a:b:/p`
   *   B: workerId="a",   gitToplevel="b:/p" → suffix `feature:a:b:/p`
   * Branch names can't contain ':' (gitutil rejects it), but worker ids
   * and POSIX paths can. The null-byte composite key keeps the two
   * groups independent — collapsing one must not toggle the other.
   */
  function collisionPairTabs(): [Tab, Tab] {
    seedRepo('a:b', '/p', { branch: 'feature', originUrl: 'https://github.com/o/r.git' })
    seedRepo('a', 'b:/p', { branch: 'feature', originUrl: 'https://github.com/o/r.git' })
    return [
      {
        type: TabType.AGENT,
        workspaceId: 'ws-1',
        id: 'a1',
        title: 'agent',
        tileId: 'tile-1',
        position: '0',
        workerId: 'a:b',
        gitToplevel: '/p',
      } as Tab,
      {
        type: TabType.AGENT,
        workspaceId: 'ws-1',
        id: 'a2',
        title: 'agent',
        tileId: 'tile-1',
        position: '0',
        workerId: 'a',
        gitToplevel: 'b:/p',
      } as Tab,
    ]
  }

  // ----- Row identity stability across tab updates -----------------------

  // Both branches live under one repo so the test exercises the inner
  // (branch) For's reconciliation; one tab per branch keeps the per-row
  // assertion uncluttered.
  function gitTabWithBranch(id: string, branch: string, diffAdded = 0): Tab {
    const toplevel = `/repo/${branch}`
    seedRepo('w1', toplevel, { branch, originUrl: 'https://github.com/o/r.git', diffAdded })
    return {
      type: TabType.AGENT,
      workspaceId: 'ws-1',
      id,
      title: id,
      tileId: 'tile-1',
      position: '0',
      workerId: 'w1',
      gitToplevel: toplevel,
    } as Tab
  }

  it('reuses unaffected branch and tab DOM when one tab\'s git fields update', async () => {
    // Regression guard for the stable-key restructure: the Place For keys by
    // checkout placeKey strings, so a fresh Tab object for one checkout must
    // not remount the sibling checkout's row or the unaffected tab leaf.
    const [tabs, setTabs] = createSignal<Tab[]>([
      gitTabWithBranch('a1', 'main'),
      gitTabWithBranch('a2', 'feature'),
    ])
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={tabs()}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    const branchRows = screen.getAllByTestId('tab-tree-branch-group')
    expect(branchRows).toHaveLength(2)
    // Order is sorted by repo + branch name: "feature" before "main".
    const [featureBefore, mainBefore] = branchRows
    const tabLeavesBefore = screen.getAllByTestId('tab-tree-leaf')
    expect(tabLeavesBefore).toHaveLength(2)

    // Push a fresh Tab object for the "main" branch with an updated diff
    // stat — this mimics a WatchEvents push that replaces one tab's
    // reference while every other tab keeps its identity.
    setTabs((prev) => {
      // The signal was seeded with two tabs and only this updater replaces them.
      const feature = prev[1]
      if (feature === undefined)
        throw new Error('expected the feature tab to still be present')
      return [
        gitTabWithBranch('a1', 'main', 5),
        feature,
      ]
    })

    const branchRowsAfter = screen.getAllByTestId('tab-tree-branch-group')
    expect(branchRowsAfter).toHaveLength(2)
    const [featureAfter, mainAfter] = branchRowsAfter

    // The unchanged checkout row keeps its DOM identity.
    expect(featureAfter).toBe(featureBefore)
    // The affected checkout row keeps its DOM identity too (its stable
    // string key matched), while its stats memo re-runs.
    expect(mainAfter).toBe(mainBefore)

    // The unaffected tab leaf (a2, in the feature branch) keeps its DOM
    // identity since its Tab reference didn't change.
    const featureLeafBefore = tabLeavesBefore.find(el => el.getAttribute('data-tab-id') === 'a2')
    const tabLeavesAfter = screen.getAllByTestId('tab-tree-leaf')
    expect(tabLeavesAfter).toHaveLength(2)
    const featureLeafAfter = tabLeavesAfter.find(el => el.getAttribute('data-tab-id') === 'a2')
    expect(featureLeafBefore).toBeDefined()
    expect(featureLeafAfter).toBe(featureLeafBefore)
  })

  it('keeps unrelated checkout group DOM mounted when a tab in another repo updates', async () => {
    // Two repos, one checkout place each. Updating a tab in repo A must not
    // disturb repo B's row identity — the For keys by placeKey strings so
    // unrelated rows stay mounted across rebuilds.
    function repoTab(id: string, originUrl: string): Tab {
      const toplevel = `/repos/${id}`
      seedRepo('w1', toplevel, { branch: 'main', originUrl })
      return {
        type: TabType.AGENT,
        workspaceId: 'ws-1',
        id,
        title: id,
        tileId: 'tile-1',
        position: '0',
        workerId: 'w1',
        gitToplevel: toplevel,
      } as Tab
    }

    const [tabs, setTabs] = createSignal<Tab[]>([
      repoTab('a1', 'https://github.com/o/alpha.git'),
      repoTab('b1', 'https://github.com/o/beta.git'),
    ])
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={tabs()}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    const checkoutRowsBefore = screen.getAllByTestId('tab-tree-branch-group')
    expect(checkoutRowsBefore).toHaveLength(2)
    const [alphaBefore, betaBefore] = checkoutRowsBefore

    // Replace alpha's tab reference after its diff stats change; beta's tab
    // keeps its identity.
    setTabs((prev) => {
      // The signal was seeded with two tabs and only this updater replaces them.
      const alpha = prev[0]
      const beta = prev[1]
      if (alpha === undefined || beta === undefined)
        throw new Error('expected both repo tabs to still be present')
      seedRepo('w1', `/repos/${alpha.id}`, { branch: 'main', originUrl: 'https://github.com/o/alpha.git', diffAdded: 7 })
      return [
        repoTab('a1', 'https://github.com/o/alpha.git'),
        beta,
      ]
    })

    const checkoutRowsAfter = screen.getAllByTestId('tab-tree-branch-group')
    expect(checkoutRowsAfter).toHaveLength(2)
    const [alphaAfter, betaAfter] = checkoutRowsAfter
    expect(alphaAfter).toBe(alphaBefore)
    expect(betaAfter).toBe(betaBefore)
  })

  // ----- Fingerprint short-circuit ---------------------------------------

  /**
   * A fingerprint over the tree-relevant tab fields controls the inner
   * `tree()` memo. A WatchEvents push that mutates a non-tree
   * field (e.g. `title`) must NOT cause buildTree to rerun — verified
   * indirectly by keeping the rendered DOM nodes stable: Solid's `<For>`
   * keyed reconciliation preserves the same element when its parent
   * memo returns the same reference, so if buildTree had rerun the
   * branch row's DOM node would be a fresh element.
   *
   * Asserted together with the label update it must not cost, because the two
   * are one property: skipping the rebuild is only correct while the rows still
   * resolve their tab LIVE. Pinning the short-circuit alone is what let the
   * leaves render a frozen `Tab` — see the live-row block below.
   */
  it('does not re-reconcile branch rows when only non-tree fields change', async () => {
    seedRepo('w-1', '/repo', { branch: 'main', originUrl: 'https://github.com/o/r.git' })
    const initial: Tab = {
      type: TabType.AGENT,
      workspaceId: 'ws-1',
      id: 'a1',
      title: 'Agent original',
      tileId: 'tile-1',
      position: '0|',
      workerId: 'w-1',
      gitToplevel: '/repo',
    }
    const [tabs, setTabs] = createSignal<Tab[]>([initial])

    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={tabs()}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    const branchRowBefore = screen.getByTestId('tab-tree-branch-group')

    // Replace the tab list with a NEW array containing a NEW tab object
    // that only differs in `title`. Tree fields (workerId/branch/diff
    // counters/etc.) are unchanged so the fingerprint is identical.
    setTabs([
      { ...initial, title: 'Agent renamed' },
    ])

    const branchRowAfter = screen.getByTestId('tab-tree-branch-group')
    // Same DOM node ⇒ no reconciliation ⇒ buildTree's fingerprint gate
    // skipped the rerun.
    expect(branchRowAfter).toBe(branchRowBefore)
    // …and the skipped rebuild cost the leaf nothing.
    expect(screen.getByTestId('tab-tree-leaf').textContent).toContain('Agent renamed')
  })

  /**
   * Companion to the no-op test: a real tree-field change (here a diff
   * stat) must propagate. Verifies the fingerprint includes diff
   * counters — otherwise the stats badge in the sidebar would stay
   * stale.
   */
  it('rebuilds the branch group when a tree-relevant field (diffAdded) changes', () => {
    seedRepo('w-1', '/repo', {
      branch: 'main',
      originUrl: 'https://github.com/o/r.git',
      diffAdded: 0,
      diffDeleted: 0,
      diffUntracked: 0,
    })
    const base: Tab = {
      type: TabType.AGENT,
      workspaceId: 'ws-1',
      id: 'a1',
      title: 'Agent',
      tileId: 'tile-1',
      position: '0|',
      workerId: 'w-1',
      gitToplevel: '/repo',
    }
    const before = buildTree([base], repoGitStore)
    seedRepo('w-1', '/repo', {
      branch: 'main',
      originUrl: 'https://github.com/o/r.git',
      diffAdded: 5,
      diffDeleted: 0,
      diffUntracked: 0,
    })
    const after = buildTree([base], repoGitStore)
    const beforePlace = before.places[0]
    const afterPlace = after.places[0]
    expect(beforePlace?.kind).toBe('checkout')
    expect(afterPlace?.kind).toBe('checkout')
    if (beforePlace?.kind === 'checkout' && afterPlace?.kind === 'checkout') {
      expect(beforePlace.diffAdded).toBe(0)
      expect(afterPlace.diffAdded).toBe(5)
    }
  })

  // Regression: the inner / outer For row bodies used to do
  // `props.group().branchByKey.get(bKey)!` and
  // `groupByKey().get(repoKey)!` non-null assertions, so a tabs array
  // that re-emits with a different key set could let a row's memo read
  // through `undefined` until reconciliation finished. The reactive
  // signal driving the rebuild here mirrors the WatchEvents push that
  // empties (or repopulates) a branch group.
  it('survives a tabs swap that empties every branch group without crashing', () => {
    seedRepo('w-1', '/repo', { branch: 'main', originUrl: 'https://github.com/o/r.git' })
    const before: Tab[] = [
      {
        type: TabType.AGENT,
        workspaceId: 'ws-1',
        id: 'a1',
        title: 'Agent',
        tileId: 'tile-1',
        position: '0|',
        workerId: 'w-1',
        gitToplevel: '/repo',
      } as Tab,
    ]
    const [tabs, setTabs] = createSignal<Tab[]>(before)
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={tabs()}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))
    // Pre-condition: the branch group renders.
    expect(screen.getAllByTestId('tab-tree-branch-group')).toHaveLength(1)
    // Swap to an empty tabs array — every group disappears in lock-step
    // with the keys list. With the non-null assertion this re-render
    // would TypeError out of the row body; the Show guard drops the row
    // cleanly instead.
    setTabs([])
    expect(screen.queryAllByTestId('tab-tree-branch-group')).toHaveLength(0)
  })

  // ----- Live rows behind the cached tree --------------------------------

  /**
   * Regression, and the reason the fingerprint short-circuit above needs a
   * companion here. `buildTree` caches the `Tab` OBJECTS in its branch buckets,
   * and the leaf rows used to resolve through a lookup built from those same
   * cached arrays. Every field the fingerprint omits — title, agent provider,
   * terminal status, PTY title, progress — was therefore frozen at whatever it
   * held when the tree last rebuilt.
   *
   * The user-visible shape: a tab that reaches the sidebar before its worker
   * metadata (a peer client's tab, a `leapmux control tab open`, a cold reload,
   * or a hydration reply landing after a status push already settled the git
   * fields) rendered as the bare "Agent" label with the generic bot icon, and
   * stayed that way until an unrelated tab forced a rebuild.
   *
   * `gitTab` fixtures throughout: a tab with git fields is the case that goes
   * wrong, because the fingerprint already settled before hydration lands.
   */
  describe('resolves each row against the live tab list', () => {
    seedRepo('w-1', '/repo', { branch: 'main', originUrl: 'https://github.com/o/r.git' })
    const bareAgent: Tab = {
      type: TabType.AGENT,
      workspaceId: 'ws-1',
      id: 'a1',
      tileId: 'tile-1',
      position: '0|',
      workerId: 'w-1',
      gitToplevel: '/repo',
    } as Tab

    function renderTabs(initial: Tab[], isWorkerStreamOnline: (workerId: string) => boolean = () => true) {
      const [tabs, setTabs] = createSignal<Tab[]>(initial)
      renderTree(() => (
        <TestWorkspaceTabTree
          repoGitStore={repoGitStore}
          tabs={tabs()}
          activeTabKey={null}
          onTabClick={() => {}}
          isLocalWorkerFn={() => false}
          isWorkerStreamOnline={isWorkerStreamOnline}
          workspaceId="ws-1"
        />
      ))
      return setTabs
    }

    it('picks up a title that arrives after the row was painted', () => {
      const setTabs = renderTabs([bareAgent])
      // Pre-condition: this is exactly what the bug looked like.
      expect(screen.getByTestId('tab-tree-leaf').textContent).toContain('Agent')

      // Hydration lands. Only title/provider move; the git fields the
      // fingerprint covers are byte-identical, so the tree does NOT rebuild.
      setTabs([
        { ...bareAgent, title: 'Agent Kiwi' } as Tab,
      ])
      expect(screen.getByTestId('tab-tree-leaf').textContent).toContain('Agent Kiwi')
    })

    it('picks up an agent provider that arrives after the row was painted', () => {
      const setTabs = renderTabs([bareAgent])
      // Empty ⇒ TabTypeIcon asked for no provider at all, which is what makes
      // the real icon fall back to the generic bot.
      expect(screen.getByTestId('agent-provider-icon').dataset.provider).toBe('')

      setTabs([
        { ...bareAgent, agentProvider: AgentProvider.CLAUDE_CODE } as Tab,
      ])
      expect(screen.getByTestId('agent-provider-icon').dataset.provider)
        .toBe(String(AgentProvider.CLAUDE_CODE))
    })

    it('picks up a rename', () => {
      const named = { ...bareAgent, title: 'Agent Kiwi' } as Tab
      const setTabs = renderTabs([named])
      expect(screen.getByTestId('tab-tree-leaf').textContent).toContain('Agent Kiwi')

      setTabs([
        { ...named, title: 'Renamed' } as Tab,
      ])
      expect(screen.getByTestId('tab-tree-leaf').textContent).toContain('Renamed')
    })

    it('picks up a terminal status flip', () => {
      const term = {
        ...bareAgent,
        type: TabType.TERMINAL,
        id: 't1',
        title: 'zsh',
        status: TerminalStatus.READY,
      } as Tab
      const setTabs = renderTabs([term])
      expect(screen.getByTestId('tab-tree-leaf').dataset.terminalStatus)
        .toBe(String(TerminalStatus.READY))

      setTabs([
        { ...term, status: TerminalStatus.EXITED } as Tab,
      ])
      expect(screen.getByTestId('tab-tree-leaf').dataset.terminalStatus)
        .toBe(String(TerminalStatus.EXITED))
    })

    // DISCONNECTED is the client's own status, not a worker value, and the
    // row still shows it: the leaf states it, and the label fades. The tab
    // does not change, so only the store can move the row, in both directions.
    it('shows a READY terminal as disconnected for as long as its worker is offline', () => {
      const workerOnline = createWorkerOnlineStore()
      const term = {
        ...bareAgent,
        type: TabType.TERMINAL,
        id: 't1',
        title: 'zsh',
        workerId: 'w-1',
        status: TerminalStatus.READY,
      } as Tab
      renderTabs([term], workerOnline.isOnline)
      const label = () => within(screen.getByTestId('tab-tree-leaf')).getByText('zsh')
      expect(label()).not.toHaveClass(terminalStatusStyles.disconnected)

      workerOnline.setOnline('w-1', false)
      expect(screen.getByTestId('tab-tree-leaf').dataset.terminalStatus).toBe(TERMINAL_DISCONNECTED)
      expect(label()).toHaveClass(terminalStatusStyles.disconnected)

      workerOnline.setOnline('w-1', true)
      expect(screen.getByTestId('tab-tree-leaf').dataset.terminalStatus).toBe(String(TerminalStatus.READY))
      expect(label()).not.toHaveClass(terminalStatusStyles.disconnected)
    })

    it('keeps a STARTING terminal of an offline worker as STARTING', () => {
      const term = {
        ...bareAgent,
        type: TabType.TERMINAL,
        id: 't1',
        title: 'zsh',
        workerId: 'w-1',
        status: TerminalStatus.STARTING,
      } as Tab
      renderTabs([term], () => false)

      expect(screen.getByTestId('tab-tree-leaf').dataset.terminalStatus).toBe(String(TerminalStatus.STARTING))
    })

    /**
     * The row must update IN PLACE. Remounting would be a second bug that
     * looks like the fix: the leaf can hold the inline rename `<input>`, and a
     * fresh element drops the focus and the text that the user types.
     */
    it('updates the row without remounting it', () => {
      const setTabs = renderTabs([bareAgent])
      const leafBefore = screen.getByTestId('tab-tree-leaf')

      setTabs([
        { ...bareAgent, title: 'Agent Kiwi' } as Tab,
      ])
      expect(screen.getByTestId('tab-tree-leaf')).toBe(leafBefore)
      expect(leafBefore.textContent).toContain('Agent Kiwi')
    })

    /**
     * The cached bucket can hold a tab that the live list already dropped — a
     * close is a metadata-invisible change until the next rebuild. The row must
     * disappear rather than read through `undefined`.
     */
    it('drops a row whose tab left the live list', () => {
      const second = {
        ...bareAgent,
        id: 'a2',
        position: '1|',
        title: 'Agent Two',
      } as Tab
      const setTabs = renderTabs([
        { ...bareAgent, title: 'Agent One' } as Tab,
        second,
      ])
      expect(screen.getAllByTestId('tab-tree-leaf')).toHaveLength(2)

      setTabs([second])
      const leaves = screen.getAllByTestId('tab-tree-leaf')
      expect(leaves).toHaveLength(1)
      expect(leaves[0]?.textContent).toContain('Agent Two')
    })

    /**
     * `TabDragContext` renders the sidebar drag overlay from the `data` object
     * the row handed solid-dnd, and reads it when the drag STARTS. The row now
     * survives every metadata-only change, so a captured string would pin the
     * overlay to the title the tab had when its row mounted.
     */
    it('reports the live title to the drag overlay', () => {
      draggableData.length = 0
      const setTabs = renderTabs([bareAgent])
      expect(draggableData).toHaveLength(1)
      expect(draggableData[0]?.title).toBe('Agent')

      setTabs([
        { ...bareAgent, title: 'Agent Kiwi' } as Tab,
      ])
      expect(draggableData, 'the row must not have remounted').toHaveLength(1)
      expect(draggableData[0]?.title).toBe('Agent Kiwi')
    })

    /**
     * The branch dialogs freeze what they are handed at open time, so the ref
     * must carry live tabs too — a stale snapshot would count and close the
     * wrong set.
     */
    it('hands the branch dialogs the live tabs, not the cached ones', async () => {
      seedRepo('w-1', '/repo', { branch: 'topic' })
      const branchActions = stubBranchRefActions()
      const [tabs, setTabs] = createSignal<Tab[]>([bareAgent])
      renderTree(() => (
        <TestWorkspaceTabTree
          repoGitStore={repoGitStore}
          tabs={tabs()}
          activeTabKey={null}
          onTabClick={() => {}}
          isLocalWorkerFn={() => false}
          isWorkerStreamOnline={() => true}
          workspaceId="ws-1"
          branchActions={branchActions}
        />
      ))

      setTabs([
        { ...bareAgent, title: 'Agent Kiwi' } as Tab,
      ])
      const branchRow = screen.getByTestId('tab-tree-branch-group')
      await fireEvent.click(branchRow.querySelector('[data-dropdown-trigger]') as HTMLButtonElement)
      await fireEvent.click(screen.getByText('Delete Branch…'))

      expect(branchActions.onDeleteBranch).toHaveBeenCalledTimes(1)
      expect(callAt(branchActions.onDeleteBranch.mock.calls)[0].tabs.map((t: Tab) => t.title)).toEqual(['Agent Kiwi'])
    })
  })

  it('keeps colon-overlapping branch groups independent when one is toggled', async () => {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={collisionPairTabs()}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    const [rowA, rowB] = screen.getAllByTestId('tab-tree-branch-group')
    if (rowA === undefined || rowB === undefined)
      throw new Error('expected two branch rows')
    const chevronOf = (row: HTMLElement) => row.querySelector('svg')!
    const isExpanded = (row: HTMLElement) => chevronOf(row).getAttribute('class')!.includes('chevronExpanded')

    expect(isExpanded(rowA)).toBe(true)
    expect(isExpanded(rowB)).toBe(true)

    await fireEvent.click(rowA)
    expect(isExpanded(rowA)).toBe(false)
    expect(isExpanded(rowB)).toBe(true)

    await fireEvent.click(rowA)
    expect(isExpanded(rowA)).toBe(true)
    expect(isExpanded(rowB)).toBe(true)
  })

  // In the flat-place tree, every checkout row carries both branch actions and
  // the shared Repository block directly on its context menu.
  describe('the checkout row repository menu', () => {
    function openCheckoutMenu() {
      const row = screen.getByTestId('tab-tree-branch-group')
      fireEvent.click(row.querySelector('[data-dropdown-trigger]') as HTMLButtonElement)
    }

    it('offers the repository block on the flattened checkout row', () => {
      renderTree(() => (
        <TestWorkspaceTabTree
          repoGitStore={repoGitStore}
          tabs={[
            gitTab('a1'),
          ]}
          activeTabKey={null}
          onTabClick={() => {}}
          isLocalWorkerFn={() => false}
          isWorkerStreamOnline={() => true}
          workspaceId="ws-1"
          branchActions={stubBranchRefActions()}
        />
      ))
      openCheckoutMenu()

      expect(screen.getByText('Repository')).toBeInTheDocument()
      expect(screen.getByRole('menuitem', { name: 'Copy Repository Path', hidden: true })).toBeInTheDocument()
    })

    // The local-only rows open THIS machine's file manager, so a remote
    // worker's absolute path either does not exist here or is another directory.
    it('offers Reveal in file manager only once the tree says the worker is local', () => {
      renderTree(() => (
        <TestWorkspaceTabTree
          repoGitStore={repoGitStore}
          tabs={[
            gitTab('a1'),
          ]}
          activeTabKey={null}
          onTabClick={() => {}}
          workspaceId="ws-1"
          isLocalWorkerFn={() => true}
          isWorkerStreamOnline={() => true}
          branchActions={stubBranchRefActions()}
        />
      ))
      openCheckoutMenu()

      expect(screen.getByRole('menuitem', { name: 'Reveal in File Manager', hidden: true })).toBeInTheDocument()
    })

    it('hides the local-only rows when the tree says the worker is remote', () => {
      renderTree(() => (
        <TestWorkspaceTabTree
          repoGitStore={repoGitStore}
          tabs={[
            gitTab('a1'),
          ]}
          activeTabKey={null}
          onTabClick={() => {}}
          workspaceId="ws-1"
          isLocalWorkerFn={() => false}
          isWorkerStreamOnline={() => true}
          branchActions={stubBranchRefActions()}
        />
      ))
      openCheckoutMenu()

      expect(screen.queryByRole('menuitem', { name: 'Reveal in File Manager', hidden: true })).not.toBeInTheDocument()
      // The path is still copyable: it is what a user pastes into an ssh
      // session on the machine that actually has it.
      expect(screen.getByRole('menuitem', { name: 'Copy Repository Path', hidden: true })).toBeInTheDocument()
    })

    // The kebab is one of two ways in. The other is the row itself, which the
    // tree wires through `contextMenuFor` -- and that wiring is what this
    // asserts: the same menu, from a gesture that never touches the trigger.
    it('opens from a right-click on the checkout row, without the kebab', async () => {
      renderTree(() => (
        <TestWorkspaceTabTree
          repoGitStore={repoGitStore}
          tabs={[
            gitTab('a1'),
          ]}
          activeTabKey={null}
          onTabClick={() => {}}
          isLocalWorkerFn={() => false}
          isWorkerStreamOnline={() => true}
          workspaceId="ws-1"
          branchActions={stubBranchRefActions()}
        />
      ))
      const checkoutRow = screen.getByTestId('tab-tree-branch-group')

      vi.useFakeTimers()
      try {
        expect(screen.queryByRole('menuitem', { name: 'Copy Repository Path', hidden: true })).not.toBeInTheDocument()
        checkoutRow.dispatchEvent(new MouseEvent('contextmenu', {
          clientX: 10,
          clientY: 10,
          bubbles: true,
          cancelable: true,
        }))
        vi.runAllTimers()
        expect(screen.getByRole('menuitem', { name: 'Copy Repository Path', hidden: true })).toBeInTheDocument()
      }
      finally {
        vi.useRealTimers()
      }
    })
  })
})

// Subagent rows render as CHILDREN of their parent agent row, one indent level
// deeper. Asserted through the rendered indent (TabLeaf's only expression of
// depth) and through document order, so the test pins what the user sees.
describe('WorkspaceTabTree subagent nesting', () => {
  function subagentTab(id: string, parentAgentId: string): Tab {
    return {
      ...makeTab(TabType.AGENT, id, id),
      parentAgentId,
    } as Tab
  }

  function leafIndents(): { id: string, indent: number }[] {
    return screen.getAllByTestId('tab-tree-leaf').map(el => ({
      id: el.getAttribute('data-tab-id') ?? '',
      indent: Number((el as HTMLElement).style.getPropertyValue(LEVEL_VAR)),
    }))
  }

  // The indent a leaf row carries, as a value: the id-order assertion above
  // each comparison states which row the index names, and the numeric
  // matchers take a number, not a number-or-undefined.
  function indentAt(rows: { id: string, indent: number }[], index: number): number {
    const row = rows[index]
    if (row === undefined)
      throw new Error(`expected a leaf row at ${index}`)
    return row.indent
  }

  it('indents a subagent row one level under its parent', () => {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.AGENT, 'root', 'Root'),
          subagentTab('kid', 'root'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    const rows = leafIndents()
    expect(rows.map(r => r.id)).toEqual(['root', 'kid'])
    expect(indentAt(rows, 1)).toBeGreaterThan(indentAt(rows, 0))
  })

  it('renders a subagent of a subagent two levels deep', () => {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.AGENT, 'root', 'Root'),
          subagentTab('kid', 'root'),
          subagentTab('grandkid', 'kid'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    const rows = leafIndents()
    expect(rows.map(r => r.id)).toEqual(['root', 'kid', 'grandkid'])
    expect(rows.map(row => row.indent)).toEqual([1, 2, 3])
  })

  it('keeps a subagent flush with the roots when its parent tab is closed', () => {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.AGENT, 'other', 'Other'),
          subagentTab('kid', 'gone'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))

    // Both are roots, so the usual sort (position, then id) orders them.
    const rows = leafIndents()
    expect(rows.map(r => r.id)).toEqual(['kid', 'other'])
    expect(indentAt(rows, 1)).toBe(indentAt(rows, 0))
  })

  it('re-nests a row when its parent link arrives after the first paint', () => {
    const [tabs, setTabs] = createSignal<Tab[]>([
      makeTab(TabType.AGENT, 'root', 'Root'),
      makeTab(TabType.AGENT, 'kid', 'Kid'),
    ])
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={tabs()}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))
    const flat = leafIndents()
    expect(indentAt(flat, 1)).toBe(indentAt(flat, 0))

    // Hydration fills in parentAgentId; the cached tree must rebuild.
    setTabs([
      makeTab(TabType.AGENT, 'root', 'Root'),
      subagentTab('kid', 'root'),
    ])

    const rows = leafIndents()
    expect(rows.map(r => r.id)).toEqual(['root', 'kid'])
    expect(indentAt(rows, 1)).toBeGreaterThan(indentAt(rows, 0))
  })
})

// The status a process reported (`leapmux tab status set`), beside
// the tab's title in the sidebar, as in the tab strip.
describe('WorkspaceTabTree tab status', () => {
  function renderTabs(tabs: () => Tab[]) {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={tabs()}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-status"
      />
    ))
  }

  it('shows the status of the tab that has one, and only there', () => {
    renderTabs(() => [
      {
        ...makeTab(TabType.AGENT, 'a1', 'Builder'),
        tabStatus: { text: 'Migrating rows', progressPercent: 0, tone: 'success' },
      } as Tab,
      makeTab(TabType.AGENT, 'a2', 'Quiet'),
    ])

    const [builder, quiet] = screen.getAllByTestId('tab-tree-leaf')
    if (builder === undefined || quiet === undefined)
      throw new Error('expected two leaf rows')
    const status = within(builder).getByTestId('tab-status')
    expect(status).toHaveAttribute('data-tone', 'success')
    expect(within(status).getByTestId('tab-status-text')).toHaveTextContent('Migrating rows')
    const progress = within(status).getByRole('progressbar', { name: 'Migrating rows' })
    expect(status).toHaveTextContent('0%')
    expect(progress).toHaveAttribute('aria-valuenow', '0')
    expect(progress).toHaveAttribute('data-tone', 'success')
    expect(within(quiet).queryByTestId('tab-status')).toBeNull()
    expect(within(quiet).queryByRole('progressbar')).toBeNull()
  })

  it('shows direct child counts and status on both hover targets even when collapsed', () => {
    vi.useFakeTimers()
    try {
      renderTabs(() => [
        { ...makeTab(TabType.AGENT, 'a1', 'Builder'), pinned: true, tabStatus: { text: 'Testing', tone: 'neutral', progressPercent: 42 } },
        { ...makeTab(TabType.TERMINAL, 't1'), parentTabId: 'a1' },
        { ...makeTab(TabType.AGENT, 'a2'), nativeRootAgentId: 'a1' },
        { ...makeTab(TabType.AGENT, 'a3'), nativeRootAgentId: 'a1', parentAgentId: 'a2' },
      ])
      const parent = screen.getByRole('group', { name: 'Builder' })
      const disclosure = within(parent).getByRole('button', { name: 'Child Tabs of Builder' })
      fireEvent.click(disclosure)
      expect(disclosure).toHaveAttribute('aria-expanded', 'false')
      const label = within(parent).getByTestId('sidebar-tab-label')
      const tooltip = hoverForTooltip(label)
      expect(tooltip).toHaveTextContent('Builder')
      expect(tooltip).toHaveTextContent('Testing (42%)')
      expect(tooltip).toHaveTextContent('Pinned')
      expect(tooltip).toHaveTextContent('2 child tabs')
      unhoverTooltip(label)
      expect(hoverForTooltip(within(parent).getByTestId('tab-status'))?.textContent).toBe(tooltip?.textContent)
    }
    finally {
      vi.useRealTimers()
    }
  })

  // A status changes without changing the tree's structure, so the row must
  // follow it in place, the way it follows a title.
  it('keeps space for the notification dot when a status appears and clears', () => {
    const [status, setStatus] = createSignal<Tab['tabStatus']>(undefined)
    // Rendered here rather than through renderTabs: solid/reactivity rejects an
    // accessor handed to a plain helper.
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          {
            ...makeTab(TabType.AGENT, 'a1', 'Builder'),
            hasNotification: true,
            tabStatus: status(),
          } as Tab,
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-status-live"
      />
    ))
    const leaf = () => screen.getByTestId('tab-tree-leaf')
    expect(within(leaf()).queryByTestId('tab-status')).toBeNull()
    expect(leaf().className).toContain(rowWithRestingAction)

    setStatus({ text: 'Waiting for review', progressPercent: undefined, tone: 'warning' })
    expect(within(leaf()).getByTestId('tab-status-text')).toHaveTextContent('Waiting for review')
    expect(leaf().className).toContain(rowWithRestingAction)

    setStatus(undefined)
    expect(within(leaf()).queryByTestId('tab-status')).toBeNull()
    expect(leaf().className).toContain(rowWithRestingAction)
  })
})

// The unseen-activity marker: on a tab row for its own notification, and on a
// COLLAPSED group header for anything folded under it.
describe('WorkspaceTabTree activity marker', () => {
  const MARKER = 'sidebar-tab-notification'
  const TOPLEVEL = '/home/user/Workspaces/r'

  /** A tab in a repo, so it lands under a repo group and a branch group. */
  function repoTab(id: string, hasNotification?: boolean): Tab {
    seedRepo('w1', TOPLEVEL, { branch: 'feature', originUrl: 'https://github.com/o/r.git' })
    return {
      type: TabType.AGENT,
      workspaceId: 'ws-marker',
      id,
      title: id,
      tileId: 'tile-1',
      position: '0',
      workerId: 'w1',
      gitToplevel: TOPLEVEL,
      hasNotification,
    } as Tab
  }

  function renderTabs(tabs: () => Tab[], workspaceId: string) {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={tabs()}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId={workspaceId}
      />
    ))
  }

  const branchRow = () => screen.getByTestId('tab-tree-branch-group')

  it('marks the tab row that carries a notification, and only that row', () => {
    renderTabs(() => [
      {
        ...makeTab(TabType.AGENT, 'a1', 'Marked'),
        hasNotification: true,
      } as Tab,
      makeTab(TabType.AGENT, 'a2', 'Quiet'),
    ], 'ws-marker-leaf')

    const [marked, quiet] = screen.getAllByTestId('tab-tree-leaf')
    if (marked === undefined || quiet === undefined)
      throw new Error('expected two leaf rows')
    const dot = within(marked).getByTestId(MARKER)
    const menuTrigger = within(marked).getByTestId('workspace-tab-menu-trigger')
    const slot = dot.closest(`.${actionSlot}`)
    expect(slot).not.toBeNull()
    expect(slot!.closest(`.${sidebarActions}`)).not.toBeNull()
    expect(menuTrigger.closest(`.${actionSlot}`)).toBe(slot)
    expect(dot.className).toContain(actionSlotResting)
    expect(marked.className).toContain(rowWithRestingAction)

    expect(within(quiet).queryByTestId(MARKER)).not.toBeInTheDocument()
    expect(quiet.className).not.toContain(rowWithRestingAction)
  })

  it('leaves the group header unmarked while it is expanded', async () => {
    // The leaf row shows its own marker there, so a second dot on the header
    // would say the same thing twice.
    renderTabs(() => [
      repoTab('a1', true),
    ], 'ws-marker-expanded')

    expect(within(screen.getByTestId('tab-tree-leaf')).getByTestId(MARKER)).toBeInTheDocument()
    expect(within(branchRow()).queryByTestId(MARKER)).not.toBeInTheDocument()
  })

  it('rolls the marker up to a collapsed branch header inside its actionSlot', async () => {
    const startActions = stubWorkspaceStartActions()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          repoTab('a1', true),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-marker-branch"
        startActions={startActions}
        branchActions={stubBranchRefActions()}
      />
    ))

    const group = branchRow()
    expect(group.className).not.toContain(rowWithRestingClusterAction)
    await fireEvent.click(group)

    const dot = within(group).getByTestId(MARKER)
    const slot = dot.closest(`.${actionSlot}`)
    expect(slot).not.toBeNull()
    expect(dot.className).toContain(actionSlotResting)
    expect(group.className).toContain(rowWithRestingClusterAction)
    expect(group.querySelector('[data-dropdown-trigger]')?.closest(`.${actionSlot}`)).toBe(slot)
  })

  it('leaves a collapsed header unmarked when nothing under it is marked', async () => {
    renderTabs(() => [
      repoTab('a1'),
    ], 'ws-marker-none')

    await fireEvent.click(branchRow())

    expect(within(branchRow()).queryByTestId(MARKER)).not.toBeInTheDocument()
  })

  it('leaves modified arrows to the browser', () => {
    renderTabs(() => [
      repoTab('a1'),
    ], 'ws-modifiers')
    const toggle = within(branchRow()).getByRole('button', { name: 'Toggle Group' })
    for (const modifier of [
      'altKey',
      'ctrlKey',
      'metaKey',
      'shiftKey',
      'isComposing',
    ]) {
      expect(fireEvent.keyDown(toggle, { key: 'ArrowLeft', [modifier]: true })).toBe(true)
      expect(toggle).toHaveAttribute('aria-expanded', 'true')
    }
  })

  it('restores focus to the group before removing a focused row in a large tree', () => {
    const tabs = Array.from({ length: 100 }, (_, i) => repoTab(`a${i}`))
    const scroller = document.createElement('div')
    Object.defineProperty(scroller, 'clientHeight', { value: 300 })
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={tabs}
        scroller={() => scroller}
        activeTabKey={tabKey(tabs[99]!)}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-large-focus"
      />
    ))
    const group = branchRow()
    const toggle = within(group).getByRole('button', { name: 'Toggle Group' })
    const current = screen.getAllByTestId('tab-tree-leaf').find(row => row.dataset.tabId === 'a99')!
    current.focus()
    fireEvent.click(group)
    expect(toggle).toHaveFocus()
    expect(group).toHaveAttribute('data-contains-current', 'true')
    expect(current).not.toBeInTheDocument()
    fireEvent.keyDown(toggle, { key: 'ArrowRight' })
    fireEvent.keyDown(toggle, { key: 'ArrowRight' })
    expect(screen.getAllByTestId('tab-tree-leaf')[0]).toHaveFocus()
  })

  it('restores focus when the disclosure hides a focused leaf', () => {
    renderTabs(() => [
      repoTab('a1'),
    ], 'ws-focus')
    const toggle = within(branchRow()).getByRole('button', { name: 'Toggle Group' })
    screen.getByTestId('tab-tree-leaf').focus()
    toggle.click()
    expect(toggle).toHaveFocus()
  })

  it('updates notifications independently of the hidden current tab and restores focus on collapse', async () => {
    // `tabBuildKey` deliberately excludes hasNotification, so this update
    // rebuilds nothing: the branch group keeps the tab objects it cached. A
    // roll-up that read those would stay dark for the rest of the session.
    // renderTabs cannot take this signal: solid/reactivity rejects an accessor
    // handed to a plain helper, and an arrow that calls it, and the rule exempts
    // only a `use*`/`create*` name that a test render helper should not carry.
    const current = repoTab('a1')
    const marked = { ...current, hasNotification: true }
    const [tabs, setTabs] = createSignal<Tab[]>([current])
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={tabs()}
        activeTabKey={tabKey(current)}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId={current.workspaceId}
      />
    ))

    const leaf = screen.getByTestId('tab-tree-leaf')
    leaf.focus()
    expect(leaf).toHaveFocus()
    const group = branchRow()
    await fireEvent.click(group)
    expect(within(group).getByRole('button', { name: 'Toggle Group' })).toHaveFocus()
    expect(group).toHaveAttribute('data-contains-current', 'true')
    expect(within(group).queryByTestId(MARKER)).not.toBeInTheDocument()

    setTabs([marked])
    expect(within(group).getByTestId(MARKER)).toBeInTheDocument()
    expect(group).toHaveAttribute('data-contains-current', 'true')

    setTabs([current])
    expect(within(group).queryByTestId(MARKER)).not.toBeInTheDocument()
    expect(group).toHaveAttribute('data-contains-current', 'true')

    // The group disappears when its last tab closes, even with a pending notification.
    setTabs([marked])
    expect(within(group).getByTestId(MARKER)).toBeInTheDocument()
    setTabs([])
    expect(group).not.toBeInTheDocument()
    expect(screen.queryByTestId(MARKER)).not.toBeInTheDocument()
  })
})

describe('WorkspaceTabTree unified flat places', () => {
  it('renders DirectoryPlaceRow with FolderContextMenu for non-git working directories', async () => {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          {
            ...makeTab(TabType.TERMINAL, 't1', 'zsh'),
            workerId: 'w1',
            workingDir: '/tmp/scratch',
          } as Tab,
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-dir"
      />
    ))

    const dirRow = screen.getByTestId('tab-tree-directory-group')
    expect(dirRow.textContent).toContain('/tmp/scratch')

    await fireEvent.click(within(dirRow).getByTestId('folder-row-menu-trigger'))
    expect(screen.getByTestId('folder-context-menu')).toBeInTheDocument()
    expect(screen.getByRole('menuitem', { name: 'Copy Path', hidden: true })).toBeInTheDocument()
  })

  it('renders ViewersPlaceRow without inline agent provenance for artifact and image tabs while keeping Jump to source agent', async () => {
    const onTabClick = vi.fn()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          {
            ...makeTab(TabType.AGENT, 'a1', 'Planner'),
            workerId: 'w1',
            workingDir: '/tmp/scratch',
          } as Tab,
          {
            ...makeTab(TabType.ARTIFACT, 'art1', 'plan.md'),
            artifactOriginAgentId: 'a1',
          } as Tab,
          {
            ...makeTab(TabType.IMAGE, 'img1', 'diagram.png'),
            imageAgentId: 'a1',
          } as Tab,
        ]}
        activeTabKey={null}
        onTabClick={onTabClick}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-viewers"
      />
    ))

    expect(screen.getByTestId('tab-tree-viewers-group')).toBeInTheDocument()
    expect(screen.queryByTestId('tab-tree-provenance')).toBeNull()

    const artifactLeaf = screen.getAllByTestId('tab-tree-leaf').find(el => el.getAttribute('data-tab-id') === 'art1')!
    const imageLeaf = screen.getAllByTestId('tab-tree-leaf').find(el => el.getAttribute('data-tab-id') === 'img1')!
    expect(artifactLeaf).toHaveTextContent('plan.md')
    expect(artifactLeaf).not.toHaveTextContent('Planner')
    expect(imageLeaf).toHaveTextContent('diagram.png')
    expect(imageLeaf).not.toHaveTextContent('Planner')

    vi.useFakeTimers()
    try {
      for (const leaf of [
        artifactLeaf,
        imageLeaf,
      ]) {
        leaf.dispatchEvent(new MouseEvent('contextmenu', {
          clientX: 10,
          clientY: 10,
          bubbles: true,
          cancelable: true,
        }))
        vi.runAllTimers()
        const jumpBtn = within(leaf).getByTestId('tab-menu-jump-source-agent')
        await fireEvent.click(jumpBtn)
      }
    }
    finally {
      vi.useRealTimers()
    }

    expect(onTabClick).toHaveBeenCalledTimes(2)
    expect(onTabClick).toHaveBeenNthCalledWith(1, TabType.AGENT, 'a1')
    expect(onTabClick).toHaveBeenNthCalledWith(2, TabType.AGENT, 'a1')
  })

  it('omits inline agent provenance for both top-level and nested artifact tabs and supports Close All Viewers', async () => {
    const onCloseTabs = vi.fn()
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          {
            ...makeTab(TabType.AGENT, 'a1', 'Planner'),
            workerId: 'w1',
            workingDir: '/tmp/scratch',
          } as Tab,
          {
            ...makeTab(TabType.ARTIFACT, 'art-child', 'child-plan.md'),
            parentTabId: 'a1',
            artifactOriginAgentId: 'a1',
          } as Tab,
          {
            ...makeTab(TabType.ARTIFACT, 'art-top', 'top-plan.md'),
            artifactOriginAgentId: 'a1',
          } as Tab,
        ]}
        activeTabKey={null}
        onTabClick={vi.fn()}
        tabItemOps={{ onCloseTabs }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-viewers-child"
      />
    ))

    expect(screen.queryByTestId('tab-tree-provenance')).toBeNull()

    // Viewers place header exposes Close All Viewers action.
    fireEvent.click(screen.getByTestId('viewers-row-menu-trigger'))
    fireEvent.click(screen.getByTestId('viewers-close-all'))
    expect(onCloseTabs).toHaveBeenCalledOnce()
    expect(onCloseTabs.mock.calls[0]?.[0].map((t: Tab) => t.id)).toEqual(['art-top'])
  })

  it('shows an icon button before the title when a child uses another checkout', () => {
    seedRepo('w1', '/repo/main', { branch: 'main', originUrl: 'https://github.com/o/app.git' })
    seedRepo('w1', '/repo/feat', { branch: 'feat', originUrl: 'https://github.com/o/app.git' })
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          {
            ...makeTab(TabType.AGENT, 'a1', 'Root'),
            workerId: 'w1',
            gitToplevel: '/repo/main',
          } as Tab,
          {
            ...makeTab(TabType.AGENT, 'a2', 'Child'),
            workerId: 'w1',
            gitToplevel: '/repo/feat',
            parentTabId: 'a1',
          } as Tab,
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-child-context"
      />
    ))

    // Root-anchored: only the root's checkout renders as a Place header.
    expect(screen.getAllByTestId('tab-tree-branch-group')).toHaveLength(1)
    const button = screen.getByTestId('tab-tree-child-context')
    expect(button).toHaveAccessibleName(/app · feat/u)
    expect(button.textContent).toBe('')
    expect(within(button).getByTestId('branch-icon')).toBeVisible()
    expect(button.compareDocumentPosition(screen.getByText('Child')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('hides Open child tab in the context menu of viewer tabs', () => {
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.IMAGE, 'img1', 'shot.png'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        tabItemOps={{
          onOpenChild: vi.fn(),
        }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-viewer-no-child"
      />
    ))

    const leaf = screen.getByTestId('tab-tree-leaf')
    vi.useFakeTimers()
    try {
      leaf.dispatchEvent(new MouseEvent('contextmenu', {
        clientX: 10,
        clientY: 10,
        bubbles: true,
        cancelable: true,
      }))
      vi.runAllTimers()
      expect(screen.queryByTestId('tab-menu-open-child')).not.toBeInTheDocument()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('requires a fresh sidebar menu before inspecting a moved inactive root', () => {
    const inspect = vi.fn()
    const select = vi.fn()
    const [tile, setTile] = createSignal('tile-1')
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          {
            ...makeTab(TabType.AGENT, 'viewer'),
            parentTabId: '',
            tileId: tile(),
          },
        ]}
        activeTabKey={null}
        onTabClick={select}
        tabItemOps={{
          restartAction: (tab) => {
            const captured = tab.tileId
            return {
              agentId: tab.id,
              kind: 'gateway',
              label: 'Restart Hermes Gateway…',
              get disabled() { return captured !== tile() },
              run: () => inspect(tab.id, captured),
            }
          },
        }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-1"
      />
    ))
    const trigger = screen.getByTestId('workspace-tab-menu-trigger')
    trigger.click()
    const held = screen.getByText('Restart Hermes Gateway…')
    setTile('tile-2')
    held.click()
    expect(inspect).not.toHaveBeenCalled()
    expect(held).toBeDisabled()
    const menu = screen.getByTestId('tab-tree-leaf-menu')
    menu.hidePopover()

    menu.showPopover()
    screen.getByText('Restart Hermes Gateway…').click()
    expect(inspect).toHaveBeenCalledExactlyOnceWith('viewer', 'tile-2')
    expect(select).not.toHaveBeenCalled()
  })

  it('threads reopen closed tab actions into the sidebar tab context menu', () => {
    const onReopenClosedTab = vi.fn()
    const [canReopen, setCanReopen] = createSignal(false)
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          makeTab(TabType.AGENT, 'a-reopen', 'Agent'),
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        tabItemOps={{
          onReopenClosedTab,
          canReopenClosedTab: wsId => wsId === 'ws-reopen' && canReopen(),
        }}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-reopen"
      />
    ))

    const leaf = screen.getByTestId('tab-tree-leaf')
    vi.useFakeTimers()
    try {
      leaf.dispatchEvent(new MouseEvent('contextmenu', {
        clientX: 10,
        clientY: 10,
        bubbles: true,
        cancelable: true,
      }))
      vi.runAllTimers()
      const reopenItem = screen.getByTestId('tab-menu-reopen-closed')
      expect(reopenItem).toBeDisabled()
      setCanReopen(true)
      expect(reopenItem).toBeEnabled()
      fireEvent.click(reopenItem)
      expect(onReopenClosedTab).toHaveBeenCalledExactlyOnceWith('ws-reopen')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('disables only branch mutations on an unborn HEAD checkout while keeping New Agent enabled', async () => {
    seedRepo('w1', '/repo/empty', { branch: '', originUrl: '' })
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[
          {
            ...makeTab(TabType.AGENT, 'a1', 'Init'),
            workerId: 'w1',
            gitToplevel: '/repo/empty',
          } as Tab,
        ]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        workspaceId="ws-unborn"
        branchActions={stubBranchRefActions()}
        startActions={stubWorkspaceStartActions()}
      />
    ))

    const checkoutRow = screen.getByTestId('tab-tree-branch-group')
    await fireEvent.click(checkoutRow.querySelector('[data-dropdown-trigger]') as HTMLButtonElement)
    expect(screen.getByText('Switch to Branch…').closest('button')).toBeDisabled()
    expect(screen.getByText('New Agent…').closest('button')).not.toBeDisabled()
  })

  it('reactively updates a PendingPlace row when worker online status toggles without tab changes', () => {
    const [online, setOnline] = createSignal(true)
    const pendingTab = {
      ...makeTab(TabType.AGENT, 'p1', 'Booting'),
      workerId: 'w-flaky',
    } as Tab
    renderTree(() => (
      <TestWorkspaceTabTree
        repoGitStore={repoGitStore}
        tabs={[pendingTab]}
        activeTabKey={null}
        onTabClick={() => {}}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => online()}
        isWorkerKnownOnline={() => online()}
        workerInfoFn={() => ({
          name: 'RemoteBox',
          os: 'linux',
          arch: 'amd64',
          homeDir: '/home/dev',
          version: '1',
          commitHash: '',
          buildTime: '',
          updatedAt: 1,
        })}
        workspaceId="ws-online-toggle"
      />
    ))

    expect(screen.getByTestId('tab-tree-pending-group')).toHaveTextContent('Pending')
    setOnline(false)
    expect(screen.getByTestId('tab-tree-pending-group')).toHaveTextContent('Offline (RemoteBox)')
  })
})

it('keeps a pinned location actionable without fake children or a drop target', () => {
  const pins = {
    forWorkspace: () => [
      {
        workerId: 'worker',
        pinId: 'pin',
        path: '/docs',
        state: 'ready',
      },
    ],
  } as unknown as CheckoutPinsStore
  renderTree(() => (
    <CheckoutPinsContext.Provider value={pins}>
      <TestWorkspaceTabTree
        tabs={[]}
        workspaceId="ws"
        activeTabKey={null}
        onTabClick={vi.fn()}
        repoGitStore={repoGitStore}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
      />
    </CheckoutPinsContext.Provider>
  ))
  const row = screen.getByTestId('tab-tree-directory-group')
  expect(row).not.toHaveAttribute('aria-expanded')
  expect(row).not.toHaveAttribute('data-detach-drop')
  expect(within(row).queryByText('Offline')).not.toBeInTheDocument()
  expect(row.nextElementSibling).toBeNull()
  expect(screen.queryByTestId('tab-tree-leaf')).toBeNull()
})

it('updates the explanation when the same pin fails a different identity check', () => {
  const [mismatch, setMismatch] = createSignal('The folder is no longer a Git checkout.')
  const pins = {
    forWorkspace: () => [
      {
        workerId: 'worker',
        pinId: 'changed',
        path: '/docs',
        state: 'replaced',
        mismatch: mismatch(),
      },
    ],
  } as unknown as CheckoutPinsStore
  renderTree(() => (
    <CheckoutPinsContext.Provider value={pins}>
      <TestWorkspaceTabTree
        tabs={[]}
        workspaceId="ws"
        activeTabKey={null}
        onTabClick={vi.fn()}
        repoGitStore={repoGitStore}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
      />
    </CheckoutPinsContext.Provider>
  ))
  const row = screen.getByTestId('tab-tree-unavailable-pin')
  expect(row).toHaveAccessibleDescription(/no longer a Git checkout/)
  setMismatch('Shared Git directory path changed from "old" to "new".')
  expect(row).toHaveAccessibleDescription(/Shared Git directory path changed from "old" to "new"/)
  expect(row).not.toHaveAccessibleDescription(/no longer a Git checkout/)
})

it('opens the unavailable pin menu from the row and restores workspace focus after Unpin', async () => {
  const [retained, setRetained] = createSignal(true)
  const pins = {
    forWorkspace: () => retained()
      ? [
          {
            workerId: 'worker',
            pinId: 'missing',
            path: '/docs',
            state: 'missing',
          },
        ]
      : [],
    removePins: vi.fn(async () => { setRetained(false) }),
    captureAccount: () => () => true,
    resolvePins: vi.fn(),
  } as unknown as CheckoutPinsStore
  renderTree(() => (
    <div data-testid="workspace-item-ws">
      <button type="button"><span data-testid="workspace-title">My workspace</span></button>
      <CheckoutPinsContext.Provider value={pins}>
        <TestWorkspaceTabTree
          tabs={[]}
          workspaceId="ws"
          activeTabKey={null}
          onTabClick={vi.fn()}
          repoGitStore={repoGitStore}
          isLocalWorkerFn={() => false}
          isWorkerStreamOnline={() => true}
        />
      </CheckoutPinsContext.Provider>
    </div>
  ))
  const row = screen.getByTestId('tab-tree-unavailable-pin')
  expect(row).toHaveAccessibleDescription(/The Worker cannot find the pinned folder/)
  expect(within(row).getByText('Missing')).toHaveAttribute('data-variant', 'warning')
  expect(row).toHaveAttribute('tabindex', '0')
  row.focus()
  expect(row).toHaveFocus()
  vi.useFakeTimers()
  const show = vi.spyOn(HTMLElement.prototype, 'showPopover')
  try {
    fireEvent.keyDown(row, { key: 'F10', shiftKey: true })
    await vi.advanceTimersByTimeAsync(0)
    const retry = screen.getByRole('menuitem', { name: 'Retry', hidden: true })
    expect(show).toHaveBeenCalledTimes(1)
    expect(show.mock.contexts[0]).toBe(retry.closest('menu'))
    fireEvent.keyDown(retry, { key: 'Escape' })

    fireEvent.pointerDown(row, {
      pointerType: 'touch',
      pointerId: 1,
      isPrimary: true,
      clientX: 10,
      clientY: 10,
    })
    await vi.advanceTimersByTimeAsync(1000)
    expect(screen.getByRole('menuitem', { name: 'Retry', hidden: true })).toBeInTheDocument()
    fireEvent.pointerUp(row, {
      pointerType: 'touch',
      pointerId: 1,
      isPrimary: true,
      clientX: 10,
      clientY: 10,
    })
    fireEvent.click(row)
    await vi.advanceTimersByTimeAsync(1000)
  }
  finally {
    show.mockRestore()
    vi.useRealTimers()
  }

  fireEvent.click(screen.getByRole('menuitem', { name: 'Unpin', hidden: true }))
  expect(pins.removePins).toHaveBeenCalledExactlyOnceWith('ws', ['missing'])
  await waitFor(() => expect(screen.getByRole('button', { name: 'My workspace' })).toHaveFocus())
  expect(row).not.toBeInTheDocument()
})

it('does not move focus in the next account when a prior unpin finishes', async () => {
  setStorageAccountForTests('pin-owner')
  const held = deferred<void>()
  const removePins = vi.fn(() => held.promise)
  renderTree(() => {
    const pins = createCheckoutPinsStore({
      online: () => false,
      visible: () => true,
      repoGit: repoGitStore,
      retryablePinEdits: () => [],
      retryPinEdit: vi.fn(),
    })
    pins.forWorkspace = () => [
      {
        workerId: 'worker',
        pinId: 'missing',
        path: '/docs',
        state: 'missing',
      },
    ]
    pins.removePins = removePins
    const [originalAccount, setOriginalAccount] = createSignal(true)
    onCleanup(onStorageAccountChange(() => {
      pins.clearAccount()
      setOriginalAccount(false)
    }))
    return (
      <div data-testid="workspace-item-ws">
        <button type="button">
          <span data-testid="workspace-title">
            {originalAccount()
              ? 'Prior workspace'
              : 'New Workspace'}
          </span>
        </button>
        <Show when={originalAccount()} fallback={<button type="button">Next account</button>}>
          <CheckoutPinsContext.Provider value={pins}>
            <TestWorkspaceTabTree
              tabs={[]}
              workspaceId="ws"
              activeTabKey={null}
              onTabClick={vi.fn()}
              repoGitStore={repoGitStore}
              isLocalWorkerFn={() => false}
              isWorkerStreamOnline={() => true}
            />
          </CheckoutPinsContext.Provider>
        </Show>
      </div>
    )
  })
  const row = screen.getByTestId('tab-tree-unavailable-pin')
  fireEvent.keyDown(row, { key: 'F10', shiftKey: true })
  fireEvent.click(screen.getByRole('menuitem', { name: 'Unpin', hidden: true }))
  expect(removePins).toHaveBeenCalledExactlyOnceWith('ws', ['missing'])

  setStorageAccountForTests('pin-successor')
  expect(row).not.toBeInTheDocument()
  const next = screen.getByRole('button', { name: 'Next account' })
  next.focus()
  held.resolve()
  await settle()
  expect(next).toHaveFocus()
})

it('updates diff stats on a pin-only checkout when its exact status changes', () => {
  const pins = {
    forWorkspace: () => [
      {
        workerId: 'pin-worker',
        pinId: 'pin',
        path: '/repo',
        gitToplevel: '/repo',
        branchName: 'main',
        state: 'ready',
      },
    ],
  } as unknown as CheckoutPinsStore
  renderTree(() => (
    <CheckoutPinsContext.Provider value={pins}>
      <TestWorkspaceTabTree
        tabs={[]}
        workspaceId="ws"
        activeTabKey={null}
        onTabClick={vi.fn()}
        repoGitStore={repoGitStore}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
      />
    </CheckoutPinsContext.Provider>
  ))
  const row = within(screen.getByTestId('tab-tree-branch-group'))
  expect(row.queryByTestId('git-diff-stats')).not.toBeInTheDocument()
  repoGitStore.upsert(repoKey('other-worker', '/repo'), { gitStatusSeen: true, diffAdded: 15 })
  expect(row.queryByTestId('git-diff-stats')).not.toBeInTheDocument()
  repoGitStore.upsert(repoKey('pin-worker', '/repo'), { gitStatusSeen: true, diffAdded: 3, diffDeleted: 1 })
  expect(row.getByTestId('git-diff-stats')).toHaveTextContent('+3 -1')
})

it.each(['checkout', 'folder'])('disables location launch and pin preparation on an offline %s', (kind) => {
  const pins = {
    forWorkspace: () => [],
    preparePin: vi.fn(),
  } as unknown as CheckoutPinsStore
  const startActions = stubWorkspaceStartActions()
  const tab = kind === 'checkout'
    ? {
        ...makeTab(TabType.AGENT, 'live'),
        workerId: 'w1',
        workingDir: '/repo',
        gitToplevel: '/repo',
      }
    : {
        ...makeTab(TabType.AGENT, 'live'),
        workerId: 'w1',
        workingDir: '/folder',
      }
  renderTree(() => (
    <CheckoutPinsContext.Provider value={pins}>
      <TestWorkspaceTabTree
        tabs={[tab]}
        workspaceId="ws"
        activeTabKey={null}
        onTabClick={vi.fn()}
        repoGitStore={repoGitStore}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => false}
        isWorkerKnownOnline={() => false}
        branchActions={stubBranchRefActions()}
        startActions={startActions}
      />
    </CheckoutPinsContext.Provider>
  ))
  const testId = kind === 'checkout'
    ? 'tab-tree-branch-group'
    : 'tab-tree-directory-group'
  const row = screen.getByTestId(testId)
  expect(within(row).queryByText('Offline')).not.toBeInTheDocument()
  expect(within(row).queryByRole('button', { name: 'New Tab Here' })).not.toBeInTheDocument()
  fireEvent.click(row.querySelector('[data-dropdown-trigger]')!)
  const launch = screen.getByRole('menuitem', { name: 'New Tab Here', hidden: true })
  const pin = screen.getByRole('menuitem', {
    name: kind === 'checkout'
      ? 'Pin Checkout'
      : 'Pin Folder',
    hidden: true,
  })
  expect(launch).toBeDisabled()
  expect(pin).toBeDisabled()
  fireEvent.click(launch)
  fireEvent.click(pin)
  expect(pins.preparePin).not.toHaveBeenCalled()
  expect(startActions.onNewAgentAt).not.toHaveBeenCalled()
})

it('reads the current Worker status when a pinned folder scrolls back into view', () => {
  const [online, setOnline] = createSignal(true)
  const scroller = document.createElement('div')
  Object.defineProperty(scroller, 'clientHeight', { value: 200 })
  const pins = {
    forWorkspace: () => [{ workerId: 'w1', pinId: 'pin', path: '/docs', state: 'ready' }],
  } as unknown as CheckoutPinsStore
  renderTree(() => (
    <CheckoutPinsContext.Provider value={pins}>
      <TestWorkspaceTabTree
        tabs={[]}
        workspaceId="ws"
        largeSection
        scroller={() => scroller}
        activeTabKey={null}
        onTabClick={vi.fn()}
        repoGitStore={repoGitStore}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        isWorkerKnownOnline={online}
        startActions={stubWorkspaceStartActions()}
      />
    </CheckoutPinsContext.Provider>
  ))
  const tree = screen.getByTestId('workspace-tab-tree')
  const launch = () => within(tree).queryByRole('button', { name: 'New Tab Here' })
  expect(launch()).toBeEnabled()
  let top = 1000
  tree.getBoundingClientRect = () => new DOMRect(0, top, 320, 28)
  measureRowWindows(scroller)
  expect(within(tree).queryByTestId('tab-tree-directory-group')).not.toBeInTheDocument()
  setOnline(false)
  top = 0
  measureRowWindows(scroller)
  expect(within(tree).getByText('Offline')).toBeVisible()
  expect(launch()).not.toBeInTheDocument()
  setOnline(true)
  expect(within(tree).queryByText('Offline')).not.toBeInTheDocument()
  expect(launch()).toBeEnabled()
})

it('targets each checkout and folder action with its own Worker and pin', () => {
  const [offlineWorker, setOfflineWorker] = createSignal<string>()
  const checkout = {
    workerId: 'checkout-worker',
    pinId: 'checkout-pin',
    path: '/same',
    gitToplevel: '/same',
    branchName: 'main',
    state: 'ready',
  }
  const folder = {
    workerId: 'folder-worker',
    pinId: 'folder-pin',
    path: '/same',
    state: 'ready',
  }
  const pins = {
    forWorkspace: () => [checkout, folder],
    inspectPin: vi.fn(),
  } as unknown as CheckoutPinsStore
  const startActions = stubWorkspaceStartActions()
  const branchActions = stubBranchRefActions()
  renderTree(() => (
    <CheckoutPinsContext.Provider value={pins}>
      <TestWorkspaceTabTree
        tabs={[]}
        workspaceId="ws"
        activeTabKey={null}
        onTabClick={vi.fn()}
        repoGitStore={repoGitStore}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        isWorkerKnownOnline={id => id !== offlineWorker()}
        branchActions={branchActions}
        startActions={startActions}
      />
    </CheckoutPinsContext.Provider>
  ))
  const checkoutRowEl = screen.getByTestId('tab-tree-branch-group')
  const folderRowEl = screen.getByTestId('tab-tree-directory-group')
  const checkoutRow = within(checkoutRowEl)
  const folderRow = within(folderRowEl)
  // Both pins have the same path. The Hub can report a disconnect before
  // the pin cache or the private stream reflects it.
  for (const [workerId, offline, online] of [
    [checkout.workerId, checkoutRow, folderRow],
    [folder.workerId, folderRow, checkoutRow],
  ] as const) {
    setOfflineWorker(workerId)
    expect(offline.getByText('Offline')).toHaveAttribute('data-variant', 'secondary')
    expect(offline.queryByRole('button', { name: 'New Tab Here' })).not.toBeInTheDocument()
    expect(online.queryByText('Offline')).not.toBeInTheDocument()
    expect(online.getByRole('button', { name: 'New Tab Here' })).toBeEnabled()
  }
  setOfflineWorker(undefined)
  expect(screen.queryByText('Offline')).not.toBeInTheDocument()
  for (const [rowEl, row, target] of [
    [checkoutRowEl, checkoutRow, checkout],
    [folderRowEl, folderRow, folder],
  ] as const) {
    const newTabBtn = row.getByRole('button', { name: 'New Tab Here' })
    const menuBtn = rowEl.querySelector<HTMLButtonElement>('[data-dropdown-trigger]')!
    // `+` and `⋯` share one trailing action container in order (`+` before `⋯`)
    // so hovering the row reveals both side by side without overlap.
    const tray = newTabBtn.closest(`.${sidebarActions}`)!
    expect(tray).toBe(menuBtn.closest(`.${sidebarActions}`))
    expect(menuBtn.closest(`.${actionSlot}`)).not.toBeNull()
    expect(newTabBtn.compareDocumentPosition(menuBtn) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    fireEvent.click(newTabBtn)
    expect(startActions.onNewAgentAt).toHaveBeenLastCalledWith({
      workspaceId: 'ws',
      workerId: target.workerId,
      workingDir: target.path,
      checkoutPinId: target.pinId,
    })
  }

  fireEvent.click(checkoutRowEl.querySelector('[data-dropdown-trigger]')!)
  fireEvent.click(checkoutRow.getByRole('menuitem', { name: 'Switch to Branch…', hidden: true }))
  expect(branchActions.onChangeBranch.mock.calls[0]?.[0]).toMatchObject({
    workerId: checkout.workerId,
    gitToplevel: checkout.path,
    checkoutPinId: checkout.pinId,
    tabs: [],
  })
})

it('renders diagnostic PendingPlaceRow actions and clicks them without toggling group collapse', () => {
  const onUpdateWorker = vi.fn()
  const onRetryStream = vi.fn()
  const onVerifyWorkerKey = vi.fn()
  const reasons: Record<string, PendingReason> = {
    'w-ssh': 'update_available',
    'w-newer': 'newer_than_hub',
    'w-unknown': 'version_mismatch',
    'w-stalled': 'stalled',
    'w-disc': 'disconnected',
    'w-pin': 'key_pin_rejected',
  }
  const names: Record<string, string> = {
    'w-ssh': 'devbox',
    'w-newer': 'ahead',
    'w-unknown': 'custom',
    'w-stalled': 'gpu-1',
    'w-disc': 'flaky-1',
    'w-pin': 'mac-mini',
  }
  const pendingTab = (id: string, workerId: string): Tab => ({
    id,
    type: TabType.AGENT,
    workspaceId: 'ws-pending',
    tileId: 'tile-1',
    position: 'a',
    parentTabId: '',
    workerId,
  })
  renderTree(() => (
    <TestWorkspaceTabTree
      repoGitStore={repoGitStore}
      tabs={[
        pendingTab('a1', 'w-ssh'),
        pendingTab('a2', 'w-stalled'),
        pendingTab('a3', 'w-pin'),
        pendingTab('a4', 'w-disc'),
        pendingTab('a5', 'w-newer'),
        pendingTab('a6', 'w-unknown'),
      ]}
      activeTabKey={null}
      onTabClick={vi.fn()}
      workspaceId="ws-pending"
      workerInfoFn={id => ({
        name: names[id] ?? id,
        os: 'linux',
        arch: 'amd64',
        homeDir: '/home/dev',
        version: '0.0.1-dev',
        commitHash: 'f9a8603',
        buildTime: '',
        updatedAt: 1,
      })}
      isLocalWorkerFn={() => false}
      isWorkerStreamOnline={() => false}
      resolvePendingReason={id => reasons[id] ?? 'loading'}
      pendingActions={{
        onUpdateWorker,
        onRetryStream,
        onVerifyWorkerKey,
      }}
    />
  ))

  const rows = screen.getAllByTestId('tab-tree-pending-group')
  expect(rows).toHaveLength(6)
  expect(screen.getByText('Update available (devbox)')).toBeInTheDocument()
  expect(screen.getByText('Connection failed (flaky-1)')).toBeInTheDocument()
  expect(screen.getByText('Connection stalled (gpu-1)')).toBeInTheDocument()
  expect(screen.getByText('Key verification needed (mac-mini)')).toBeInTheDocument()

  // All groups start expanded; clicking the inline buttons must not toggle aria-expanded.
  for (const row of rows) {
    const toggle = within(row).getByRole('button', { name: 'Toggle Group' })
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
  }

  fireEvent.click(screen.getByRole('button', { name: 'Update' }))
  for (const label of ['Newer than Hub (ahead)', 'Build mismatch (custom)']) {
    const row = rows.find(el => el.textContent?.includes(label))!
    fireEvent.click(within(row).getByRole('button', { name: 'Details' }))
  }
  for (const btn of screen.getAllByTestId('pending-action-retry'))
    fireEvent.click(btn)
  fireEvent.click(screen.getByTestId('pending-action-verify'))

  expect(onUpdateWorker.mock.calls).toEqual([
    ['w-ssh'],
    ['w-newer'],
    ['w-unknown'],
  ])
  expect(onRetryStream).toHaveBeenCalledTimes(2)
  expect(onRetryStream).toHaveBeenCalledWith('w-stalled')
  expect(onRetryStream).toHaveBeenCalledWith('w-disc')
  expect(onVerifyWorkerKey).toHaveBeenCalledExactlyOnceWith('w-pin')

  for (const row of rows) {
    const toggle = within(row).getByRole('button', { name: 'Toggle Group' })
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
  }
})

it('skips resolvePendingReason on hydrated workspaces and preserves PendingPlaceRow icon DOM across unrelated tab updates', () => {
  const resolvePendingReason = vi.fn((): PendingReason => 'version_mismatch')
  const hydratedTab = {
    ...makeTab(TabType.AGENT, 'hydrated-1', 'Hydrated'),
    workspaceId: 'ws-eff',
    tileId: 'tile-1',
    position: 'a',
    workerId: 'w-1',
    workingDir: '/home/dev/project',
  } as Tab
  const pending = {
    ...makeTab(TabType.AGENT, 'pend-1', 'Pending'),
    workspaceId: 'ws-eff',
    tileId: 'tile-1',
    position: 'b',
    workerId: 'w-1',
    workingDir: '',
  } as Tab

  const [tabs, setTabs] = createSignal<Tab[]>([hydratedTab])
  renderTree(() => (
    <TestWorkspaceTabTree
      repoGitStore={repoGitStore}
      tabs={tabs()}
      activeTabKey={null}
      onTabClick={vi.fn()}
      workspaceId="ws-eff"
      isLocalWorkerFn={() => false}
      isWorkerStreamOnline={() => true}
      resolvePendingReason={resolvePendingReason}
    />
  ))

  // Hydrated workspace with zero pending tabs must never call resolvePendingReason.
  expect(resolvePendingReason).not.toHaveBeenCalled()

  // Adding a pending tab resolves reason and mounts the warning SVG icon.
  setTabs([hydratedTab, pending])
  expect(resolvePendingReason).toHaveBeenCalled()
  const row = screen.getByTestId('tab-tree-pending-group')
  const svgBefore = row.querySelector('svg')
  expect(svgBefore).not.toBeNull()

  // Adding another unrelated hydrated directory tab rebuilds the tree, but
  // PendingPlaceRow must preserve the exact same SVG DOM element.
  setTabs([
    hydratedTab,
    pending,
    {
      ...makeTab(TabType.AGENT, 'hydrated-2', 'Hydrated 2'),
      workspaceId: 'ws-eff',
      tileId: 'tile-1',
      position: 'c',
      workerId: 'w-1',
      workingDir: '/home/dev/other',
    } as Tab,
  ])
  expect(screen.getByTestId('tab-tree-pending-group').querySelector('svg')).toBe(svgBefore)
})

it('shows Offline beside a pinned checkout only while its Worker is offline', () => {
  const [online, setOnline] = createSignal(true)
  const [state, setState] = createSignal<'ready' | 'offline' | 'loading' | 'unknown'>('ready')
  const resolvePins = vi.fn()
  const pins = {
    forWorkspace: () => [
      {
        workerId: 'w-pin',
        pinId: 'pin-1',
        path: '/home/dev/app',
        gitToplevel: '/home/dev/app',
        repoLabel: 'app',
        branchName: 'main',
        state: state(),
      },
    ],
    ready: () => state() === 'ready' && online(),
    resolvePins,
    captureAccount: () => () => true,
  } as unknown as CheckoutPinsStore
  renderTree(() => (
    <CheckoutPinsContext.Provider value={pins}>
      <TestWorkspaceTabTree
        tabs={[]}
        workspaceId="ws"
        activeTabKey={null}
        onTabClick={vi.fn()}
        repoGitStore={repoGitStore}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={online}
        isWorkerKnownOnline={online}
        branchActions={stubBranchRefActions()}
        startActions={stubWorkspaceStartActions()}
      />
    </CheckoutPinsContext.Provider>
  ))

  const row = screen.getByTestId('tab-tree-branch-group')
  expect(row).toHaveTextContent('app · main')
  expect(within(row).getByRole('button', { name: 'New Tab Here' })).toBeInTheDocument()
  // Ready pin online: Retry is not offered in the row menu.
  expect(screen.queryByRole('menuitem', { name: 'Retry', hidden: true })).not.toBeInTheDocument()

  // The badge stays separate from the checkout label.
  setOnline(false)
  setState('offline')
  expect(screen.getByTestId('tab-tree-branch-group')).toBe(row)
  expect(screen.queryByTestId('tab-tree-unavailable-pin')).not.toBeInTheDocument()
  expect(row).toHaveTextContent('app · main')
  expect(within(row).getByTestId('checkout-label')).toHaveTextContent(/^app · main$/)
  expect(within(row).getByText('Offline')).toBeVisible()
  expect(within(row).queryByRole('button', { name: 'New Tab Here' })).not.toBeInTheDocument()
  expect(screen.queryByRole('menuitem', { name: 'Retry', hidden: true })).not.toBeInTheDocument()

  // Retry cycles through loading and unknown without changing the row label.
  setOnline(true)
  setState('loading')
  expect(screen.getByTestId('tab-tree-branch-group')).toBe(row)
  expect(row).toHaveTextContent('app · main')
  expect(within(row).queryByText('Offline')).not.toBeInTheDocument()
  expect(row).not.toHaveTextContent('Loading')

  setState('unknown')
  expect(screen.getByTestId('tab-tree-branch-group')).toBe(row)
  expect(row).toHaveTextContent('app · main')
  expect(row).not.toHaveTextContent('Unknown')

  // While online with an unverified pin, Retry in the row menu re-resolves the pin.
  fireEvent.keyDown(row, { key: 'F10', shiftKey: true })
  fireEvent.click(screen.getByRole('menuitem', { name: 'Retry', hidden: true }))
  expect(resolvePins).toHaveBeenCalledExactlyOnceWith(['pin-1'])
})

it('keeps pinned home and directory labels tildified and stable across offline and retry states', () => {
  const [online, setOnline] = createSignal(true)
  const [state, setState] = createSignal<'ready' | 'offline' | 'loading' | 'unknown'>('ready')
  const resolvePins = vi.fn()
  const pins = {
    forWorkspace: () => [
      {
        workerId: 'w-dir',
        pinId: 'pin-home',
        path: '/home/dev',
        state: state(),
      },
      {
        workerId: 'w-dir',
        pinId: 'pin-notes',
        path: '/home/dev/notes',
        state: state(),
      },
    ],
    ready: () => state() === 'ready' && online(),
    resolvePins,
    captureAccount: () => () => true,
  } as unknown as CheckoutPinsStore
  renderTree(() => (
    <CheckoutPinsContext.Provider value={pins}>
      <TestWorkspaceTabTree
        tabs={[]}
        workspaceId="ws"
        activeTabKey={null}
        onTabClick={vi.fn()}
        repoGitStore={repoGitStore}
        workerInfoFn={() => ({
          name: 'RemoteBox',
          os: 'linux',
          arch: 'amd64',
          homeDir: '/home/dev',
          version: '1',
          commitHash: '',
          buildTime: '',
          updatedAt: 1,
        })}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={online}
        isWorkerKnownOnline={online}
        branchActions={stubBranchRefActions()}
        startActions={stubWorkspaceStartActions()}
      />
    </CheckoutPinsContext.Provider>
  ))

  const rows = screen.getAllByTestId('tab-tree-directory-group')
  expect(rows).toHaveLength(2)
  const [homeRow, notesRow] = rows as [HTMLElement, HTMLElement]
  expect(homeRow).toHaveTextContent('~')
  expect(notesRow).toHaveTextContent('~/notes')
  expect(screen.queryByRole('menuitem', { name: 'Retry', hidden: true })).not.toBeInTheDocument()

  // Both folders keep their abbreviated paths when the Worker goes offline.
  setOnline(false)
  setState('offline')
  expect(screen.getAllByTestId('tab-tree-directory-group')).toEqual([homeRow, notesRow])
  expect(screen.queryByTestId('tab-tree-unavailable-pin')).not.toBeInTheDocument()
  expect(homeRow).toHaveTextContent('~')
  expect(homeRow).not.toHaveTextContent('/home/dev')
  expect(within(homeRow).getByText('Offline')).toBeVisible()
  expect(notesRow).toHaveTextContent('~/notes')
  expect(notesRow).not.toHaveTextContent('/home/dev')
  expect(within(notesRow).getByText('Offline')).toBeVisible()
  expect(within(homeRow).queryByRole('button', { name: 'New Tab Here' })).not.toBeInTheDocument()
  expect(screen.queryByRole('menuitem', { name: 'Retry', hidden: true })).not.toBeInTheDocument()

  // Coming online while pin verification is unknown keeps labels unchanged and exposes Retry.
  setOnline(true)
  setState('unknown')
  expect(screen.queryByText('Offline')).not.toBeInTheDocument()
  expect(homeRow).toHaveTextContent('~')
  expect(notesRow).toHaveTextContent('~/notes')
  fireEvent.keyDown(notesRow, { key: 'F10', shiftKey: true })
  const retryItems = screen.getAllByRole('menuitem', { name: 'Retry', hidden: true })
  expect(retryItems).toHaveLength(2)
  fireEvent.click(retryItems[1]!)
  expect(resolvePins).toHaveBeenCalledExactlyOnceWith(['pin-notes'])
})

it('marks working agent and terminal icons in WorkspaceTabTree and updates in place without animating notification-only tabs', () => {
  const workerOnline = createWorkerOnlineStore()
  const baseAgent: Tab = {
    type: TabType.AGENT,
    id: 'a-work',
    workspaceId: 'ws-work',
    workerId: 'w1',
    title: 'Working agent',
    workingDir: '/tmp/work',
    agentProvider: AgentProvider.CLAUDE_CODE,
    agentStatus: AgentStatus.ACTIVE,
    agentActivityState: AgentActivityState.WORKING,
  }
  const attentionAgent: Tab = {
    type: TabType.AGENT,
    id: 'a-attn',
    workspaceId: 'ws-work',
    workerId: 'w1',
    title: 'Waiting agent',
    workingDir: '/tmp/work',
    agentProvider: AgentProvider.CODEX,
    agentStatus: AgentStatus.ACTIVE,
    agentActivityState: AgentActivityState.WAITING_FOR_USER,
    hasNotification: true,
  }
  const startingTerminal: Tab = {
    type: TabType.TERMINAL,
    id: 't-start',
    workspaceId: 'ws-work',
    workerId: 'w1',
    title: 'Starting shell',
    workingDir: '/tmp/work',
    status: TerminalStatus.STARTING,
  }
  const progressTerminal: Tab = {
    type: TabType.TERMINAL,
    id: 't-prog',
    workspaceId: 'ws-work',
    workerId: 'w1',
    title: 'Progress shell',
    workingDir: '/tmp/work',
    status: TerminalStatus.READY,
    progressState: TerminalProgress_State.INDETERMINATE,
  }

  const [tabs, setTabs] = createSignal<Tab[]>([
    baseAgent,
    attentionAgent,
    startingTerminal,
    progressTerminal,
  ])
  const [archived, setArchived] = createSignal(false)
  renderTree(() => (
    <TestWorkspaceTabTree
      repoGitStore={repoGitStore}
      tabs={tabs()}
      activeTabKey={null}
      onTabClick={() => {}}
      archived={archived()}
      isLocalWorkerFn={() => false}
      isWorkerStreamOnline={workerOnline.isOnline}
      workspaceId="ws-work"
    />
  ))

  const rowFor = (id: string) => screen.getAllByTestId('tab-tree-leaf').find(el => el.getAttribute('data-tab-id') === id)!

  expect(rowFor('a-work').querySelector('[data-working="true"]')).not.toBeNull()
  expect(rowFor('a-attn').querySelector('[data-working="true"]')).toBeNull()
  expect(within(rowFor('a-attn')).getByTestId('sidebar-tab-notification')).toBeInTheDocument()
  expect(rowFor('t-start').querySelector('[data-working="true"]')).not.toBeNull()
  expect(rowFor('t-prog').querySelector('[data-working="true"]')).not.toBeNull()
  const oscProgress = within(rowFor('t-prog')).getByRole('progressbar', { name: 'Terminal progress' })
  expect(oscProgress).toHaveAttribute('data-indeterminate', 'true')
  expect(oscProgress).not.toHaveAttribute('aria-valuenow')

  // Transitioning agent from WORKING to IDLE clears the animation in place.
  setTabs([
    { ...baseAgent, agentActivityState: AgentActivityState.IDLE },
    attentionAgent,
    startingTerminal,
    progressTerminal,
  ])
  expect(rowFor('a-work').querySelector('[data-working="true"]')).toBeNull()

  // Worker stream going offline clears remaining working icons.
  workerOnline.setOnline('w1', false)
  expect(rowFor('t-start').querySelector('[data-working="true"]')).toBeNull()
  expect(rowFor('t-prog').querySelector('[data-working="true"]')).toBeNull()

  // Archived workspace suppresses working icons even when online.
  workerOnline.setOnline('w1', true)
  expect(rowFor('t-start').querySelector('[data-working="true"]')).not.toBeNull()
  setArchived(true)
  expect(rowFor('t-start').querySelector('[data-working="true"]')).toBeNull()
  expect(rowFor('t-prog').querySelector('[data-working="true"]')).toBeNull()
})

it('updates WorkerDisplayScope across cross-Worker grandchildren, suppresses duplicate icons on the child location button, and includes Worker names in directory tooltips', () => {
  vi.useFakeTimers()
  workerInfoStore.applyIdentity('w1', { name: 'GPU Box', icon: 'os:linux', color: WorkerColor.ORANGE })
  workerInfoStore.applyIdentity('w2', { name: 'Studio Mac', icon: 'os:macos', color: WorkerColor.TEAL })
  const registry: WorkerRegistry = {
    workers: () => [
      { id: 'w1', online: true } as unknown as Worker,
      { id: 'w2', online: true } as unknown as Worker,
    ],
    sshGatewayWorkers: () => [],
    loaded: () => true,
    error: () => null,
    refetch: async () => {},
    openRegisterWorker: () => {},
    openConnectSsh: () => {},
  }
  const rootTab: Tab = {
    type: TabType.AGENT,
    id: 'root-w1',
    workspaceId: 'ws-scope',
    workerId: 'w1',
    title: 'Root on W1',
    workingDir: '/srv/notes',
    agentProvider: AgentProvider.CLAUDE_CODE,
    agentStatus: AgentStatus.ACTIVE,
  }
  const childW2: Tab = {
    type: TabType.AGENT,
    id: 'child-w2',
    workspaceId: 'ws-scope',
    workerId: 'w2',
    parentTabId: 'root-w1',
    title: 'Child on W2',
    workingDir: '/Users/dev/notes',
    agentProvider: AgentProvider.CLAUDE_CODE,
    agentStatus: AgentStatus.ACTIVE,
  }
  const grandChildW2: Tab = {
    type: TabType.TERMINAL,
    id: 'grand-w2',
    workspaceId: 'ws-scope',
    workerId: 'w2',
    parentTabId: 'child-w2',
    title: 'Grandchild on W2',
    workingDir: '/Users/dev/notes',
    status: TerminalStatus.READY,
  }
  const grandChildW1: Tab = {
    type: TabType.TERMINAL,
    id: 'grand-w1',
    workspaceId: 'ws-scope',
    workerId: 'w1',
    parentTabId: 'child-w2',
    title: 'Grandchild back on W1',
    workingDir: '/srv/notes',
    status: TerminalStatus.READY,
  }
  try {
    renderTree(() => (
      <WorkerRegistryProvider registry={registry}>
        <TestWorkspaceTabTree
          repoGitStore={repoGitStore}
          tabs={[rootTab, childW2, grandChildW2, grandChildW1]}
          activeTabKey={null}
          onTabClick={() => {}}
          isLocalWorkerFn={() => false}
          isWorkerStreamOnline={() => true}
          workerInfoFn={workerInfoStore.workerInfo}
          workspaceId="ws-scope"
        />
      </WorkerRegistryProvider>
    ))

    const rowFor = (id: string) => screen.getAllByTestId('tab-tree-leaf').find(el => el.getAttribute('data-tab-id') === id)!

    // Root tab inherits w1 from its DirectoryPlaceRow -> no WorkerIcon on root tab.
    expect(rowFor('root-w1').querySelectorAll('[data-testid="worker-icon"]')).toHaveLength(0)

    // Cross-Worker child on w2 shows w2's icon ONCE (on TabRefIcons), NOT duplicated inside the child location button.
    const childRow = rowFor('child-w2')
    expect(childRow.querySelectorAll('[data-testid="worker-icon"]')).toHaveLength(1)
    const locationButton = within(childRow).getByTestId('tab-tree-child-context')
    expect(locationButton.querySelector('[data-testid="worker-icon"]')).toBeNull()
    expect(locationButton.textContent).toBe('')
    expect(locationButton).toHaveAccessibleName(/notes/u)
    const workerIcon = within(childRow).getByTestId('worker-icon')
    expect(workerIcon.compareDocumentPosition(locationButton) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    // Grandchild on w2 inherits w2 from child-w2 -> no repeated WorkerIcon.
    expect(rowFor('grand-w2').querySelectorAll('[data-testid="worker-icon"]')).toHaveLength(0)

    // Grandchild back on w1 differs from parent child-w2 -> shows w1's WorkerIcon (once, not duplicated on the location button).
    const grandW1Row = rowFor('grand-w1')
    const grandW1Icons = grandW1Row.querySelectorAll('[data-testid="worker-icon"]')
    expect(grandW1Icons).toHaveLength(1)
    expect(grandW1Icons[0]!.getAttribute('data-worker-icon')).toBe('os:linux')

    // Both the folder row and the child location button identify the Worker in their tooltips.
    const dirRow = screen.getByTestId('tab-tree-directory-group')
    const dirTooltip = hoverForTooltip(dirRow.querySelector(`.${labelWithStats}`)!)
    expect(dirTooltip?.textContent).toContain('/srv/notes (GPU Box)')
    unhoverTooltip(dirRow.querySelector(`.${labelWithStats}`)!)

    const locationTooltip = hoverForTooltip(locationButton)
    expect(locationTooltip?.textContent).toContain('/Users/dev/notes (Studio Mac)')
  }
  finally {
    workerInfoStore.removeName('w1')
    workerInfoStore.removeName('w2')
    vi.useRealTimers()
  }
})

it('renders data-attention-mode and muted/delegated indicators before tab titles on active and archived leaves', () => {
  const normalAgent: Tab = {
    type: TabType.AGENT,
    id: 'a-normal',
    workspaceId: 'ws-attn',
    workerId: 'w1',
    title: 'Root Agent',
    workingDir: '/tmp/work',
    parentTabId: '',
    attentionMode: TabAttentionMode.NORMAL,
    agentProvider: AgentProvider.CLAUDE_CODE,
    agentStatus: AgentStatus.ACTIVE,
  }
  const delegatedChild: Tab = {
    type: TabType.AGENT,
    id: 'a-delegated',
    workspaceId: 'ws-attn',
    workerId: 'w1',
    title: 'Delegated Child',
    workingDir: '/tmp/other',
    parentTabId: 'a-normal',
    attentionMode: TabAttentionMode.DELEGATED,
    agentProvider: AgentProvider.CLAUDE_CODE,
    agentStatus: AgentStatus.ACTIVE,
  }
  const mutedAgent: Tab = {
    type: TabType.AGENT,
    id: 'a-muted',
    workspaceId: 'ws-attn',
    workerId: 'w1',
    title: 'Muted Agent',
    workingDir: '/tmp/work',
    parentTabId: '',
    attentionMode: TabAttentionMode.MUTED,
    agentProvider: AgentProvider.CODEX,
    agentStatus: AgentStatus.ACTIVE,
  }

  const [tabs, setTabs] = createSignal<Tab[]>([normalAgent, delegatedChild, mutedAgent])
  const [archived, setArchived] = createSignal(false)
  renderTree(() => (
    <TestWorkspaceTabTree
      repoGitStore={repoGitStore}
      tabs={tabs()}
      activeTabKey={tabKey(delegatedChild)}
      onTabClick={() => {}}
      isLocalWorkerFn={() => false}
      isWorkerStreamOnline={() => true}
      archived={archived()}
      workspaceId="ws-attn"
    />
  ))

  const rowFor = (id: string) => screen.getAllByTestId('tab-tree-leaf').find(el => el.getAttribute('data-tab-id') === id)!

  const assertIndicatorOrder = () => {
    expect(rowFor('a-normal')).toHaveAttribute('data-attention-mode', 'normal')
    expect(within(rowFor('a-normal')).queryByTestId('tab-attention-mode')).toBeNull()

    const delegatedRow = rowFor('a-delegated')
    expect(delegatedRow).toHaveAttribute('data-attention-mode', 'delegated')
    const delegatedContext = within(delegatedRow).getByTestId('tab-tree-child-context')
    const delegatedIndicator = within(delegatedRow).getByTestId('tab-attention-mode')
    const delegatedLabel = within(delegatedRow).getByTestId('sidebar-tab-label')
    expect(delegatedIndicator).toHaveAttribute('data-attention-mode', 'delegated')
    expect(delegatedIndicator).toHaveAttribute('aria-label', 'Notifications delegated to parent')
    expect(delegatedIndicator.textContent).toBe('')
    expect(delegatedContext.compareDocumentPosition(delegatedIndicator) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(delegatedIndicator.compareDocumentPosition(delegatedLabel) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    const mutedRow = rowFor('a-muted')
    expect(mutedRow).toHaveAttribute('data-attention-mode', 'muted')
    const mutedIndicator = within(mutedRow).getByTestId('tab-attention-mode')
    const mutedLabel = within(mutedRow).getByTestId('sidebar-tab-label')
    expect(mutedIndicator).toHaveAttribute('data-attention-mode', 'muted')
    expect(mutedIndicator).toHaveAttribute('aria-label', 'Notifications muted')
    expect(mutedIndicator.compareDocumentPosition(mutedLabel) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  }

  assertIndicatorOrder()

  // Archived workspace tab rows keep the same indicator placement before the title.
  setArchived(true)
  assertIndicatorOrder()
  setArchived(false)

  // Switching delegated child back to NORMAL removes the indicator in place.
  setTabs([normalAgent, { ...delegatedChild, attentionMode: TabAttentionMode.NORMAL }, mutedAgent])
  expect(rowFor('a-delegated')).toHaveAttribute('data-attention-mode', 'normal')
  expect(within(rowFor('a-delegated')).queryByTestId('tab-attention-mode')).toBeNull()
})

it('renders inline pin indicator without hover close, blocks middle-click, and passes disabled close reason on pinned tabs', () => {
  const onClose = vi.fn()
  const onTogglePin = vi.fn()
  const pinnedTab: Tab = { ...makeTab(TabType.AGENT, 'p1', 'Pinned Agent'), workerId: 'w1', workingDir: '/tmp/work', pinned: true }
  const unpinnedTab: Tab = { ...makeTab(TabType.AGENT, 'u1', 'Regular Agent'), workerId: 'w1', workingDir: '/tmp/work', pinned: false }

  renderTree(() => (
    <TestWorkspaceTabTree
      repoGitStore={repoGitStore}
      tabs={[unpinnedTab, pinnedTab]}
      activeTabKey={null}
      onTabClick={() => {}}
      tabItemOps={{ onClose, onTogglePin }}
      isLocalWorkerFn={() => false}
      isWorkerStreamOnline={() => true}
      workspaceId="ws-pin"
    />
  ))

  const rows = screen.getAllByTestId('tab-tree-leaf')
  expect(rows.map(r => r.getAttribute('data-tab-id'))).toEqual(['p1', 'u1'])

  const pinnedRow = rows[0]!
  const unpinnedRow = rows[1]!
  expect(pinnedRow).toHaveAttribute('data-pinned', 'true')
  expect(within(pinnedRow).getByTestId('sidebar-tab-pin')).toBeInTheDocument()
  expect(within(pinnedRow).getByRole('img', { name: 'Pinned' })).toBeInTheDocument()
  expect(screen.getByRole('group', { name: 'Pinned Agent' })).toHaveAttribute('aria-description', 'Pinned')
  expect(within(pinnedRow).queryByTestId('workspace-tab-close')).toBeNull()

  expect(unpinnedRow).not.toHaveAttribute('data-pinned')
  expect(unpinnedRow).not.toHaveAttribute('aria-description')
  expect(within(unpinnedRow).queryByTestId('sidebar-tab-pin')).toBeNull()
  expect(within(unpinnedRow).getByTestId('workspace-tab-close')).toBeInTheDocument()

  // Middle-click is ignored on pinned tabs and closes unpinned tabs.
  fireEvent(pinnedRow, new MouseEvent('auxclick', { button: 1, bubbles: true }))
  expect(onClose).not.toHaveBeenCalled()
  fireEvent(unpinnedRow, new MouseEvent('auxclick', { button: 1, bubbles: true }))
  expect(onClose).toHaveBeenCalledTimes(1)
  expect(callAt(onClose.mock.calls)[0]).toMatchObject({ id: 'u1' })

  // Context menu exposes Unpin Tab and disabled Close with reason on pinned tabs.
  const pinnedCloseItem = within(pinnedRow).getByTestId('tab-menu-close')
  expect(pinnedCloseItem).toBeDisabled()
  expect(reasonOf(pinnedCloseItem)).toBe('Unpin this tab before closing it')
  fireEvent.click(pinnedCloseItem)
  expect(onClose).toHaveBeenCalledTimes(1)

  fireEvent.click(within(pinnedRow).getByTestId('tab-menu-unpin'))
  expect(onTogglePin).toHaveBeenCalledTimes(1)
  expect(callAt(onTogglePin.mock.calls)[0]).toMatchObject({ id: 'p1' })
})

it('skips pinned viewers in Close All Viewers and disables the action when every viewer is pinned', () => {
  const onCloseTabs = vi.fn()
  const pinnedArtifact: Tab = { ...makeTab(TabType.ARTIFACT, 'v-pinned', 'Pinned Report'), workerId: 'w1', pinned: true }
  const unpinnedImage: Tab = { ...makeTab(TabType.IMAGE, 'v-open', 'Screenshot'), workerId: 'w1', pinned: false }
  const [tabs, setTabs] = createSignal<Tab[]>([pinnedArtifact, unpinnedImage])

  renderTree(() => (
    <TestWorkspaceTabTree
      repoGitStore={repoGitStore}
      tabs={tabs()}
      activeTabKey={null}
      onTabClick={() => {}}
      tabItemOps={{ onCloseTabs }}
      isLocalWorkerFn={() => false}
      isWorkerStreamOnline={() => true}
      workspaceId="ws-viewers"
    />
  ))

  const closeAll = screen.getByTestId('viewers-close-all')
  expect(closeAll).not.toBeDisabled()
  fireEvent.click(closeAll)
  expect(onCloseTabs).toHaveBeenCalledTimes(1)
  expect(callAt(onCloseTabs.mock.calls)[0].map((t: Tab) => t.id)).toEqual(['v-open'])

  // When only pinned viewers remain, Close All Viewers renders disabled with a reason.
  setTabs([pinnedArtifact])
  const disabledCloseAll = screen.getByTestId('viewers-close-all')
  expect(disabledCloseAll).toBeDisabled()
  expect(reasonOf(disabledCloseAll)).toBe('All viewer tabs are pinned')
  fireEvent.click(disabledCloseAll)
  expect(onCloseTabs).toHaveBeenCalledTimes(1)
})
